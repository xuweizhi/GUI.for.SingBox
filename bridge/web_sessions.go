package bridge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const sessionCookie = "gfs_webui_session"
const sessionIdle = 7 * 24 * time.Hour
const sessionLifetime = 30 * 24 * time.Hour

type sessionKey struct{}
type webIdentity struct {
	owner string
	ctx   context.Context
	auth  *headlessAuth
}
type webSession struct {
	id            string
	created, seen time.Time
	ctx           context.Context
	cancel        context.CancelFunc
}
type loginAttempts struct {
	count int
	until time.Time
}
type headlessAuth struct {
	token    string
	mu       sync.Mutex
	sessions map[[32]byte]*webSession
	failures map[string]loginAttempts
}
type sessionInfo struct {
	ID      string `json:"id"`
	Created int64  `json:"created"`
	Seen    int64  `json:"seen"`
	Expires int64  `json:"expires"`
	Current bool   `json:"current"`
}

func (a *headlessAuth) prune(now time.Time) {
	for k, s := range a.sessions {
		if !now.Before(s.seen.Add(sessionIdle)) || !now.Before(s.created.Add(sessionLifetime)) {
			s.cancel()
			delete(a.sessions, k)
		}
	}
	for k, v := range a.failures {
		if !now.Before(v.until) {
			delete(a.failures, k)
		}
	}
}
func (a *headlessAuth) sweep(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			a.mu.Lock()
			for k, s := range a.sessions {
				s.cancel()
				delete(a.sessions, k)
			}
			a.mu.Unlock()
			return
		case now := <-ticker.C:
			a.mu.Lock()
			a.prune(now)
			a.mu.Unlock()
		}
	}
}

func (a *headlessAuth) tokenMatches(candidate string) bool {
	return a.token != "" && subtle.ConstantTimeCompare([]byte(candidate), []byte(a.token)) == 1
}
func (a *headlessAuth) bearer(r *http.Request) bool {
	value := r.Header.Get("Authorization")
	return strings.HasPrefix(value, "Bearer ") && a.tokenMatches(strings.TrimSpace(strings.TrimPrefix(value, "Bearer ")))
}
func challenge(w http.ResponseWriter) {
	w.Header().Set(webUIAuthHeader, "required")
	http.Error(w, "Unauthorized", 401)
}
func cookieKey(r *http.Request) [32]byte {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return [32]byte{}
	}
	return sha256.Sum256([]byte(cookie.Value))
}
func (a *headlessAuth) identify(w http.ResponseWriter, r *http.Request) *webIdentity {
	if a.bearer(r) {
		return &webIdentity{"bearer", context.Background(), a}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	a.prune(now)
	s := a.sessions[cookieKey(r)]
	if s == nil {
		challenge(w)
		return nil
	}
	// Passive streams, session checks and status polling must not defeat idle expiry.
	if r.Method != http.MethodGet && r.URL.Path != webUIRPCEndpoint {
		s.seen = now
	}
	return &webIdentity{s.id, s.ctx, a}
}
func (a *headlessAuth) authorize(w http.ResponseWriter, r *http.Request) bool {
	return a.identify(w, r) != nil
}
func (a *headlessAuth) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := a.identify(w, r)
		if id == nil {
			return
		}
		if a.bearer(r) {
			r.Header.Del("Authorization")
		}
		ctx, cancel := context.WithCancel(context.WithValue(r.Context(), sessionKey{}, id))
		stop := context.AfterFunc(id.ctx, cancel)
		defer stop()
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
func (id *webIdentity) touch(method string) {
	if id == nil || id.auth == nil {
		return
	}
	switch method {
	case "ListOperations", "GetOperation", "GetRuntimeStatus", "GetNodeProbeResult", "GetCoreUpgradeStatus", "GetStatisticsStatus", "GetScheduledTaskWorkerStatus", "CoreStartTime", "ProcessMemory", "ReadCoreLog", "FindOwnedCore",
		"GetScheduledTaskWorkerLogs", "GetProbeOptions", "FileExists", "FileSHA256", "GetEnv", "ReadFile", "ReadDir", "GetInterfaces", "FindListeningProcess", "ProcessInfo", "QueryStatistics", "GetSystemProxy", "GetSystemProxyBypass", "IsStartup":
		return
	}
	a := id.auth
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, s := range a.sessions {
		if s.id == id.owner {
			s.seen = time.Now()
			return
		}
	}
}
func clearCookie(w http.ResponseWriter, r *http.Request, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Path: "/", MaxAge: -1, Expires: time.Unix(1, 0), HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteStrictMode})
}
func (a *headlessAuth) handleSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if _, err := r.Cookie(webUITokenCookie); err == nil {
		clearCookie(w, r, webUITokenCookie)
	}
	switch r.Method {
	case http.MethodGet:
		if !a.authorize(w, r) {
			return
		}
	case http.MethodDelete:
		a.mu.Lock()
		key := cookieKey(r)
		if s := a.sessions[key]; s != nil {
			s.cancel()
			delete(a.sessions, key)
		}
		a.mu.Unlock()
		clearCookie(w, r, sessionCookie)
	case http.MethodPost:
		if !hasJSONContentType(r) {
			http.Error(w, "Content-Type must be application/json", 415)
			return
		}
		var req sessionRequest
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&req) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		now := time.Now()
		a.prune(now)
		if a.sessions == nil {
			a.sessions = make(map[[32]byte]*webSession)
			a.failures = make(map[string]loginAttempts)
		}
		fail := a.failures[host]
		if fail.count >= 5 {
			w.Header().Set("Retry-After", "60")
			http.Error(w, "login cooldown", 429)
			return
		}
		if !a.tokenMatches(strings.TrimSpace(req.Token)) {
			if len(a.failures) >= 1024 && fail.count == 0 {
				for k := range a.failures {
					delete(a.failures, k)
					break
				}
			}
			a.failures[host] = loginAttempts{fail.count + 1, now.Add(time.Minute)}
			challenge(w)
			return
		}
		delete(a.failures, host)
		key := cookieKey(r)
		if prev := a.sessions[key]; prev != nil {
			prev.cancel()
			delete(a.sessions, key)
		}
		if len(a.sessions) >= 32 {
			http.Error(w, "session limit", 409)
			return
		}
		secret := rand.Text() + rand.Text()
		ctx, cancel := context.WithCancel(context.Background())
		a.sessions[sha256.Sum256([]byte(secret))] = &webSession{rand.Text(), now, now, ctx, cancel}
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: secret, Path: "/", MaxAge: int(sessionLifetime.Seconds()), HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteStrictMode})
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		http.Error(w, "Method not allowed", 405)
		return
	}
	w.WriteHeader(204)
}
func (id *webIdentity) sessionsRPC(req rpcRequest) (any, error) {
	if id == nil || id.auth == nil {
		return nil, errors.New("authenticated session required")
	}
	a := id.auth
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prune(time.Now())
	if id.ctx.Err() != nil {
		return nil, errors.New("session expired")
	}
	target := ""
	if req.Method == "RevokeWebSession" {
		if err := decodeRPCArgs(req.Args, &target); err != nil || target == "" {
			return nil, errors.New("invalid session id")
		}
	}
	list := []sessionInfo{}
	for k, s := range a.sessions {
		current := s.id == id.owner
		if req.Method == "RevokeOtherWebSessions" && !current || target == s.id {
			s.cancel()
			delete(a.sessions, k)
			continue
		}
		list = append(list, sessionInfo{s.id, s.created.UnixMilli(), s.seen.UnixMilli(), min(s.created.Add(sessionLifetime).UnixMilli(), s.seen.Add(sessionIdle).UnixMilli()), current})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Seen > list[j].Seen })
	return list, nil
}
