package bridge

import (
	"bufio"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var (
	srsSlot           = make(chan struct{}, 1)
	errSRSInvalid     = errors.New("SRS_INVALID: corrupt or incomplete binary rule-set")
	errSRSLimit       = errors.New("SRS_LIMIT: binary rule-set exceeds the verification limit")
	errSRSRollback    = errors.New("SRS_ROLLBACK: verify the rule-set file and its metadata before retrying")
	errSRSChanged     = errors.New("SRS_CHANGED: rule-set input changed during verification")
	errSRSUnavailable = errors.New("SRS_UNAVAILABLE: cannot verify with the selected core")
)

func srsLimit(key string, fallback int64) int64 {
	n, err := strconv.ParseInt(os.Getenv(key), 10, 64)
	if err != nil || n <= 0 || n > (1<<40) {
		return fallback
	}
	return n
}
func srsMaxBytes() int64 { return srsLimit("GSB_SRS_MAX_BYTES", 128<<20) }

// Apply the cap while staging, also for chunked HTTP responses. Only rule-set
// downloads and copies use this suffix, generated independently by both clients.
func isResourceStage(base string) bool {
	const marker = ".update-"
	i := strings.LastIndex(base, marker)
	if i <= 0 {
		return false
	}
	suffix := base[i+len(marker):]
	if shaPattern.MatchString(suffix) {
		return true
	}
	// crypto/rand.Text emits a 128-bit token using base32.
	if len(suffix) != 26 {
		return false
	}
	for _, r := range suffix {
		if (r < 'A' || r > 'Z') && (r < '2' || r > '7') {
			return false
		}
	}
	return true
}

func copyResourceBytes(dst io.Writer, src io.Reader, path string) error {
	if !isResourceStage(filepath.Base(path)) {
		_, err := io.Copy(dst, src)
		return err
	}
	return copySRSBounded(dst, src, srsMaxBytes())
}
func copySRSBounded(dst io.Writer, src io.Reader, limit int64) error {
	n, err := io.Copy(dst, io.LimitReader(src, limit+1))
	if n > limit {
		return errSRSLimit
	}
	return err
}

type srsReader struct {
	ctx context.Context
	r   io.Reader
}

func (r srsReader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(buf)
}

// sing-box may stop as soon as the declared number of rules has been
// decoded. Finish reading the zlib stream ourselves, including its Adler-32.
// A ByteReader prevents zlib from consuming unrelated trailing bytes.
func checkSRSFrame(ctx context.Context, file io.Reader, limit int64) error {
	input := bufio.NewReader(srsReader{ctx, file})
	var header [4]byte
	if _, err := io.ReadFull(input, header[:]); err != nil || string(header[:3]) != "SRS" {
		return errSRSInvalid
	}
	if header[3] == 0 || header[3] > 5 {
		return errSRSUnavailable
	}
	stream, err := zlib.NewReader(input)
	if err != nil {
		return errSRSInvalid
	}
	err = copySRSBounded(io.Discard, srsReader{ctx, stream}, limit)
	closeErr := stream.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, errSRSLimit) {
		return err
	}
	if err != nil || closeErr != nil {
		return errSRSInvalid
	}
	if _, err = input.ReadByte(); err != io.EOF {
		return errSRSInvalid
	}
	return nil
}

type srsCandidate struct {
	dest, path, source, digest, binary string
	original, core                     os.FileInfo
	private                            *os.File
	dir                                string
}

func regularSRSFile(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return nil, errSRSInvalid
	}
	if info.Size() > srsMaxBytes() {
		return nil, errSRSLimit
	}
	return info, nil
}

// Call with the writer lock held. Only accept the current owner's own input,
// never a client-selected verification program or arbitrary staging path.
func prepareSRS(entry resourceOwner, dest, stage, digest string) (*srsCandidate, error) {
	if entry.Format != "binary" || entry.Disabled || entry.ID == "" || resolvePath(entry.Path) != dest {
		return nil, errSRSInvalid
	}
	c := &srsCandidate{dest: dest, path: stage, digest: digest, binary: resolvePath(launchSettings().Path)}
	if entry.Type == "File" && entry.URL != "" {
		c.source = resolvePath(entry.URL)
		if _, err := regularSRSFile(c.source); err != nil {
			return nil, err
		}
		if (resourcePathKey(c.source) == resourcePathKey(dest)) != (stage == "") {
			return nil, errSRSChanged
		}
	} else if entry.Type != "Http" || stage == "" {
		return nil, errSRSInvalid
	}
	if stage == "" {
		c.path = dest
	}
	if stat, err := os.Lstat(dest); !os.IsNotExist(err) && (err != nil || !stat.Mode().IsRegular()) {
		return nil, errSRSInvalid
	}
	var err error
	c.original, err = regularSRSFile(c.path)
	if err != nil {
		return nil, err
	}
	c.core, err = os.Lstat(c.binary)
	if err != nil || !c.core.Mode().IsRegular() {
		return nil, errSRSUnavailable
	}
	return c, nil
}

func (c *srsCandidate) close() {
	if c.private != nil {
		_ = c.private.Close()
	}
	if c.dir != "" {
		_ = os.RemoveAll(c.dir)
	}
}

func (c *srsCandidate) validate(parent context.Context) error {
	if parent == nil {
		parent = context.Background()
	}
	select {
	case srsSlot <- struct{}{}:
		defer func() { <-srsSlot }()
	case <-parent.Done():
		return parent.Err()
	}
	timeout := min(srsLimit("GSB_SRS_TIMEOUT_SECONDS", 10), 3600)
	ctx, cancel := context.WithTimeout(parent, time.Duration(timeout)*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	src, err := os.Open(c.path)
	if err != nil {
		return errSRSChanged
	}
	defer src.Close()
	if info, err := src.Stat(); err != nil || !os.SameFile(c.original, info) {
		return errSRSChanged
	}
	c.dir, err = os.MkdirTemp("", "gsb-srs-*")
	if err != nil {
		return errSRSUnavailable
	}
	name := filepath.Join(c.dir, "candidate.srs")
	dst, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errSRSUnavailable
	}
	h := sha256.New()
	err = copySRSBounded(io.MultiWriter(dst, h), srsReader{ctx, src}, srsMaxBytes())
	closeErr := dst.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return errSRSUnavailable
	}
	actual := fmt.Sprintf("%x", h.Sum(nil))
	if c.digest != "" && c.digest != actual {
		return errSRSChanged
	}
	c.digest = actual
	c.private, err = os.Open(name)
	if err != nil {
		return errSRSUnavailable
	}
	if err := checkSRSFrame(ctx, c.private, srsLimit("GSB_SRS_MAX_EXPANDED_BYTES", 512<<20)); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, c.binary, "rule-set", "match", "--disable-color", "-f", "binary", name, "srs-check.invalid")
	cmd.Dir = c.dir
	cmd.Env = []string{"HOME=" + c.dir, "TMPDIR=" + c.dir, "LANG=C"}
	// Discard both output streams. Parser messages can contain rule data.
	err = cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return errSRSUnavailable
	}
	return nil
}

// Called again under the writer lock. Never publish from the public stage.
func (c *srsCandidate) recheck() error {
	core, err := os.Lstat(c.binary)
	if resolvePath(launchSettings().Path) != c.binary || err != nil || !os.SameFile(c.core, core) || core.Size() != c.core.Size() || core.ModTime() != c.core.ModTime() {
		return errSRSChanged
	}
	if stat, err := os.Lstat(c.dest); !os.IsNotExist(err) && (err != nil || !stat.Mode().IsRegular()) {
		return errSRSChanged
	}
	info, err := regularSRSFile(c.path)
	if err != nil || !os.SameFile(info, c.original) || checkFileRevision(c.path, c.digest) != nil {
		return errSRSChanged
	}
	if c.source != "" && c.source != c.path {
		if _, err := regularSRSFile(c.source); err != nil || checkFileRevision(c.source, c.digest) != nil {
			return errSRSChanged
		}
	}
	if _, err := c.private.Seek(0, io.SeekStart); err != nil {
		return errSRSChanged
	}
	h := sha256.New()
	if err := copySRSBounded(h, c.private, srsMaxBytes()); err != nil || fmt.Sprintf("%x", h.Sum(nil)) != c.digest {
		return errSRSChanged
	}
	_, err = c.private.Seek(0, io.SeekStart)
	return err
}
func (c *srsCandidate) publish() error {
	if c.dest == c.path {
		return nil
	}
	// Guard even a write through an already open descriptor after recheck.
	checked := &verifiedSRSReader{source: io.LimitReader(c.private, srsMaxBytes()+1), hash: sha256.New(), expected: c.digest}
	return atomicWriteFrom(c.dest, checked, 0600)
}

type verifiedSRSReader struct {
	source   io.Reader
	hash     hash.Hash
	expected string
}

func (r *verifiedSRSReader) Read(b []byte) (int, error) {
	n, err := r.source.Read(b)
	_, _ = r.hash.Write(b[:n])
	if err == io.EOF && fmt.Sprintf("%x", r.hash.Sum(nil)) != r.expected {
		return n, errSRSChanged
	}
	return n, err
}

func commitRuleSetFile(metadata fileUpdate, write func() error) error {
	err := commitFileUpdates([]fileUpdate{metadata}, write)
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) && len(joined.Unwrap()) > 1 {
		return errSRSRollback
	}
	return err
}
