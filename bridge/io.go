package bridge

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
)

const (
	Binary = "Binary"
	Text   = "Text"
)

func fileRevision(path string) (string, error) {
	stat, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "missing", nil
	}
	if err != nil {
		return "", err
	}
	if !stat.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func checkFileRevision(path, expected string) error {
	if expected == "" {
		return nil
	}
	actual, err := fileRevision(path)
	if err != nil {
		return err
	}
	if actual != expected {
		return fmt.Errorf("%s changed since it was loaded. Reload the page and retry", filepath.Base(path))
	}
	return nil
}

func (a *App) WriteFile(path string, content string, options IOOptions) (result FlagResult) {
	return a.writeFileContext(a.Ctx, path, content, options)
}
func (a *App) writeFileContext(ctx context.Context, path, content string, options IOOptions) (result FlagResult) {
	var verified *srsCandidate
	if options.SourceStage != "" || options.SourceDigest != "" {
		if content != "" {
			return FlagResult{false, errSRSInvalid.Error()}
		}
		candidate, err := stageSRSRequest(resolvePath(path), options)
		if err != nil {
			return FlagResult{false, err.Error()}
		}
		defer candidate.close()
		if err := candidate.validate(ctx); err != nil {
			return FlagResult{false, err.Error()}
		}
		verified = candidate
	}
	log.Printf("WriteFile [%s %s]: %s", options.Mode, options.Range, path)
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()

	if verified != nil && ctx != nil && ctx.Err() != nil {
		return FlagResult{false, ctx.Err().Error()}
	}
	fullPath := resolvePath(path)
	if fullPath == resolvePath("data/user.yaml") {
		defer func() {
			if result.Flag {
				loadConfig()
			}
		}()
	}

	if err := os.MkdirAll(filepath.Dir(fullPath), os.ModePerm); err != nil {
		return FlagResult{false, err.Error()}
	}

	var data []byte
	var err error

	switch options.Mode {
	case Text:
		data = []byte(content)
	case Binary:
		data, err = base64.StdEncoding.DecodeString(content)
		if err != nil {
			return FlagResult{false, err.Error()}
		}
	default:
		return FlagResult{false, "Unsupported IO mode: " + options.Mode}
	}

	if err := checkFileRevision(fullPath, options.ExpectedSHA256); err != nil {
		return FlagResult{false, err.Error()}
	}

	if fullPath != resolvePath(profilesFilePath) && len(options.Related) == 1 &&
		(options.Related[0].Path == rulesetsFilePath || options.Related[0].Path == pluginsFilePath) {
		if err := commitResourceSource(fullPath, data, options, verified); err != nil {
			return FlagResult{false, err.Error()}
		}
		return FlagResult{true, "Success"}
	}
	if options.SourceStage != "" || options.SourceDigest != "" {
		return FlagResult{false, "unexpected staged source"}
	}
	files, err := prepareRelatedUpdates(fullPath, data, options)
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	if options.Range == "" {
		if fullPath == resolvePath(profilesFilePath) {
			if err := snapshotBeforeProfileChange(resolvePath("data"), data); err != nil {
				return FlagResult{false, err.Error()}
			}
		}
		if err := commitFileUpdates(files, func() error { return atomicWriteFile(fullPath, data, 0o600) }); err != nil {
			return FlagResult{false, err.Error()}
		}
		return FlagResult{true, "Success"}
	}

	file, err := os.OpenFile(fullPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	defer file.Close()
	if err := file.Chmod(0o600); err != nil {
		return FlagResult{false, err.Error()}
	}

	stat, err := file.Stat()
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	fileSize := stat.Size()

	var start, end int64

	start, end, err = parseByteRange(options.Range, fileSize)
	if err != nil {
		return FlagResult{false, err.Error()}
	}

	writeLength := int64(len(data))
	if writeLength != end-start+1 {
		return FlagResult{false, "data length does not match range length"}
	}

	_, err = file.WriteAt(data, start)
	if err != nil {
		return FlagResult{false, err.Error()}
	}

	return FlagResult{true, "Success"}
}

func (a *App) ReadFile(path string, options IOOptions) FlagResult {
	log.Printf("ReadFile [%s %s]: %s", options.Mode, options.Range, path)

	fullPath := resolvePath(path)

	file, err := os.Open(fullPath)
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	fileSize := stat.Size()

	start, end, err := parseByteRange(options.Range, fileSize)
	if err != nil {
		return FlagResult{false, err.Error()}
	}

	length := end - start + 1
	if length <= 0 {
		return FlagResult{true, ""}
	}
	buf := make([]byte, length)

	n, err := file.ReadAt(buf, start)
	if err != nil && err != io.EOF {
		return FlagResult{false, err.Error()}
	}
	buf = buf[:n]

	switch options.Mode {
	case Text:
		return FlagResult{true, string(buf)}
	case Binary:
		return FlagResult{true, base64.StdEncoding.EncodeToString(buf)}
	default:
		return FlagResult{false, "Unsupported IO mode: " + options.Mode}
	}
}

func (a *App) MoveFile(source string, target string) FlagResult {
	log.Printf("MoveFile: %s -> %s", source, target)

	fullSource := resolvePath(source)
	fullTarget := resolvePath(target)

	if err := os.MkdirAll(filepath.Dir(fullTarget), os.ModePerm); err != nil {
		return FlagResult{false, err.Error()}
	}

	if err := os.Rename(fullSource, fullTarget); err != nil {
		return FlagResult{false, err.Error()}
	}

	return FlagResult{true, "Success"}
}

func (a *App) RemoveFile(path string) FlagResult {
	log.Printf("RemoveFile: %s", path)

	fullPath, err := safeRemovalPath(path)
	if err != nil {
		return FlagResult{false, err.Error()}
	}

	if err := os.RemoveAll(fullPath); err != nil {
		return FlagResult{false, err.Error()}
	}

	return FlagResult{true, "Success"}
}

func safeRemovalPath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("refusing to remove an empty path")
	}

	fullPath := resolvePath(path)
	basePath := resolvePath("")
	if rel, err := filepath.Rel(fullPath, basePath); err == nil && filepath.IsLocal(rel) {
		return "", errors.New("refusing to remove the application directory")
	}
	volume := filepath.VolumeName(fullPath)
	root := filepath.ToSlash(volume + string(filepath.Separator))
	if fullPath == root {
		return "", errors.New("refusing to remove a filesystem root")
	}
	return fullPath, nil
}

func (a *App) CopyFile(src string, dst string) FlagResult {
	log.Printf("CopyFile: %s -> %s", src, dst)

	srcPath := resolvePath(src)
	dstPath := resolvePath(dst)

	srcFile, err := os.Open(srcPath)
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	defer srcFile.Close()

	srcInfo, err := srcFile.Stat()
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	if dstInfo, err := os.Stat(dstPath); err == nil && os.SameFile(srcInfo, dstInfo) {
		return FlagResult{true, "Success"}
	}

	if err := os.MkdirAll(filepath.Dir(dstPath), os.ModePerm); err != nil {
		return FlagResult{false, err.Error()}
	}

	dstFile, err := os.CreateTemp(filepath.Dir(dstPath), "."+filepath.Base(dstPath)+".tmp-*")
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	tempPath := dstFile.Name()
	defer func() {
		if tempPath != "" {
			_ = os.Remove(tempPath)
		}
	}()

	if err := copyResourceBytes(dstFile, srcFile, dstPath); err != nil {
		_ = dstFile.Close()
		return FlagResult{false, err.Error()}
	}
	if err := dstFile.Chmod(srcInfo.Mode().Perm()); err != nil {
		_ = dstFile.Close()
		return FlagResult{false, err.Error()}
	}
	if err := dstFile.Close(); err != nil {
		return FlagResult{false, err.Error()}
	}
	if err := os.Rename(tempPath, dstPath); err != nil {
		return FlagResult{false, err.Error()}
	}
	tempPath = ""

	return FlagResult{true, "Success"}
}

func (a *App) MakeDir(path string) FlagResult {
	log.Printf("MakeDir: %s", path)

	fullPath := resolvePath(path)

	if err := os.MkdirAll(fullPath, os.ModePerm); err != nil {
		return FlagResult{false, err.Error()}
	}

	return FlagResult{true, "Success"}
}

// Keep the existing wire format for ordinary names. Escape the delimiters
// and percent itself so names containing literal escape sequences round-trip.
var escapeEntryName = strings.NewReplacer("%", "%25", ",", "%2C", "|", "%7C")

func (a *App) ReadDir(path string) FlagResult {
	log.Printf("ReadDir: %s", path)

	fullPath := resolvePath(path)

	files, err := os.ReadDir(fullPath)
	if err != nil {
		return FlagResult{false, err.Error()}
	}

	var result []string

	for _, file := range files {
		if info, err := file.Info(); err == nil {
			result = append(result, fmt.Sprintf("%s,%d,%t", escapeEntryName.Replace(info.Name()), info.Size(), info.IsDir()))
		}
	}

	return FlagResult{true, strings.Join(result, "|")}
}

func (a *App) AbsolutePath(path string) FlagResult {
	log.Printf("AbsolutePath: %s", path)

	absPath := resolvePath(path)

	return FlagResult{true, absPath}
}

func (a *App) UnzipZIPFile(path string, output string) FlagResult {
	log.Printf("UnzipZIPFile: %s -> %s", path, output)

	fullPath := resolvePath(path)
	outputPath := resolvePath(output)

	archive, err := zip.OpenReader(fullPath)
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	defer archive.Close()

	failures := []string{}
	for _, f := range archive.File {
		filePath, ok := archiveEntryPath(outputPath, f.Name)
		if !ok {
			failures = append(failures, archiveExtractError(f.Name, fmt.Errorf("invalid archive path")))
			continue
		}

		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(filePath, os.ModePerm); err != nil {
				failures = append(failures, archiveExtractError(f.Name, err))
			}
			continue
		}

		if err := os.MkdirAll(filepath.Dir(filePath), os.ModePerm); err != nil {
			failures = append(failures, archiveExtractError(f.Name, err))
			continue
		}

		fileInArchive, err := f.Open()
		if err != nil {
			failures = append(failures, archiveExtractError(f.Name, err))
			continue
		}

		dstFile, err := os.OpenFile(filePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, f.Mode())
		if err != nil {
			fileInArchive.Close()
			failures = append(failures, archiveExtractError(f.Name, err))
			continue
		}

		if _, err := io.Copy(dstFile, fileInArchive); err != nil {
			fileInArchive.Close()
			dstFile.Close()
			failures = append(failures, archiveExtractError(f.Name, err))
			continue
		}

		closeErr := fileInArchive.Close()
		if err := dstFile.Close(); closeErr == nil {
			closeErr = err
		}
		if closeErr != nil {
			failures = append(failures, archiveExtractError(f.Name, closeErr))
			continue
		}
	}

	return archiveExtractResult("ZIP archive", failures)
}

func (a *App) UnzipTarGZFile(path string, output string) FlagResult {
	log.Printf("UnzipTarGZFile: %s -> %s", path, output)

	fullPath := resolvePath(path)
	outputPath := resolvePath(output)

	gzipFile, err := os.Open(fullPath)
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	defer gzipFile.Close()

	gzipReader, err := gzip.NewReader(gzipFile)
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	defer gzipReader.Close()

	tarReader := tar.NewReader(gzipReader)
	failures := []string{}

	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return FlagResult{false, err.Error()}
		}

		filePath, ok := archiveEntryPath(outputPath, header.Name)
		if !ok {
			failures = append(failures, archiveExtractError(header.Name, fmt.Errorf("invalid archive path")))
			continue
		}

		if header.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(filePath, os.ModePerm); err != nil {
				failures = append(failures, archiveExtractError(header.Name, err))
			}
			continue
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != 0 {
			continue
		}

		if err := os.MkdirAll(filepath.Dir(filePath), os.ModePerm); err != nil {
			failures = append(failures, archiveExtractError(header.Name, err))
			continue
		}

		dstFile, err := os.OpenFile(filePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, header.FileInfo().Mode())
		if err != nil {
			failures = append(failures, archiveExtractError(header.Name, err))
			continue
		}

		if _, err := io.Copy(dstFile, tarReader); err != nil {
			dstFile.Close()
			failures = append(failures, archiveExtractError(header.Name, err))
			continue
		}

		if err := dstFile.Close(); err != nil {
			failures = append(failures, archiveExtractError(header.Name, err))
			continue
		}
	}

	return archiveExtractResult("tar.gz archive", failures)
}

func (a *App) UnzipGZFile(path string, output string) FlagResult {
	log.Printf("UnzipGZFile: %s -> %s", path, output)

	fullPath := resolvePath(path)
	outputPath := resolvePath(output)

	gzipFile, err := os.Open(fullPath)
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	defer gzipFile.Close()

	gzipReader, err := gzip.NewReader(gzipFile)
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	defer gzipReader.Close()

	if err := os.MkdirAll(filepath.Dir(outputPath), os.ModePerm); err != nil {
		return FlagResult{false, err.Error()}
	}

	outputFile, err := os.Create(outputPath)
	if err != nil {
		return FlagResult{false, err.Error()}
	}

	if _, err := io.Copy(outputFile, gzipReader); err != nil {
		outputFile.Close()
		return FlagResult{false, err.Error()}
	}
	if err := outputFile.Close(); err != nil {
		return FlagResult{false, err.Error()}
	}

	return FlagResult{true, "Success"}
}

func archiveEntryPath(outputPath, entryName string) (string, bool) {
	cleanName := filepath.Clean(filepath.FromSlash(entryName))
	if cleanName == "." || filepath.IsAbs(cleanName) {
		return "", false
	}

	targetPath := filepath.Join(outputPath, cleanName)
	rel, err := filepath.Rel(outputPath, targetPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", false
	}

	return filepath.ToSlash(targetPath), true
}

func archiveExtractError(entryName string, err error) string {
	return fmt.Sprintf("%s: %v", entryName, err)
}

func archiveExtractResult(kind string, failures []string) FlagResult {
	if len(failures) == 0 {
		return FlagResult{true, "Success"}
	}

	if len(failures) > 5 {
		return FlagResult{
			false,
			fmt.Sprintf(
				"%s extracted with %d failure(s): %s; ...",
				kind,
				len(failures),
				strings.Join(failures[:5], "; "),
			),
		}
	}

	return FlagResult{
		false,
		fmt.Sprintf(
			"%s extracted with %d failure(s): %s",
			kind,
			len(failures),
			strings.Join(failures, "; "),
		),
	}
}

func (a *App) FileExists(path string) FlagResult {
	log.Printf("FileExists: %s", path)

	path = resolvePath(path)

	_, err := os.Stat(path)
	if err == nil {
		return FlagResult{true, "true"}
	}

	if os.IsNotExist(err) {
		return FlagResult{true, "false"}
	}

	return FlagResult{false, err.Error()}
}

func (a *App) FileSHA256(path string) FlagResult {
	log.Printf("FileSHA256: %s", path)

	fullPath := resolvePath(path)

	file, err := os.Open(fullPath)
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	if stat.IsDir() {
		return FlagResult{false, "path is a directory"}
	}

	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return FlagResult{false, err.Error()}
	}

	return FlagResult{true, fmt.Sprintf("%x", hash.Sum(nil))}
}
