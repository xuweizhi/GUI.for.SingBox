package bridge

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUploadKeepsPreviousFileOnFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.json")
	if err := os.WriteFile(path, []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	in := httptest.NewRequest(http.MethodPut, "/upload", strings.NewReader("longer-than-the-limit"))
	in.Header.Set("X-Filename", "data.json")
	out := httptest.NewRecorder()
	handleFileUpload(out, in, dir, 4, nil)
	if out.Code < 400 {
		t.Fatalf("expected error, got %d", out.Code)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "previous" {
		t.Errorf("failed upload returned %d but previous file now contains %q err=%v", out.Code, got, err)
	}
}

func TestReadDirDelimiters(t *testing.T) {
	backendFixtureBase(t)
	backendFixtureWrite(t, "data/english,us.json", "{}")
	backendFixtureWrite(t, "data/other|lang.json", "{}")
	result := NewApp().ReadDir("data")
	if !result.Flag {
		t.Fatal(result.Data)
	}
	records := strings.Split(result.Data, "|")
	if len(records) != 2 {
		t.Errorf("ReadDir + frontend split: 2 files decoded as %d entries, raw=%q", len(records), result.Data)
	}
}
