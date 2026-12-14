package bridge

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var requestCounter atomic.Uint64
var serverMap sync.Map

type serverEntry struct {
	server atomic.Pointer[http.Server]
}

type ResponseData struct {
	Status  int
	Headers map[string]string
	Body    string
}

func validateCustomServerRoute(route string) string {
	if !strings.HasPrefix(route, "/") {
		return "route must start with /"
	}
	if route == "/" {
		return "route cannot override root /"
	}
	return ""
}

func (a *App) StartServer(address string, serverID string, options ServerOptions) FlagResult {
	log.Printf("StartServer: %s %s %v", address, serverID, options)

	hasStatic := options.StaticPath != "" && options.StaticRoute != ""
	hasUpload := options.UploadPath != "" && options.UploadRoute != ""
	if hasStatic {
		if msg := validateCustomServerRoute(options.StaticRoute); msg != "" {
			return FlagResult{false, "Invalid static route: " + msg}
		}
	}
	if hasUpload {
		if msg := validateCustomServerRoute(options.UploadRoute); msg != "" {
			return FlagResult{false, "Invalid upload route: " + msg}
		}
	}
	if hasStatic && hasUpload && options.StaticRoute == options.UploadRoute {
		return FlagResult{false, "Static route and upload route must not be identical"}
	}

	entry := &serverEntry{}
	if _, exists := serverMap.LoadOrStore(serverID, entry); exists {
		return FlagResult{false, "server already exists"}
	}
	started := false
	var listener net.Listener
	defer func() {
		if !started {
			if listener != nil {
				_ = listener.Close()
			}
			serverMap.CompareAndDelete(serverID, entry)
		}
	}()

	mux := http.NewServeMux()
	registerRoute := func(pattern string, handler http.HandlerFunc) (errMsg string) {
		defer func() {
			if r := recover(); r != nil {
				errMsg = "Invalid route pattern " + pattern
			}
		}()
		mux.HandleFunc(pattern, handler)
		return ""
	}

	if hasStatic {
		static := resolvePath(options.StaticPath)
		fs := http.StripPrefix(options.StaticRoute, http.FileServer(http.Dir(static)))

		if errMsg := registerRoute(options.StaticRoute, func(w http.ResponseWriter, r *http.Request) {
			handleFileDownload(w, r, fs, options.StaticHeaders)
		}); errMsg != "" {
			return FlagResult{false, errMsg}
		}
	}

	if hasUpload {
		uploadPath := resolvePath(options.UploadPath)
		if err := os.MkdirAll(uploadPath, os.ModePerm); err != nil {
			return FlagResult{false, "Failed to create upload directory: " + err.Error()}
		}

		maxUploadSize := options.MaxUploadSize
		if maxUploadSize <= 0 {
			maxUploadSize = 50 * 1024 * 1024 // 50MB
		}

		if errMsg := registerRoute(options.UploadRoute, func(w http.ResponseWriter, r *http.Request) {
			handleFileUpload(w, r, uploadPath, maxUploadSize, options.UploadHeaders)
		}); errMsg != "" {
			return FlagResult{false, errMsg}
		}
	}

	if errMsg := registerRoute("/", handleHttpRequest(a, serverID)); errMsg != "" {
		return FlagResult{false, errMsg}
	}

	if options.Cert != "" && options.Key != "" {
		cert, err := tls.LoadX509KeyPair(resolvePath(options.Cert), resolvePath(options.Key))
		if err != nil {
			return FlagResult{false, "Failed to load TLS cert: " + err.Error()}
		}
		tlsConfig := &tls.Config{Certificates: []tls.Certificate{cert}}
		ln, err := net.Listen("tcp", address)
		if err != nil {
			return FlagResult{false, "Failed to bind address: " + err.Error()}
		}
		listener = tls.NewListener(ln, tlsConfig)
	} else {
		ln, err := net.Listen("tcp", address)
		if err != nil {
			return FlagResult{false, "Failed to bind address: " + err.Error()}
		}
		listener = ln
	}

	server := &http.Server{
		Addr:              address,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}
	entry.server.Store(server)

	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("Server error on %s: %v", address, err)
			serverMap.CompareAndDelete(serverID, entry)
		}
	}()

	started = true
	return FlagResult{true, "Success"}
}

func (a *App) StopServer(id string) FlagResult {
	log.Printf("StopServer: %s", id)

	val, ok := serverMap.Load(id)
	if !ok {
		return FlagResult{false, "server not found"}
	}

	entry, ok := val.(*serverEntry)
	if !ok {
		return FlagResult{false, "invalid server type"}
	}
	server := entry.server.Load()
	if server == nil {
		return FlagResult{false, "invalid server type"}
	}

	err := server.Close()
	if err != nil {
		return FlagResult{false, err.Error()}
	}

	serverMap.CompareAndDelete(id, entry)

	return FlagResult{true, "Success"}
}

func (a *App) ListServer() FlagResult {
	log.Printf("ListServer")

	var servers []string

	serverMap.Range(func(key, value any) bool {
		serverID, ok := key.(string)
		entry, entryOK := value.(*serverEntry)
		if ok && entryOK && entry.server.Load() != nil {
			servers = append(servers, serverID)
		}
		return true
	})

	return FlagResult{true, strings.Join(servers, "|")}
}

func handleHttpRequest(a *App, serverID string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 20*1024*1024) // 20MB
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "Failed to read request body: "+err.Error(), 500)
			return
		}

		count := requestCounter.Add(1)
		requestID := serverID + strconv.FormatUint(count, 10)
		respChan := make(chan ResponseData, 1)

		ctx, cancel := context.WithTimeout(a.Ctx, 60*time.Second) // 60s
		defer cancel()

		a.EventsOn(requestID, func(data ...any) {
			resp := buildResponse(data)
			select {
			case respChan <- resp:
			default:
				log.Printf("Ignoring duplicate response for %s", requestID)
			}
		})
		defer a.EventsOff(requestID)

		a.EventsEmit(serverID, requestID, r.Method, r.URL.RequestURI(), r.Header, body)

		select {
		case res := <-respChan:
			for k, v := range res.Headers {
				w.Header().Set(k, v)
			}
			w.WriteHeader(res.Status)
			if _, err := w.Write([]byte(res.Body)); err != nil {
				log.Printf("Failed to write response for %s: %v", requestID, err)
			}
		case <-ctx.Done():
			http.Error(w, "Request timed out", http.StatusGatewayTimeout)
		}
	}
}

func buildResponse(data []any) ResponseData {
	resp := ResponseData{Status: 200, Headers: make(map[string]string), Body: "A sample http server"}
	if len(data) >= 4 {
		if status, ok := data[0].(float64); ok {
			resp.Status = int(status)
		}
		if headers, ok := data[1].(string); ok {
			json.Unmarshal([]byte(headers), &resp.Headers)
		}
		if body, ok := data[2].(string); ok {
			resp.Body = body
		}
		if optionsStr, ok := data[3].(string); ok {
			var ioOptions IOOptions
			json.Unmarshal([]byte(optionsStr), &ioOptions)
			if ioOptions.Mode == Binary {
				decoded, err := base64.StdEncoding.DecodeString(resp.Body)
				if err != nil {
					resp.Status = 500
					resp.Body = err.Error()
				} else {
					resp.Body = string(decoded)
				}
			}
		}
	}
	return resp
}

func handleFileDownload(w http.ResponseWriter, r *http.Request, fs http.Handler, headers map[string]string) {
	for key, value := range headers {
		w.Header().Set(key, value)
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	fs.ServeHTTP(w, r)
}

func handleFileUpload(w http.ResponseWriter, r *http.Request, uploadPath string, maxUploadSize int64, headers map[string]string) {
	for key, value := range headers {
		w.Header().Set(key, value)
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)

	contentType := r.Header.Get("Content-Type")

	if strings.HasPrefix(contentType, "multipart/form-data") {
		handleMultipartUpload(w, r, uploadPath)
	} else {
		handleRawUpload(w, r, uploadPath)
	}
}

func uploadError(w http.ResponseWriter, err error) {
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "Error saving file: "+err.Error(), http.StatusInternalServerError)
}

// Commit each completed file separately. Never truncate the destination
// while the request may still fail, including when MaxBytesReader rejects it.
func saveUpload(directory, name string, src io.Reader) error {
	path := filepath.Join(directory, filepath.Base(name))
	mode := os.FileMode(0600)
	if previous, err := os.Lstat(path); err == nil {
		if !previous.Mode().IsRegular() {
			return errors.New("upload destination is not a regular file")
		}
		mode = previous.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	return atomicWriteFrom(path, src, mode)
}

func handleMultipartUpload(w http.ResponseWriter, r *http.Request, uploadPath string) {
	reader, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "Invalid multipart form: "+err.Error(), http.StatusBadRequest)
		return
	}

	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			uploadError(w, err)
			return
		}
		if part.FileName() == "" {
			part.Close()
			continue
		}

		err = saveUpload(uploadPath, part.FileName(), part)
		part.Close()
		if err != nil {
			uploadError(w, err)
			return
		}
	}

	if _, err := w.Write([]byte("File uploaded successfully")); err != nil {
		log.Printf("Failed to write upload response: %v", err)
	}
}

func handleRawUpload(w http.ResponseWriter, r *http.Request, uploadPath string) {
	name := r.Header.Get("X-Filename")
	if name == "" {
		http.Error(w, "Missing X-Filename", 400)
		return
	}

	if err := saveUpload(uploadPath, name, r.Body); err != nil {
		uploadError(w, err)
		return
	}

	if _, err := w.Write([]byte("File uploaded successfully")); err != nil {
		log.Printf("Failed to write upload response: %v", err)
	}
}
