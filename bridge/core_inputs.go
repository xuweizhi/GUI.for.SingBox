package bridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// applySnapshot describes the files on disk now. Only the process owner can
// also know which config, launch options and local files were used at startup.
type coreInputs struct {
	active  string
	runtime string
	files   runtimeFiles
}

func snapshotCoreInputs(launch coreLaunch, dir string) coreInputs {
	if dir == "" {
		var err error
		dir, err = os.Getwd()
		if err != nil {
			return coreInputs{}
		}
	}
	identity, ok := coreProcessIdentity(launch.Args, dir)
	configPath := resolvePath(headlessCoreConfigFilePath)
	if !ok || len(identity) == 0 || identity[len(identity)-1] != "config="+canonicalProcessPath(configPath, "") {
		return coreInputs{}
	}
	if directory, found := strings.CutPrefix(identity[0], "directory="); found {
		dir = directory
		identity = identity[1:]
	}
	// Extra config files or directories may change independently.
	if len(identity) != 1 {
		return coreInputs{}
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		return coreInputs{}
	}
	if launch.Env == nil {
		launch.Env = map[string]string{}
	}
	return coreInputs{digestBytes(data), launch.digest(), snapshotRuntimeFiles(resolvePath(launch.Path), dir, data)}
}

func (a *App) coreInputsUnchanged(snap coreApplySnapshot) bool {
	coreStartMu.Lock()
	defer coreStartMu.Unlock()
	return a.sameCoreProcess() && a.coreProcess.Pid == snap.PID && a.coreStartTime == snap.Started &&
		a.coreInputs.active == snap.Active && a.coreInputs.runtime == snap.Runtime && a.coreInputs.files.unchanged()
}

// runtimeFiles records the executable and local inputs opened at startup.
// Cache databases and remote rules are managed by sing-box itself.
type runtimeFile struct {
	info     os.FileInfo
	revision string
}
type runtimeFiles map[string]runtimeFile

func snapshotRuntimeFiles(binary, directory string, config []byte) runtimeFiles {
	var root map[string]any
	if json.Unmarshal(config, &root) != nil {
		return nil
	}
	files := runtimeFiles{}
	add := func(path string) {
		if path != "" {
			if !filepath.IsAbs(path) {
				path = filepath.Join(directory, path)
			}
			// If we can't identify a file, don't assume a later apply is safe to skip.
			if _, exists := files[path]; !exists {
				info, _ := os.Stat(path)
				revision, _ := fileRevision(path)
				files[path] = runtimeFile{info, revision}
			}
		}
	}
	add(binary)
	var walk func(any)
	walk = func(value any) {
		switch v := value.(type) {
		case []any:
			for _, child := range v {
				walk(child)
			}
		case map[string]any:
			for key, child := range v {
				switch key {
				case "path":
					if v["type"] != "local" && v["type"] != "hosts" {
						continue
					}
				case "certificate_path", "key_path", "client_certificate_path", "client_key_path",
					"private_key_path", "certificate_authority_path", "static_key_path", "crl_path",
					"mca_certificate_path", "mca_key_path", "config_path", "credential_path", "secret_path", "mesh_psk_file":
				default:
					walk(child)
					continue
				}
				switch paths := child.(type) {
				case string:
					add(paths)
				case []any:
					for _, entry := range paths {
						if path, ok := entry.(string); ok {
							add(path)
						}
					}
				}
			}
		}
	}
	walk(root)
	return files
}

func (files runtimeFiles) unchanged() bool {
	for path, record := range files {
		before := record.info
		after, err := os.Stat(path)
		if before == nil || err != nil || !os.SameFile(before, after) ||
			before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) || before.Mode() != after.Mode() ||
			record.revision == "" || checkFileRevision(path, record.revision) != nil {
			return false
		}
	}
	return len(files) > 0
}
