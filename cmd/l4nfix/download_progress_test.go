//go:build windows

package main

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

type resumedBody struct {
	ready  chan struct{}
	resume <-chan struct{}
	tail   io.Reader
}

func (r *resumedBody) Read(p []byte) (int, error) {
	if r.ready != nil {
		close(r.ready)
		r.ready = nil
	}
	<-r.resume
	return r.tail.Read(p)
}

func TestDownloadProgressWeightsConcurrentDownloads(t *testing.T) {
	var last downloadSnapshot
	ctx := withDownloadProgress(context.Background(), func(s downloadSnapshot) { last = s })
	small := reserveDownload(ctx, 10)
	large := reserveDownload(ctx, 90)
	ready, resume := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		src := io.MultiReader(strings.NewReader(strings.Repeat("a", 20)),
			&resumedBody{ready, resume, strings.NewReader(strings.Repeat("b", 70))})
		_, err := large.copy(io.Discard, src)
		done <- err
	}()
	defer func() {
		close(resume)
		if err := <-done; err != nil {
			t.Error(err)
		}
		if last != (downloadSnapshot{written: 100, total: 100}) {
			t.Fatal(last)
		}
		if pct, caption := last.display(); pct != 99 || !strings.Contains(caption, "校验") {
			t.Fatal(pct, caption)
		}
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("large download did not reach checkpoint")
	}
	if _, err := small.copy(io.Discard, strings.NewReader(strings.Repeat("c", 10))); err != nil {
		t.Fatal(err)
	}
	if last != (downloadSnapshot{written: 30, total: 100, active: 1}) {
		t.Fatal(last)
	}
	if pct, caption := last.display(); pct != 30 || !strings.HasPrefix(caption, "下载 30%") {
		t.Fatal(pct, caption)
	}
}

func TestDownloadProgressLateDiscoveryShortAndOversize(t *testing.T) {
	var last downloadSnapshot
	ctx := withDownloadProgress(context.Background(), func(s downloadSnapshot) { last = s })
	early := reserveDownload(ctx, 10)
	if n, err := early.copy(io.Discard, strings.NewReader("0123456789!")); n != 11 || err != nil {
		t.Fatal(n, err)
	}
	if last.written != 10 || last.total != 10 {
		t.Fatal("excess response byte was counted", last)
	}
	late := reserveDownload(ctx, 30)
	if n, err := late.copy(io.Discard, strings.NewReader("short")); n != 5 || err != nil {
		t.Fatal(n, err)
	}
	if pct, _ := last.display(); last.written != 15 || last.total != 40 || pct != 37 {
		t.Fatal("short transfer counted as complete", last, pct)
	}
	var next downloadSnapshot
	reserveDownload(withDownloadProgress(context.Background(), func(s downloadSnapshot) { next = s }), 42)
	if next.written != 0 || next.total != 42 {
		t.Fatal("new task inherited previous bytes", next)
	}
}
