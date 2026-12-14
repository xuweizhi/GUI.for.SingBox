package bridge

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Positive checks keep rejection of malformed inputs from disabling valid updates.
func TestUpdateBoundaryEmptyIsNotAlwaysInvalid(t *testing.T) {
	backendFixtureBase(t)
	w := backendFixtureWorker(t)
	for _, tc := range []struct {
		body, include string
		nodes         int
	}{
		{"[]", "", 0},
		{"[{\"tag\":\"A\",\"type\":\"socks\"}]", "^unmatched$", 0},
		{"ss://YWVzLTEyOC1nY206cGFzc3dvcmRAZXhhbXBsZS5jb206ODM4OA==#ss-node", "", 1},
		{"ss://YWVzLTEyOC1nY206cGFzc3dvcmRAZXhhbXBsZS5jb206ODM4OA==#ss-node", "^unmatched$", 0},
	} {
		sub := subscriptionConfig{ID: "s", Type: "File", URL: "data/local/input.txt", Path: "data/subscribes/cache.json", Include: tc.include}
		backendFixtureWrite(t, sub.URL, tc.body)
		if err := saveSubscriptions([]subscriptionConfig{sub}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.updateSubscriptionByID(sub.ID, backendNetworkSettings{}); err != nil {
			t.Fatal(err)
		}
		if got := len(cachedSubscriptionNodes(sub.Path)); got != tc.nodes {
			t.Fatalf("expected %d nodes, got %d", tc.nodes, got)
		}
		if backendFixtureRead(t, sub.URL) != tc.body {
			t.Fatal("input changed")
		}
	}
}

func TestUpdateBoundarySingleUpdateProtectsDisabledSource(t *testing.T) {
	backendFixtureBase(t)
	w := NewApp().taskWorker()
	const previous = `[{"tag":"old","type":"socks"}]`
	backendFixtureWrite(t, "data/local/original.json", previous)
	backendFixtureWrite(t, "data/local/input.json", `[{"tag":"new","type":"socks"}]`)
	backendFixtureWrite(t, subscribesFilePath, `- id: first
  type: File
  url: data/local/input.json
  path: data/subscribes/../local/original.json
- id: second
  disabled: true
  type: File
  url: data/local/original.json
  path: data/subscribes/second.json
`)
	before := backendFixtureRead(t, subscribesFilePath)
	if _, err := w.updateSubscriptionByID("first", backendNetworkSettings{}); err == nil {
		t.Error("allowed overwriting a disabled source")
	}
	if backendFixtureRead(t, subscribesFilePath) != before || backendFixtureRead(t, "data/local/original.json") != previous {
		t.Error("source or metadata changed")
	}
}

func TestUpdateBoundaryMultipartUpload(t *testing.T) {
	for _, overLimit := range []bool{false, true} {
		dir := t.TempDir()
		dst := filepath.Join(dir, "sample.json")
		if err := os.WriteFile(dst, []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		body := multipart.NewWriter(&buf)
		part, err := body.CreateFormFile("file", "sample.json")
		if err != nil {
			t.Fatal(err)
		}
		prefix := buf.Len()
		if _, err = part.Write([]byte("complete")); err != nil {
			t.Fatal(err)
		}
		if err = body.Close(); err != nil {
			t.Fatal(err)
		}
		want, wantStatus, limit := "complete", http.StatusOK, buf.Len()+1
		if overLimit {
			want, wantStatus, limit = "old", http.StatusRequestEntityTooLarge, prefix+2
		}
		req := httptest.NewRequest(http.MethodPost, "/upload", &buf)
		req.Header.Set("Content-Type", body.FormDataContentType())
		out := httptest.NewRecorder()
		handleFileUpload(out, req, dir, int64(limit), nil)
		data, err := os.ReadFile(dst)
		if err != nil || string(data) != want || out.Code != wantStatus {
			t.Errorf("over limit=%t status=%d file=%q err=%v", overLimit, out.Code, data, err)
		}
		paths, err := os.ReadDir(dir)
		if err != nil || len(paths) != 1 {
			t.Error("temporary files left behind", paths, err)
		}
	}
}

func TestUpdateBoundarySuccessfulStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		out.Header().Set("Content-Type", "text/event-stream")
		out.WriteHeader(http.StatusOK)
		out.Write([]byte("data: one\n\n"))
	}))
	defer server.Close()
	result := NewApp().Requests("GET", server.URL, nil, "", RequestOptions{Stream: "demo", Proxy: "direct", Timeout: 1})
	if !result.Flag || result.Status != 200 {
		t.Errorf("successful SSE was rejected: %+v", result)
	}
}
