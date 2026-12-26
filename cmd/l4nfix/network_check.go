//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Use the updater's HTTP clients and freshly resolved resource URLs, not ICMP
// or an unrelated homepage. No resource/index/Steam account state is changed.
func probeDownload(ctx context.Context, c *http.Client, raw string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Range", "bytes=0-0")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("User-Agent", "L4NFix-Portable-Updater")
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载链路 HTTP %d", resp.StatusCode)
	}
	contentType := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	if contentType == "text/html" || contentType == "application/xhtml+xml" || contentType == "application/json" {
		return fmt.Errorf("下载链路返回了网页或错误信息（%s），不是资源响应", contentType)
	}
	// Servers may ignore Range. Read at most one byte and close rather than
	// buffering the full archive or leaving its body open.
	var b [1]byte
	if _, err := io.ReadFull(resp.Body, b[:]); err != nil {
		return fmt.Errorf("下载响应为空或中断: %w", err)
	}
	return nil
}

type networkCheckResult struct {
	name    string
	err     error
	elapsed time.Duration
	skipped bool
}

type networkCheckProgress struct {
	done, total, failed, skipped int
}

func (p *networkCheckProgress) add(r networkCheckResult) {
	p.done++
	if r.skipped {
		p.skipped++
	} else if r.err != nil {
		p.failed++
	}
}

func (p networkCheckProgress) display() (int, string) {
	// guarded reserves 100% for a successful operation.
	pct := min(99, p.done*100/p.total)
	return pct, fmt.Sprintf("网络检测 %d/%d · 失败 %d · 跳过 %d", p.done, p.total, p.failed, p.skipped)
}

func (p networkCheckProgress) finalStatus(err error) string {
	if p.done == 0 {
		return "" // The task never ran (for example, the portable directory was locked).
	}
	if err == nil {
		return fmt.Sprintf("网络检测通过 %d/%d", p.done, p.total)
	}
	return fmt.Sprintf("网络检测未通过 %d/%d · 失败 %d · 跳过 %d", p.done, p.total, p.failed, p.skipped)
}

func networkWorkshopPlatforms() []workshopPlatform {
	platforms := append([]workshopPlatform(nil), workshopPlatforms...)
	return append(platforms, workshopPlatform{"preset", "Skeeto 素材 MOD", skeetoModIDs[0]})
}

func networkCheckTotal() int {
	// Steam API, each Steam CDN, GitHub API, DXVK CDN, and L4N backup.
	return len(networkWorkshopPlatforms()) + 4
}

func updateNetworkCheckUI(p networkCheckProgress) {
	pct, caption := p.display()
	setProgress(pct)
	setStatus(caption)
}

func checkAllResourceNetwork(ctx context.Context, steam, github *http.Client, report func(networkCheckResult)) error {
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	emit := func(r networkCheckResult) {
		mu.Lock()
		defer mu.Unlock()
		if r.err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.name, r.err))
		}
		if report != nil {
			report(r)
		}
	}
	result := func(name string, started time.Time, err error) {
		emit(networkCheckResult{name: name, err: err, elapsed: time.Since(started)})
	}
	wg.Add(3)
	go func() {
		defer wg.Done()
		started := time.Now()
		platforms := networkWorkshopPlatforms()
		details, err := fetchWorkshopDetailsFor(ctx, steam, workshopAPI, platforms)
		result("Steam 工坊接口", started, err)
		if err != nil {
			for _, p := range platforms {
				emit(networkCheckResult{name: p.Name + " 下载链路", skipped: true})
			}
			return
		}
		byID := make(map[string][]workshopDetail)
		for _, d := range details {
			byID[d.ID] = append(byID[d.ID], d)
		}
		// Probe all current platform files plus the extra Skeeto preset. A CDN
		// failure must not be presented as a successful network check.
		var downloads sync.WaitGroup
		for _, p := range platforms {
			p := p
			downloads.Add(1)
			go func() {
				defer downloads.Done()
				started := time.Now()
				var err error
				switch rows := byID[p.ID]; len(rows) {
				case 0:
					err = fmt.Errorf("Steam 创意工坊接口缺少物品 %s 的元数据", p.ID)
				case 1:
					err = validateWorkshopDetail(p, rows[0])
					if err == nil {
						err = probeDownload(ctx, steam, rows[0].URL)
					}
				default:
					err = fmt.Errorf("Steam 创意工坊接口返回了重复的物品 %s 元数据", p.ID)
				}
				result(p.Name+" 下载链路", started, err)
			}()
		}
		downloads.Wait()
	}()
	go func() {
		defer wg.Done()
		started := time.Now()
		r, err := fetchDXVKRelease(ctx, github, dxvkReleaseAPI)
		result("GitHub 发布接口", started, err)
		if err != nil {
			emit(networkCheckResult{name: "DXVK 下载链路", skipped: true})
			return
		}
		started = time.Now()
		a, err := selectDXVKAsset(r)
		if err == nil {
			err = probeDownload(ctx, github, a.URL)
		}
		result("DXVK 下载链路", started, err)
	}()
	// Start the independent L4N backup probe before other sources can consume
	// the shared deadline, and serialize its report with theirs.
	go func() {
		defer wg.Done()
		started := time.Now()
		err := checkL4NBackupNetwork(ctx, github, l4nReleaseAPI)
		result("L4N 备份仓库/下载链路", started, err)
	}()
	wg.Wait()
	return errors.Join(errs...)
}

func guardedNetworkCheck() {
	progress := networkCheckProgress{total: networkCheckTotal()}
	guardedWithStatus("检测资源网络", func() error { return runCheckNetwork(&progress) }, func(err error) string {
		return progress.finalStatus(err)
	})
}

func runCheckNetwork(progress *networkCheckProgress) error {
	changeWorkflow(func(s *workflowState) { s.Network = checkRunning })
	updateNetworkCheckUI(*progress)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	steam, github := workshopClient(), dxvkReleaseClient()
	steam.Timeout, github.Timeout = 12*time.Second, 12*time.Second
	err := checkAllResourceNetwork(ctx, steam, github, func(r networkCheckResult) {
		progress.add(r)
		updateNetworkCheckUI(*progress)
		switch {
		case r.skipped:
			appendLog("[network] 跳过 · " + r.name + " · 依赖接口检测失败")
		case r.err != nil:
			appendLog(fmt.Sprintf("[network] 失败 · %s · %d ms · %v", r.name, r.elapsed.Milliseconds(), r.err))
		default:
			appendLog(fmt.Sprintf("[network] 通过 · %s · %d ms", r.name, r.elapsed.Milliseconds()))
		}
	})
	changeWorkflow(func(s *workflowState) {
		if err == nil {
			s.Network = checkPassed
		} else {
			s.Network = checkFailed
		}
	})
	if err != nil {
		return fmt.Errorf("资源网络检测未通过；不建议进行 2 检测更新。请调整网络环境后重测（HTTP 状态/资源异常也会列为失败）: %w", err)
	}
	appendLog("[network] 所有资源接口与下载链路通过；仅抽样连通性，不保证完整下载速度或后续稳定性")
	return nil
}
