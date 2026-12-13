package bridge

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCoreRuntimeFiles(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "binary")
	rules := filepath.Join(dir, "rules.srs")
	config := []byte(`{"route":{"rule_set":[{"type":"local","path":"rules.srs"}]},"experimental":{"cache_file":{"path":"cache.db"}}}`)
	write := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(binary)
	if snapshotRuntimeFiles(binary, dir, config).unchanged() {
		t.Fatal("missing file must prevent skipping a restart")
	}
	write(rules)
	for _, path := range []string{rules, binary} {
		files := snapshotRuntimeFiles(binary, dir, config)
		write(filepath.Join(dir, "cache.db"))
		if !files.unchanged() {
			t.Fatal("a cache write invalidated runtime inputs")
		}
		temp := path + ".new"
		write(temp)
		if err := os.Rename(temp, path); err != nil {
			t.Fatal(err)
		}
		if files.unchanged() {
			t.Fatalf("replacement of %s was missed", path)
		}
	}
}
