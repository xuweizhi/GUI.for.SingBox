package bridge

import (
	"context"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"
)

const defaultProbeBytes = 5 << 20
const maxProbeBytes = 20 << 20

var downloadSlot = make(chan struct{}, 1)

func measureHTTP(ctx context.Context, client *http.Client, kind, target string, limit int64) (m probeMetric) {
	start := time.Now()
	m = probeMetric{Kind: kind, State: "failed", Reason: "network"}
	defer func() {
		m.Elapsed = time.Since(start).Milliseconds()
		if ctx.Err() != nil && m.State != "ok" {
			m.Reason = "timeout"
		}
	}()
	req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Cache-Control", "no-store")
	if kind == "download" {
		req.Header.Set("Range", "bytes=0-"+strconv.FormatInt(limit-1, 10))
	}
	res, err := client.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	m.Reason = "response"
	if kind == "connect" {
		if res.StatusCode == 204 {
			m.State = "ok"
			m.Reason = ""
		}
		return
	}
	content, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if (res.StatusCode != 200 && res.StatusCode != 206) || content != "application/octet-stream" || res.Uncompressed || (res.Header.Get("Content-Encoding") != "" && res.Header.Get("Content-Encoding") != "identity") {
		return
	}
	var first time.Time
	buf := make([]byte, 32*1024)
	for m.Bytes < limit {
		n, readErr := res.Body.Read(buf[:min(int64(len(buf)), limit-m.Bytes)])
		if n > 0 {
			if first.IsZero() {
				first = time.Now()
				m.First = first.Sub(start).Milliseconds()
			}
			m.Bytes += int64(n)
		}
		if readErr != nil {
			if readErr != io.EOF {
				m.Reason = "interrupted"
				return
			}
			break
		}
	}
	if m.Bytes < 32768 || first.IsZero() || time.Since(first) < time.Millisecond {
		m.Reason = "tooShort"
		return
	}
	m.Speed = int64(float64(m.Bytes) / time.Since(first).Seconds())
	m.Reason = "end"
	if m.Bytes == limit {
		m.Reason = "limit"
	}
	m.State = "ok"
	return
}
