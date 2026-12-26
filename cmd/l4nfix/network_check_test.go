//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type networkProbeBody struct {
	reads  int
	closed bool
	empty  bool
}

func (b *networkProbeBody) Read(p []byte) (int, error) {
	b.reads += len(p)
	if b.empty {
		return 0, io.EOF
	}
	p[0] = 'P'
	return 1, nil
}
func (b *networkProbeBody) Close() error { b.closed = true; return nil }

func TestNetworkProbeBoundedAndClosed(t *testing.T) {
	for _, status := range []int{200, 206, 403, 429, 500} {
		for _, empty := range []bool{false, true} {
			t.Run(fmt.Sprint(status, empty), func(t *testing.T) {
				body := &networkProbeBody{empty: empty}
				c := &http.Client{Transport: workshopTransport(func(r *http.Request) (*http.Response, error) {
					if r.Method != "GET" || r.Header.Get("Range") != "bytes=0-0" {
						return nil, fmt.Errorf("not a bounded GET")
					}
					return &http.Response{StatusCode: status, Header: make(http.Header), Body: body}, nil
				})}
				err := probeDownload(context.Background(), c, "https://cdn.steamusercontent.com/test")
				wantPass := (status == 200 || status == 206) && !empty
				if (err == nil) != wantPass || !body.closed || body.reads > 1 {
					t.Fatalf("err=%v body=%+v", err, body)
				}
			})
		}
	}
}

func TestNetworkCheckAllResourcesAndIndependentFailures(t *testing.T) {
	for _, failure := range []string{"", "steam", "github", "backup", "preset", "missing", "duplicate", "badhost", "empty"} {
		t.Run(failure, func(t *testing.T) {
			var mu sync.Mutex
			seen := map[string]int{}
			var details []workshopDetail
			platforms := append([]workshopPlatform(nil), workshopPlatforms...)
			platforms = append(platforms, workshopPlatform{"preset", "素材", skeetoModIDs[0]})
			for i, p := range platforms {
				d := workshopDetail{ID: p.ID, Result: 1, AppID: 550, Content: fmt.Sprint(i + 100), Updated: 1, Size: 123,
					URL: "https://cdn.steamusercontent.com/" + p.Kind}
				if failure == "missing" && p.Kind == "evolved" {
					continue
				}
				if failure == "badhost" && p.Kind == "l4n" {
					d.URL = "https://untrusted.invalid/file"
				}
				details = append(details, d)
				if failure == "duplicate" && p.Kind == "evolved" {
					details = append(details, d)
				}
			}
			c := &http.Client{Transport: workshopTransport(func(r *http.Request) (*http.Response, error) {
				if err := r.Context().Err(); err != nil {
					return nil, err
				}
				mu.Lock()
				seen[r.URL.Host+r.URL.Path]++
				mu.Unlock()
				status, payload := 200, "P"
				switch r.URL.Host {
				case "api.steampowered.com":
					if failure == "steam" {
						return nil, fmt.Errorf("TLS handshake timeout")
					}
					if err := r.ParseForm(); err != nil || r.Form.Get("itemcount") != "4" {
						return nil, fmt.Errorf("missing four Steam IDs")
					}
					b, _ := json.Marshal(map[string]any{"response": map[string]any{"publishedfiledetails": details}})
					payload = string(b)
				case "api.github.com":
					if r.URL.Path == "/repos/STC214/l4n-releases/releases" {
						if failure == "backup" {
							status = 503
						} else {
							b, _ := json.Marshal([]dxvkRelease{l4nReleaseFixture("2.58.0", []byte("archive"))})
							payload = string(b)
						}
					} else if failure == "github" {
						status = 429
					} else {
						b, _ := json.Marshal(dxvkUpdateRelease([]byte("archive")))
						payload = string(b)
					}
				default:
					if r.Header.Get("Range") != "bytes=0-0" {
						return nil, fmt.Errorf("full download requested")
					}
					if failure == "preset" && r.URL.Path == "/preset" {
						status = 403
					}
					if failure == "empty" {
						payload = ""
					}
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload))}, nil
			})}
			p := networkCheckProgress{total: networkCheckTotal()}
			reports := map[string]networkCheckResult{}
			err := checkAllResourceNetwork(context.Background(), c, c, func(r networkCheckResult) {
				p.add(r)
				reports[r.name] = r
			})
			backupReport := reports["L4N 备份仓库/下载链路"]
			if (err == nil) != (failure == "") {
				t.Fatalf("failure=%s err=%v", failure, err)
			}
			wantSkipped := map[string]int{"steam": 4, "github": 1}[failure]
			if p.done != 8 || len(reports) != p.done || p.skipped != wantSkipped || backupReport.name == "" {
				t.Fatalf("progress: %+v; reports: %+v", p, reports)
			}
			wantFailed := 1
			switch failure {
			case "":
				wantFailed = 0
			case "empty":
				wantFailed = 6 // All four Steam downloads, DXVK, and L4N backup.
			}
			if p.failed != wantFailed || (backupReport.err != nil) != (failure == "empty" || failure == "backup") {
				t.Fatalf("failure=%s progress=%+v backup=%+v", failure, p, backupReport)
			}
			if seen["api.github.com/repos/doitsujin/dxvk/releases/latest"] == 0 || seen["api.steampowered.com/ISteamRemoteStorage/GetPublishedFileDetails/v1/"] == 0 {
				t.Fatal("one source skipped after the other failed")
			}
			if failure == "badhost" && seen["untrusted.invalid/file"] != 0 {
				t.Fatal("untrusted download host accessed")
			}
			if failure == "duplicate" && (seen["cdn.steamusercontent.com/evolved"] != 0 || seen["cdn.steamusercontent.com/preset"] != 1) {
				t.Fatalf("ambiguous metadata affected downloads: %v", seen)
			}
		})
	}
}

func TestNetworkCheckBackupReportsWhileSteamIsBlocked(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	steamStarted, backupReported := make(chan struct{}), make(chan struct{})
	c := &http.Client{Transport: workshopTransport(func(r *http.Request) (*http.Response, error) {
		payload := "P"
		switch r.URL.Host {
		case "api.steampowered.com":
			close(steamStarted)
			<-r.Context().Done()
			return nil, r.Context().Err()
		case "api.github.com":
			var data any = dxvkUpdateRelease([]byte("archive"))
			if r.URL.Path == "/repos/STC214/l4n-releases/releases" {
				data = []dxvkRelease{l4nReleaseFixture("2.58.0", []byte("archive"))}
			}
			b, _ := json.Marshal(data)
			payload = string(b)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload))}, nil
	})}
	done := make(chan error, 1)
	go func() {
		done <- checkAllResourceNetwork(ctx, c, c, func(r networkCheckResult) {
			if r.name == "L4N 备份仓库/下载链路" && r.err == nil {
				close(backupReported)
			}
		})
	}()
	select {
	case <-steamStarted:
	case <-ctx.Done():
		t.Fatal("Steam request never started")
	}
	select {
	case <-backupReported:
	case <-time.After(time.Second):
		cancel()
		<-done
		t.Fatal("backup could not finish independently of blocked Steam")
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("blocked Steam request reported success after cancellation")
	}
}

func TestNetworkCheckCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := &http.Client{Transport: workshopTransport(func(r *http.Request) (*http.Response, error) { return nil, r.Context().Err() })}
	p := networkCheckProgress{total: networkCheckTotal()}
	if err := checkAllResourceNetwork(ctx, c, c, p.add); err == nil {
		t.Fatal("cancellation reported success")
	}
	if pct, _ := p.display(); pct != 99 || p.done != 8 || p.failed != 3 || p.skipped != 5 {
		t.Fatalf("cancelled plan appeared successful: %+v, %d%%", p, pct)
	}
}

func TestNetworkProbeRejectsErrorPagesAndClosesBody(t *testing.T) {
	for _, contentType := range []string{"text/html; charset=UTF-8", "application/xhtml+xml", "application/json"} {
		body := &networkProbeBody{}
		c := &http.Client{Transport: workshopTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{contentType}}, Body: body}, nil
		})}
		if err := probeDownload(context.Background(), c, "https://cdn.steamusercontent.com/test"); err == nil || !body.closed || body.reads != 0 {
			t.Fatalf("error page accepted/body leaked: %s %+v", contentType, body)
		}
	}
}

func TestNetworkProbeCancellationWhileReadingBody(t *testing.T) {
	headersFlushed, requestEnded := make(chan struct{}), make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(headersFlushed)
		<-r.Context().Done()
		close(requestEnded)
	}))
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- probeDownload(ctx, s.Client(), s.URL) }()
	select {
	case <-headersFlushed:
	case <-ctx.Done():
		t.Fatal("download response did not send headers")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled response body: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("download probe did not return after cancellation")
	}
	select {
	case <-requestEnded:
	case <-time.After(2 * time.Second):
		t.Fatal("download probe left its request open")
	}
}

func TestWorkflowPrerequisites(t *testing.T) {
	for _, tc := range []struct {
		s     workflowState
		ready bool
	}{
		{workflowState{}, false},
		{workflowState{Network: checkPassed}, false},
		{workflowState{Updates: checkPassed, L4NReady: true}, false},
		{workflowState{Updates: checkRunning, L4NReady: true, DXVKReady: true}, false},
		{workflowState{Updates: checkPassed, L4NReady: true, DXVKReady: true}, true},
		// A platform failure must not discard verified base resources.
		{workflowState{Updates: checkFailed, L4NReady: true, DXVKReady: true}, true},
	} {
		if tc.s.canDeployBase() != tc.ready {
			t.Fatalf("wrong gate: %+v", tc)
		}
	}
}
