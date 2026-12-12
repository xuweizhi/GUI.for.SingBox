package bridge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestWebSessionRevocationAndExpiry(t *testing.T) {
	a := &headlessAuth{token: "test-only"}
	identify := func(cookie *http.Cookie) *webIdentity {
		r := httptest.NewRequest("GET", webUISessionEndpoint, nil)
		r.AddCookie(cookie)
		return a.identify(httptest.NewRecorder(), r)
	}
	first, second := testLogin(t, a), testLogin(t, a)
	one, two := identify(first), identify(second)
	if one.owner == two.owner || one.owner == first.Value {
		t.Fatal("public ID collision")
	}
	stream := make(chan struct{})
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(stream)
			<-r.Context().Done()
		})).ServeHTTP(httptest.NewRecorder(), req)
	}()
	<-stream
	id, _ := json.Marshal(two.owner)
	out, e := one.sessionsRPC(rpcRequest{Method: "RevokeWebSession", Args: []json.RawMessage{id}})
	if e != nil || len(out.([]sessionInfo)) != 1 || identify(first) == nil || identify(second) != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream alive after revoke")
	}
	for _, s := range a.sessions {
		s.seen = time.Now().Add(-sessionIdle)
	}
	one.touch("ListOperations")
	if identify(first) != nil || one.ctx.Err() == nil {
		t.Fatal("idle extended by polling")
	}
	third := testLogin(t, a)
	for _, s := range a.sessions {
		s.created = time.Now().Add(-sessionLifetime)
	}
	if identify(third) != nil {
		t.Fatal("absolute lifetime exceeded")
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "Bearer "+a.token)
	if !a.authorize(httptest.NewRecorder(), r) {
		t.Fatal("bearer unavailable")
	}
}
func TestWebLoginLimits(t *testing.T) {
	auth := &headlessAuth{token: "test-only"}
	cookie := testLogin(t, auth)
	post := func(token string) int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", webUISessionEndpoint, strings.NewReader(`{"token":"`+token+`"}`))
		r.Header.Set("Content-Type", "application/json")
		auth.handleSession(w, r)
		return w.Code
	}
	for range 5 {
		if post("wrong") != 401 {
			t.Fatal("wrong challenge")
		}
	}
	if post(auth.token) != 429 {
		t.Fatal("no cooldown")
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(cookie)
	if !auth.authorize(httptest.NewRecorder(), r) {
		t.Fatal("cooldown revoked active session")
	}
	auth.prune(time.Now().Add(2 * time.Minute))
	for range 31 {
		testLogin(t, auth)
	}
	if post(auth.token) != 409 {
		t.Fatal("session limit")
	}
}

func TestLogoutDisconnectsBothWebSocketPeers(t *testing.T) {
	auth := &headlessAuth{token: "fixture-only"}
	session := testLogin(t, auth)
	ready := make(chan struct{})
	stopped := make(chan struct{})
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(stopped)
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "Bearer controller" {
			t.Error("unexpected controller credentials")
		}
		up := websocket.Upgrader{}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		close(ready)
		_, _, _ = ws.ReadMessage()
	}))
	defer controller.Close()
	app := NewApp()
	server := httptest.NewServer(auth.wrap(http.HandlerFunc(app.handleCoreWebSocketProxy)))
	defer server.Close()
	endpoint := "ws" + strings.TrimPrefix(server.URL, "http") + webUICoreWSEndpoint + controller.Listener.Addr().String() + "/traffic"
	ws, _, err := websocket.DefaultDialer.Dial(endpoint, http.Header{"Cookie": {session.Name + "=" + session.Value}, "Authorization": {"Bearer controller"}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	select {
	case <-ready:
	case <-time.After(2 * time.Second):
		t.Fatal("controller did not connect")
	}
	req := httptest.NewRequest("DELETE", webUISessionEndpoint, nil)
	req.AddCookie(session)
	auth.handleSession(httptest.NewRecorder(), req)
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("controller remained connected")
	}
	ws.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err = ws.ReadMessage(); err == nil {
		t.Fatal("client remained connected")
	}
}
