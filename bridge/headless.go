package bridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	webUIRPCEndpoint     = "/__webui/api/rpc"
	webUIEmitEndpoint    = "/__webui/api/emit"
	webUISSEEndpoint     = "/__webui/api/events"
	webUISessionEndpoint = "/__webui/api/session"
	webUICoreEndpoint    = "/__webui/core/"
	webUICoreWSEndpoint  = "/__webui/core/ws/"
	webUITokenCookie     = "gfs_webui_token"
	webUIAuthHeader      = "X-GFS-WebUI-Auth"
	webUITokenFile       = "data/webui-token"
	webUIMaxRPCBody      = 16 << 20
	webUIMaxEmitBody     = 1 << 20
)

type HeadlessRuntime struct {
	recoveredUpgrade bool
	shutdown         chan struct{}
	shutdownOnce     sync.Once
	listenAddr       string
}

type HeadlessOptions struct {
	Listen string
	Token  string
}

type rpcRequest struct {
	identity *webIdentity
	Method   string            `json:"method"`
	Args     []json.RawMessage `json:"args"`
}

type clientEmitRequest struct {
	Name string `json:"name"`
	Data []any  `json:"data"`
}

type sessionRequest struct {
	Token string `json:"token"`
}

func RunHeadless(ctx context.Context, assets embed.FS, app *App, options HeadlessOptions) error {
	listen := strings.TrimSpace(options.Listen)
	if listen == "" {
		listen = "127.0.0.1:18080"
	}

	if err := recoverBackup(resolvePath("data")); err != nil {
		return fmt.Errorf("recovering interrupted configuration restore: %w", err)
	}
	loadConfig()
	configureAppLogging()
	token, tokenPath, err := resolveHeadlessToken(options.Token)
	if err != nil {
		return err
	}

	webuiFS, err := fs.Sub(assets, "frontend/dist/webui")
	if err != nil {
		return fmt.Errorf("headless webui assets are missing: %w", err)
	}

	auth := &headlessAuth{token: token}
	lifetime, cancel := context.WithCancel(ctx)
	var maintenance sync.WaitGroup
	maintenance.Go(func() { auth.sweep(lifetime) })
	maintenance.Go(func() { app.monitorCoreLog(lifetime) })
	defer func() {
		cancel()
		maintenance.Wait()
	}()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /__webui/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if lifetime.Err() != nil {
			w.WriteHeader(503)
			return
		}
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	})
	mux.Handle(webUISessionEndpoint, sameOriginOnly(http.HandlerFunc(auth.handleSession)))
	mux.Handle(backupEndpoint, sameOriginOnly(auth.wrap(http.HandlerFunc(app.handleBackup))))
	mux.Handle(webUIRPCEndpoint, sameOriginOnly(auth.wrap(http.HandlerFunc(app.handleRPCCall))))
	mux.Handle(webUIEmitEndpoint, sameOriginOnly(auth.wrap(http.HandlerFunc(app.handleClientEmit))))
	mux.Handle(webUISSEEndpoint, auth.wrap(http.HandlerFunc(app.handleEventStream)))
	mux.Handle(webUICoreWSEndpoint, auth.wrap(http.HandlerFunc(app.handleCoreWebSocketProxy)))
	mux.Handle(webUICoreEndpoint, sameOriginOnly(auth.wrap(http.HandlerFunc(app.handleCoreProxy))))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveHeadlessAssets(webuiFS, w, r)
	}))

	server := &http.Server{
		Addr:              listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}

	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}

	app.Ctx = ctx
	app.Headless = &HeadlessRuntime{
		shutdown:   make(chan struct{}),
		listenAddr: listener.Addr().String(),
	}
	_, pendingUpgrade := os.Stat(resolvePath(upgradeJournal))
	app.Headless.recoveredUpgrade = !os.IsNotExist(pendingUpgrade)
	cleanupSubscriptionStage()
	app.cleanupOrphanSelections()
	maintenance.Go(func() { app.maintainSelectionTickets(lifetime) })
	defer app.closeSelectionTickets()
	defer app.operations().shutdown()
	if handled, recoveryErr := app.recoverCoreState(); recoveryErr != nil {
		log.Printf("Core recovery paused: %v", recoveryErr)
	} else if !handled {
		if err := app.startHeadlessCoreIfNeeded(); err != nil {
			log.Printf("Headless core startup skipped: %v", err)
		}
	}
	app.statistics = newStatisticsService(resolvePath("data"))
	stopStatistics := app.statistics.start(ctx, app.statisticsSnapshot)
	defer stopStatistics()
	if err := checkCoreRecovery(); err != nil {
		log.Printf("Scheduled task worker paused for recovery")
	} else if err := app.StartScheduledTaskWorker(); err != nil {
		log.Printf("Scheduled task worker unavailable: %v", err)
	}

	log.Printf("Headless WebUI listening on %s", app.Headless.listenAddr)
	if accessURL := buildLocalAccessURL(app.Headless.listenAddr); accessURL != "" {
		log.Printf("Open locally: %s", accessURL)
	}
	if tokenPath != "" {
		log.Printf("WebUI token file: %s", tokenPath)
	}

	serverErr := make(chan error, 1)
	go func() {
		serverErr <- server.Serve(listener)
	}()

	select {
	case err := <-serverErr:
		app.StopScheduledTaskWorker()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		app.StopScheduledTaskWorker()
		return shutdownHeadlessHTTPServer(server)
	case <-app.Headless.shutdown:
		app.StopScheduledTaskWorker()
		return shutdownHeadlessHTTPServer(server)
	}
}

func shutdownHeadlessHTTPServer(server *http.Server) error {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		closeErr := server.Close()
		if closeErr != nil && !errors.Is(closeErr, http.ErrServerClosed) {
			return fmt.Errorf("shutdown timed out (%v), forced close failed: %w", err, closeErr)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
	}
	return nil
}

func (a *App) handleRPCCall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !hasJSONContentType(r) {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, webUIMaxRPCBody)
	var req rpcRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.identity, _ = r.Context().Value(sessionKey{}).(*webIdentity)
	req.identity.touch(req.Method)
	if rpcRequiresBackupLock(req.Method) {
		backupRPCMu.RLock()
		defer backupRPCMu.RUnlock()
	}
	if r.Context().Err() != nil {
		return
	}
	result, err := a.dispatchRPCCall(req)
	if err != nil {
		if errors.Is(err, errUnknownRPCMethod) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	writeHeadlessJSON(w, result)
}

var errUnknownRPCMethod = errors.New("unknown RPC method")

func rpcRequiresBackupLock(method string) bool {
	switch method {
	case "ListOperations", "GetOperation", "CancelOperation", "GetNodeProbeResult", "GetRuntimeStatus", "GetSubscriptionWorkflowResult",
		"ListWebSessions", "RevokeWebSession", "RevokeOtherWebSessions", "GetCoreRelease",
		"PrepareCoreUpgrade", "ApplyCoreUpgrade", "RollbackCoreUpgrade", "AbsolutePath",
		"CoreStartTime",
		"Exec",
		"ExecBackground",
		"FindListeningProcess",
		"FindOwnedCore",
		"GetEnv",
		"GetInterfaces",
		"GetSystemProxy",
		"GetSystemProxyBypass",
		"IsStartup",
		"KillProcess",
		"ListServer",
		"ProbeDNS",
		"ProbeExit",
		"ProcessInfo",
		"ProcessMemory",
		"Requests",
		"RestartApp",
		"StartServer",
		"StopOwnedCore",
		"StopServer",
		"TcpPing",
		"TcpRequest",
		"UdpRequest",
		"Upload":
		return false
	default:
		return true
	}
}

func (a *App) dispatchRPCCall(req rpcRequest) (any, error) {
	switch req.Method {
	case "GetCoreRelease", "GetCoreUpgradeStatus", "PrepareCoreUpgrade", "ApplyCoreUpgrade", "RollbackCoreUpgrade":
		return a.upgradeRPC(req)
	case "CopyFile", "Download", "Exec", "ExecBackground", "ApplyCoreCandidate", "DiscardSelectionPreview", "StopOwnedCore",
		"KillProcess", "MakeDir", "MoveFile", "CommitSubscriptionBatch", "RefreshSubscriptionUsage",
		"UpdateSubscriptionSettings", "ReloadScheduledTaskWorker", "RemoveFile", "ReleaseResourceCache", "RestartApp",
		"RunScheduledTaskWorker", "UnzipGZFile", "UnzipTarGZFile", "UnzipZIPFile", "WriteFile":
		if !a.maintenance.TryRLock() {
			return nil, errors.New("core maintenance in progress")
		}
		defer a.maintenance.RUnlock()
		if _, err := os.Stat(resolvePath(upgradeJournal)); !os.IsNotExist(err) {
			return nil, errors.New("unfinished core upgrade requires attention")
		}
	}
	switch req.Method {
	case "ListSubscriptionWorkflows", "SaveSubscriptionWorkflow", "DeleteSubscriptionWorkflow", "PreviewSubscriptionWorkflow", "StartSubscriptionWorkflow", "ConfirmWebSubscriptionWorkflow":
		return a.workflowRPC(req)
	case "GetSubscriptionWorkflowResult":
		return a.operations().rpc(req)
	case "StartNodeProbe", "GetNodeProbeResult", "GetProbeOptions":
		return a.probeRPC(req)
	case "ListOperations", "GetOperation", "CancelOperation":
		return a.operations().rpc(req)
	case "ListWebSessions", "RevokeWebSession", "RevokeOtherWebSessions":
		return req.identity.sessionsRPC(req)
	case "GetRuntimeStatus":
		coreStartMu.Lock()
		running := a.sameCoreProcess()
		coreStartMu.Unlock()
		_, pending := os.Stat(resolvePath(applyJournal))
		_, upgrade := os.Stat(resolvePath("data/.core-upgrade/pending.json"))
		info := a.taskWorker().info()
		return map[string]bool{
			"recoveredUpgrade": a.Headless != nil && a.Headless.recoveredUpgrade,
			"running":          running, "worker": info.NodeReady, "scheduler": info.Available,
			"recovery": !os.IsNotExist(pending) || !os.IsNotExist(upgrade),
		}, nil
	case "AbsolutePath":
		var value string
		if err := decodeRPCArgs(req.Args, &value); err != nil {
			return nil, err
		}
		return a.AbsolutePath(value), nil
	case "CloseMMDB":
		var filePath, id string
		if err := decodeRPCArgs(req.Args, &filePath, &id); err != nil {
			return nil, err
		}
		return a.CloseMMDB(filePath, id), nil
	case "CopyFile":
		var source, target string
		if err := decodeRPCArgs(req.Args, &source, &target); err != nil {
			return nil, err
		}
		return a.CopyFile(source, target), nil
	case "Download":
		var method, urlArg, filePath, event string
		var headers map[string]string
		var options RequestOptions
		if err := decodeRPCArgs(req.Args, &method, &urlArg, &filePath, &headers, &event, &options); err != nil {
			return nil, err
		}
		return a.Download(method, urlArg, filePath, headers, event, options), nil
	case "Exec":
		var executable string
		var args []string
		var options ExecOptions
		if err := decodeRPCArgs(req.Args, &executable, &args, &options); err != nil {
			return nil, err
		}
		return a.Exec(executable, args, options), nil
	case "ExecBackground":
		var executable, outEvent, endEvent string
		var args []string
		var options ExecOptions
		if err := decodeRPCArgs(req.Args, &executable, &args, &outEvent, &endEvent, &options); err != nil {
			return nil, err
		}
		if isCoreExecRequest(executable, options) {
			if !a.lifecycle.TryLock() {
				return nil, errors.New("core operation in progress")
			}
			defer a.lifecycle.Unlock()
			if err := checkCoreRecovery(); err != nil {
				return nil, err
			}
			if options.Candidate != nil {
				return a.startStagedCore(executable, args, outEvent, endEvent, options)
			}
		}
		if options.Candidate != nil {
			return nil, errors.New("invalid staged core request")
		}
		return a.ExecBackground(executable, args, outEvent, endEvent, options), nil
	case "FileExists":
		var value string
		if err := decodeRPCArgs(req.Args, &value); err != nil {
			return nil, err
		}
		return a.FileExists(value), nil
	case "FileSHA256":
		var value string
		if err := decodeRPCArgs(req.Args, &value); err != nil {
			return nil, err
		}
		return a.FileSHA256(value), nil
	case "GetStatisticsStatus", "SetStatisticsOptions", "QueryStatistics", "ClearStatistics":
		if a.statistics == nil {
			return nil, errors.New("statistics unavailable")
		}
		switch req.Method {
		case "GetStatisticsStatus":
			if err := decodeRPCArgs(req.Args); err != nil {
				return nil, err
			}
			return a.statistics.getStatus(), nil
		case "SetStatisticsOptions":
			var opts statisticsOptions
			var version string
			if err := decodeRPCArgs(req.Args, &opts, &version); err != nil {
				return nil, err
			}
			return a.statistics.configure(opts, version)
		case "QueryStatistics":
			var query statisticsQuery
			if err := decodeRPCArgs(req.Args, &query); err != nil {
				return nil, err
			}
			return a.statistics.query(query)
		default:
			var confirmed bool
			var version string
			if err := decodeRPCArgs(req.Args, &confirmed, &version); err != nil {
				return nil, err
			}
			return a.statistics.clear(confirmed, version)
		}
	case "CoreSelectionStamp":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		return a.selectionStamp(), nil
	case "CoreApplySnapshot":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		return a.applySnapshot()
	case "DiscardSelectionPreview":
		var operation, token string
		if err := decodeRPCArgs(req.Args, &operation, &token); err != nil {
			return nil, err
		}
		if req.identity == nil {
			return nil, errors.New("missing session")
		}
		return nil, a.discardSelectionPreview(req.identity.owner, operation, token)
	case "ApplyCoreCandidate":
		var candidate coreApplyRequest
		if err := decodeRPCArgs(req.Args, &candidate); err != nil {
			return nil, err
		}
		if req.identity != nil {
			candidate.owner = req.identity.owner
			candidate.session = req.identity.ctx
		}
		return a.applyCandidate(candidate)
	case "CoreStartTime":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		coreStartMu.Lock()
		defer coreStartMu.Unlock()
		if a.sameCoreProcess() {
			return a.coreStartTime, nil
		}
		return int64(0), nil
	case "FindOwnedCore":
		var branch string
		var args []string
		if err := decodeRPCArgs(req.Args, &branch, &args); err != nil {
			return nil, err
		}
		// A transient gap during a switch is not a confirmed exit.
		if !a.lifecycle.TryLock() {
			return nil, errors.New("core operation in progress")
		}
		defer a.lifecycle.Unlock()
		return a.findOwnedCore(branch, args), nil
	case "StopOwnedCore":
		var pid, timeout int
		if err := decodeRPCArgs(req.Args, &pid, &timeout); err != nil {
			return nil, err
		}
		if !a.lifecycle.TryLock() {
			return nil, errors.New("core operation in progress")
		}
		defer a.lifecycle.Unlock()
		return nil, a.stopOwnedCore(pid, timeout)
	case "FindListeningProcess":
		var port uint32
		if err := decodeRPCArgs(req.Args, &port); err != nil {
			return nil, err
		}
		return a.FindListeningProcess(port), nil
	case "GetEnv":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		return a.GetEnv(), nil
	case "GetInterfaces":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		return a.GetInterfaces(), nil
	case "GetScheduledTaskWorkerLogs":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		return a.GetScheduledTaskWorkerLogs(), nil
	case "PreviewScheduledTask":
		var task scheduledTaskConfig
		var saved bool
		if err := decodeRPCArgs(req.Args, &task, &saved); err != nil {
			return nil, err
		}
		return a.taskWorker().previewScheduledTask(task, saved)
	case "ClaimLocalTask", "ClaimLocalTaskSnapshot":
		var id, spec string
		var occurrence int64
		if err := decodeRPCArgs(req.Args, &id, &spec, &occurrence); err != nil {
			return nil, err
		}
		if req.Method == "ClaimLocalTaskSnapshot" {
			return a.taskWorker().claimLocalTaskSnapshot(id, spec, occurrence)
		}
		return a.taskWorker().claimLocalTask(id, spec, occurrence)
	case "RecordScheduledTaskLog":
		var value string
		if err := decodeRPCArgs(req.Args, &value); err != nil {
			return nil, err
		}
		return a.RecordScheduledTaskLog(value), nil
	case "GetScheduledTaskWorkerStatus":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		return a.GetScheduledTaskWorkerStatus(), nil
	case "GetSystemProxy":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		return a.GetSystemProxy(), nil
	case "GetSystemProxyBypass":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		return a.GetSystemProxyBypass(), nil
	case "IsStartup":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		return a.IsStartup(), nil
	case "KillProcess":
		var pid, timeout int
		if err := decodeRPCArgs(req.Args, &pid, &timeout); err != nil {
			return nil, err
		}
		return a.KillProcess(pid, timeout), nil
	case "ListServer":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		return a.ListServer(), nil
	case "MakeDir":
		var value string
		if err := decodeRPCArgs(req.Args, &value); err != nil {
			return nil, err
		}
		return a.MakeDir(value), nil
	case "MoveFile":
		var source, target string
		if err := decodeRPCArgs(req.Args, &source, &target); err != nil {
			return nil, err
		}
		return a.MoveFile(source, target), nil
	case "OpenMMDB":
		var filePath, id string
		if err := decodeRPCArgs(req.Args, &filePath, &id); err != nil {
			return nil, err
		}
		return a.OpenMMDB(filePath, id), nil
	case "ProcessInfo":
		var pid int32
		if err := decodeRPCArgs(req.Args, &pid); err != nil {
			return nil, err
		}
		return a.ProcessInfo(pid), nil
	case "ProcessMemory":
		var pid int32
		if err := decodeRPCArgs(req.Args, &pid); err != nil {
			return nil, err
		}
		return a.ProcessMemory(pid), nil
	case "QueryMMDB":
		var filePath, ip, queryType string
		if err := decodeRPCArgs(req.Args, &filePath, &ip, &queryType); err != nil {
			return nil, err
		}
		return a.QueryMMDB(filePath, ip, queryType), nil
	case "ReadCoreLog":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		return a.readCoreLog()
	case "ReadDir":
		var value string
		if err := decodeRPCArgs(req.Args, &value); err != nil {
			return nil, err
		}
		return a.ReadDir(value), nil
	case "ReadFile":
		var filePath string
		var options IOOptions
		if err := decodeRPCArgs(req.Args, &filePath, &options); err != nil {
			return nil, err
		}
		return a.ReadFile(filePath, options), nil
	case "SubscriptionProbeTargets":
		var probe batchProbeRequest
		if err := decodeRPCArgs(req.Args, &probe); err != nil {
			return nil, err
		}
		return a.subscriptionProbeTargets(probe)
	case "CommitSubscriptionBatch":
		var batch subscriptionBatchRequest
		if err := decodeRPCArgs(req.Args, &batch); err != nil {
			return nil, err
		}
		if batch.WorkflowToken != "" {
			return a.commitWebWorkflow(req.identity, batch), nil
		}
		return commitSubscriptionBatch(batch), nil
	case "RefreshSubscriptionUsage":
		var id, proxy, userAgent string
		if err := decodeRPCArgs(req.Args, &id, &proxy, &userAgent); err != nil {
			return nil, err
		}
		return refreshSubscriptionUsage(id, proxy, userAgent)
	case "UpdateSubscriptionSettings":
		var id string
		var changes map[string]subscriptionSettingChange
		if err := decodeRPCArgs(req.Args, &id, &changes); err != nil {
			return nil, err
		}
		return nil, updateSubscriptionSettings(id, changes)
	case "ReloadScheduledTaskWorker":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		return a.ReloadScheduledTaskWorker(), nil
	case "ReleaseResourceCache":
		var path, digest, localSource string
		if err := decodeRPCArgs(req.Args, &path, &digest, &localSource); err != nil {
			return nil, err
		}
		return nil, releaseResourceCache(path, digest, localSource)
	case "RemoveFile":
		var value string
		if err := decodeRPCArgs(req.Args, &value); err != nil {
			return nil, err
		}
		return a.RemoveFile(value), nil
	case "Requests":
		var method, urlArg, body string
		var headers map[string]string
		var options RequestOptions
		if err := decodeRPCArgs(req.Args, &method, &urlArg, &headers, &body, &options); err != nil {
			return nil, err
		}
		return a.Requests(method, urlArg, headers, body, options), nil
	case "RestartApp":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		return a.RestartApp(), nil
	case "StartServer":
		var address, serverID string
		var options ServerOptions
		if err := decodeRPCArgs(req.Args, &address, &serverID, &options); err != nil {
			return nil, err
		}
		return a.StartServer(address, serverID, options), nil
	case "StopServer":
		var value string
		if err := decodeRPCArgs(req.Args, &value); err != nil {
			return nil, err
		}
		return a.StopServer(value), nil
	case "RunScheduledTaskWorker":
		var value string
		if err := decodeRPCArgs(req.Args, &value); err != nil {
			return nil, err
		}
		return a.RunScheduledTaskWorker(value), nil
	case "ProbeExit":
		var probe exitProbeRequest
		if err := decodeRPCArgs(req.Args, &probe); err != nil {
			return nil, err
		}
		if req.identity != nil {
			return a.probeExitContext(req.identity.ctx, probe), nil
		}
		return a.probeExit(probe), nil
	case "ProbeDNS":
		var probe dnsProbeRequest
		if err := decodeRPCArgs(req.Args, &probe); err != nil {
			return nil, err
		}
		if req.identity != nil {
			return probeDNSContext(req.identity.ctx, probe), nil
		}
		return probeDNS(probe), nil
	case "TcpPing":
		var address string
		var options NetOptions
		if err := decodeRPCArgs(req.Args, &address, &options); err != nil {
			return nil, err
		}
		return a.TcpPing(address, options), nil
	case "TcpRequest":
		var address, payload string
		var options NetOptions
		if err := decodeRPCArgs(req.Args, &address, &payload, &options); err != nil {
			return nil, err
		}
		return a.TcpRequest(address, payload, options), nil
	case "UdpRequest":
		var address, payload string
		var options NetOptions
		if err := decodeRPCArgs(req.Args, &address, &payload, &options); err != nil {
			return nil, err
		}
		return a.UdpRequest(address, payload, options), nil
	case "UnzipGZFile":
		var filePath, output string
		if err := decodeRPCArgs(req.Args, &filePath, &output); err != nil {
			return nil, err
		}
		return a.UnzipGZFile(filePath, output), nil
	case "UnzipTarGZFile":
		var filePath, output string
		if err := decodeRPCArgs(req.Args, &filePath, &output); err != nil {
			return nil, err
		}
		return a.UnzipTarGZFile(filePath, output), nil
	case "UnzipZIPFile":
		var filePath, output string
		if err := decodeRPCArgs(req.Args, &filePath, &output); err != nil {
			return nil, err
		}
		return a.UnzipZIPFile(filePath, output), nil
	case "ClearScheduledTaskWorkerLogs":
		if err := decodeRPCArgs(req.Args); err != nil {
			return nil, err
		}
		return a.ClearScheduledTaskWorkerLogs(), nil
	case "Upload":
		var method, urlArg, filePath, event string
		var headers map[string]string
		var options RequestOptions
		if err := decodeRPCArgs(req.Args, &method, &urlArg, &filePath, &headers, &event, &options); err != nil {
			return nil, err
		}
		return a.Upload(method, urlArg, filePath, headers, event, options), nil
	case "WriteFile":
		var filePath, content string
		var options IOOptions
		if err := decodeRPCArgs(req.Args, &filePath, &content, &options); err != nil {
			return nil, err
		}
		if req.identity != nil {
			return a.writeFileContext(req.identity.ctx, filePath, content, options), nil
		}
		return a.WriteFile(filePath, content, options), nil
	default:
		return nil, fmt.Errorf("%w: %s", errUnknownRPCMethod, req.Method)
	}
}

func (a *App) handleClientEmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !hasJSONContentType(r) {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, webUIMaxEmitBody)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var req clientEmitRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	a.ClientEventsEmit(req.Name, req.Data...)
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) handleEventStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsubscribe := a.eventHub().subscribe()
	defer unsubscribe()
	var appShutdown <-chan struct{}
	if a.Ctx != nil {
		appShutdown = a.Ctx.Done()
	}
	var headlessShutdown <-chan struct{}
	if a.Headless != nil {
		headlessShutdown = a.Headless.shutdown
	}

	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-appShutdown:
			return
		case <-headlessShutdown:
			return
		case evt, ok := <-ch:
			if !ok {
				return
			}
			payload, err := json.Marshal(evt)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

var coreHTTPClient = &http.Client{Transport: &http.Transport{}, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
var coreWSDialer = websocket.Dialer{HandshakeTimeout: 10 * time.Second}

func (a *App) handleCoreProxy(w http.ResponseWriter, r *http.Request) {
	targetURL, err := coreProxyURL(r.URL, webUICoreEndpoint, "http")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if r.Method == http.MethodPut && strings.HasPrefix(targetURL.Path, "/proxies/") {
		if !a.lifecycle.TryLock() {
			http.Error(w, "core operation in progress", http.StatusConflict)
			return
		}
		defer a.lifecycle.Unlock()
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		defer cancel()
		r = r.WithContext(ctx)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL.String(), r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	req.Header = r.Header.Clone()
	req.Header.Del("Cookie")
	req.Host = targetURL.Host

	resp, err := coreHTTPClient.Do(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	for key, values := range resp.Header {
		if strings.EqualFold(key, "Set-Cookie") || strings.EqualFold(key, webUIAuthHeader) || strings.HasPrefix(strings.ToLower(key), "access-control-") {
			continue
		}
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (a *App) handleCoreWebSocketProxy(w http.ResponseWriter, r *http.Request) {
	backendURL, err := coreProxyURL(r.URL, webUICoreWSEndpoint, "ws")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	upgrader := websocket.Upgrader{
		CheckOrigin: isSameOriginRequest,
	}

	clientConn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer clientConn.Close()

	headers := http.Header{}
	if auth := r.Header.Get("Authorization"); auth != "" {
		headers.Set("Authorization", auth)
	}

	backendConn, _, err := coreWSDialer.DialContext(r.Context(), backendURL.String(), headers)
	if err != nil {
		_ = clientConn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "Controller unavailable"), time.Now().Add(time.Second))
		return
	}
	defer backendConn.Close()

	errCh := make(chan error, 2)

	go proxyWebSocketMessages(clientConn, backendConn, errCh)
	go proxyWebSocketMessages(backendConn, clientConn, errCh)

	select {
	case <-errCh:
	case <-r.Context().Done():
	}
}

func sameOriginOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isSameOriginRequest(r) {
			http.Error(w, "Cross-origin request rejected", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isSameOriginRequest(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	parsed, err := neturl.Parse(origin)
	return err == nil && parsed.Host != "" && strings.EqualFold(parsed.Host, r.Host)
}

func requestIsHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func hasJSONContentType(r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mediaType == "application/json"
}

var hashedAssetPath = regexp.MustCompile(`^assets/[^/]+-[A-Za-z0-9_-]{8,}\.[^.]+$`)

func serveHeadlessAssets(webuiFS fs.FS, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	fileServer := http.FileServer(http.FS(webuiFS))
	requestPath := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if requestPath == "." {
		requestPath = ""
	}

	if requestPath != "" {
		if info, err := fs.Stat(webuiFS, requestPath); err == nil && !info.IsDir() {
			w.Header().Set("Cache-Control", "no-cache")
			if hashedAssetPath.MatchString(requestPath) {
				w.Header().Set("Cache-Control", "max-age=31536000, immutable")
			}
			fileServer.ServeHTTP(w, r)
			return
		}
	}

	indexHTML, err := fs.ReadFile(webuiFS, "index.html")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(indexHTML))
}

func decodeRPCArgs(args []json.RawMessage, targets ...any) error {
	if len(args) != len(targets) {
		return fmt.Errorf("expected %d arguments, got %d", len(targets), len(args))
	}
	for index, target := range targets {
		if err := json.Unmarshal(args[index], target); err != nil {
			return fmt.Errorf("invalid argument %d: %w", index, err)
		}
	}
	return nil
}

func writeHeadlessJSON(w http.ResponseWriter, value any) {
	if value == nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = io.WriteString(w, "null")
		return
	}

	var payload bytes.Buffer
	if err := json.NewEncoder(&payload).Encode(value); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(payload.Bytes())
}

func generateHeadlessToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func resolveHeadlessToken(configured string) (token string, generatedPath string, err error) {
	if token = strings.TrimSpace(configured); token != "" {
		return token, "", nil
	}

	tokenPath := resolvePath(webUITokenFile)
	if content, readErr := os.ReadFile(tokenPath); readErr == nil {
		token = strings.TrimSpace(string(content))
		if token == "" {
			return "", "", fmt.Errorf("stored WebUI token is empty: %s", tokenPath)
		}
		if chmodErr := os.Chmod(tokenPath, 0o600); chmodErr != nil {
			return "", "", fmt.Errorf("secure WebUI token file: %w", chmodErr)
		}
		return token, tokenPath, nil
	} else if !os.IsNotExist(readErr) {
		return "", "", fmt.Errorf("read WebUI token file: %w", readErr)
	}

	token, err = generateHeadlessToken()
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(filepath.Dir(tokenPath), 0o700); err != nil {
		return "", "", fmt.Errorf("create WebUI token directory: %w", err)
	}
	if err := atomicWriteFile(tokenPath, []byte(token), 0o600); err != nil {
		return "", "", fmt.Errorf("store WebUI token: %w", err)
	}
	return token, tokenPath, nil
}

func buildLocalAccessURL(listenAddr string) string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return ""
	}

	host = strings.Trim(host, "[]")
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}

	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}

	return fmt.Sprintf("http://%s:%s/", host, port)
}

func coreProxyURL(in *neturl.URL, prefix, scheme string) (*neturl.URL, error) {
	trimmed, ok := strings.CutPrefix(in.EscapedPath(), prefix)
	host, rawPath, _ := strings.Cut(trimmed, "/")
	controller, err := neturl.PathUnescape(host)
	if !ok || err != nil || controller == "" {
		return nil, fmt.Errorf("invalid core controller")
	}
	rawPath = "/" + rawPath
	path, err := neturl.PathUnescape(rawPath)
	if err != nil {
		return nil, err
	}
	return &neturl.URL{Scheme: scheme, Host: controller, Path: path, RawPath: rawPath, RawQuery: in.RawQuery}, nil
}

func proxyWebSocketMessages(src *websocket.Conn, dst *websocket.Conn, errCh chan<- error) {
	for {
		messageType, data, err := src.ReadMessage()
		if err != nil {
			errCh <- err
			return
		}
		if err := dst.WriteMessage(messageType, data); err != nil {
			errCh <- err
			return
		}
	}
}
