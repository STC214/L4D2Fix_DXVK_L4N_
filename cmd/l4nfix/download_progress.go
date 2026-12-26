//go:build windows

package main

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"
)

type downloadSnapshot struct {
	written, total int64
	active         int
}

func (s downloadSnapshot) display() (int, string) {
	if s.total <= 0 {
		return 0, "检查待下载资源…"
	}
	// Only guarded may mark the operation complete, after all checks and writes.
	pct := min(99, int(s.written*100/s.total))
	size := fmt.Sprintf("%.2f / %.2f MiB", float64(s.written)/(1<<20), float64(s.total)/(1<<20))
	if s.active != 0 {
		return pct, fmt.Sprintf("下载 %d%% · %s", pct, size)
	}
	return pct, "已下载 " + size + " · 检查 / 校验"
}

type downloadProgressKey struct{}

type downloadProgress struct {
	mu       sync.Mutex
	snapshot downloadSnapshot
	last     time.Time
	report   func(downloadSnapshot)
}

func withDownloadProgress(ctx context.Context, report func(downloadSnapshot)) context.Context {
	return context.WithValue(ctx, downloadProgressKey{}, &downloadProgress{report: report})
}

// The denominator contains the missing downloads discovered so far. A later
// phase can add work (e.g. L4N needs its Workshop payload to plan backup versions).
// Serialize notification as well as accounting so parallel workers never post
// an old snapshot after a newer one.
func (p *downloadProgress) change(bytes, total int64, active int, force bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.snapshot.written += bytes
	p.snapshot.total += total
	p.snapshot.active += active
	now := time.Now()
	if force || now.Sub(p.last) >= 150*time.Millisecond {
		p.last = now
		p.report(p.snapshot)
	}
}

// One ticket per actual transfer, reserved when the item enters the plan.
type downloadTransfer struct {
	progress  *downloadProgress
	remaining int64
}

func reserveDownload(ctx context.Context, size int64) *downloadTransfer {
	p, _ := ctx.Value(downloadProgressKey{}).(*downloadProgress)
	if p == nil || size <= 0 {
		return nil
	}
	p.change(0, size, 0, true)
	return &downloadTransfer{progress: p, remaining: size}
}

type downloadProgressWriter struct {
	dst      io.Writer
	transfer *downloadTransfer
}

func (w downloadProgressWriter) Write(b []byte) (int, error) {
	n, err := w.dst.Write(b)
	if count := min(int64(n), w.transfer.remaining); count > 0 {
		w.transfer.remaining -= count
		w.transfer.progress.change(count, 0, 0, false)
	}
	return n, err
}

func (d *downloadTransfer) copy(dst io.Writer, src io.Reader) (int64, error) {
	if d == nil {
		return io.Copy(dst, src)
	}
	d.progress.change(0, 0, 1, true)
	defer d.progress.change(0, 0, -1, true)
	return io.Copy(downloadProgressWriter{dst, d}, src)
}

func updateDownloadUI(s downloadSnapshot) {
	pct, text := s.display()
	setProgress(pct)
	setStatus(text)
}
