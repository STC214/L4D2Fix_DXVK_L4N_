//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	idCheckUpdates = 1010 + iota
	idDeployPlatform
	idCleanPlatform
	idHelp
)
const usageGuideURL = "https://github.com/STC214/L4D2Fix_DXVK_L4N_/blob/HEAD/docs/%E4%BD%BF%E7%94%A8%E6%95%99%E7%A8%8B.md"

var btnCheckUpdates, btnDeployPlatform, btnCleanPlatform, btnHelp, comboPlatform, platformStatusCtl uintptr
var installedPlatformCtl uintptr
var platformReadyMu sync.Mutex
var platformReady = map[string]workshopResource{}
var platformChoices []string

func createPlatformControls(hwnd uintptr) {
	groupBox(hwnd, "4  Skeeto / EVO · 可选增强", 508, 230, 480, 290)
	platformLabel := label(hwnd, "增强平台（二选一）", 524, 256, 448, 22)
	procSendMessageW.Call(platformLabel, wmSetFont, textFont, 1)
	comboPlatform = create("COMBOBOX", "", wsChild|wsVisible|wsTabStop|wsVScroll|cbsDropList|cbsHasStrings, 524, 280, 448, 180, hwnd, 0)
	platformStatusCtl = label(hwnd, "尚未检查更新", 524, 320, 448, 34)
	btnDeployPlatform = button(hwnd, "部署所选平台", idDeployPlatform, 524, 372, 216, 34)
	btnCleanPlatform = button(hwnd, "清理已部署平台", idCleanPlatform, 756, 372, 216, 34)
	installedPlatformCtl = label(hwnd, "增强平台：正在检测…", 524, 420, 448, 78)
	procSendMessageW.Call(installedPlatformCtl, wmSetFont, textFont, 1)
	for _, h := range []uintptr{btnCheckUpdates, comboPlatform, platformStatusCtl, btnDeployPlatform, btnCleanPlatform, btnHelp} {
		procSendMessageW.Call(h, wmSetFont, textFont, 1)
	}
	refreshPlatformChoices()
}
func refreshPlatformChoices() {
	procSendMessageW.Call(comboPlatform, 0x014B, 0, 0)
	platformChoices = nil
	platformReadyMu.Lock()
	for _, kind := range []string{"evolved", "skeeto"} {
		if r, ok := platformReady[kind]; ok {
			platformChoices = append(platformChoices, kind)
			name := "Skeeto"
			if kind == "evolved" {
				name = "L4D2Evolved"
			}
			text := name + " " + r.Version
			procSendMessageW.Call(comboPlatform, cbAddString, 0, uintptr(unsafe.Pointer(utf16Ptr(text))))
		}
	}
	platformReadyMu.Unlock()
	if len(platformChoices) > 0 {
		procSendMessageW.Call(comboPlatform, cbSetCurSel, 0, 0)
	}
	refreshWorkflowControls()
}
func runCheckUpdates() (result error) {
	changeWorkflow(func(s *workflowState) {
		s.Updates = checkRunning
	})
	defer func() {
		invokeUI(loadLocalResourceChoices)
		changeWorkflow(func(s *workflowState) {
			if result == nil {
				s.Updates = checkPassed
			} else {
				s.Updates = checkFailed
			}
		})
		if result != nil {
			appendLog("[update] 建议检查网络环境，点击 1 检测资源网络，确认连通后再重试 2；已校验成功的资源保留")
		}
	}()
	root, e := packageRoot()
	if e != nil {
		return e
	}
	res := resourceRoot(root)
	steam, github := workshopClient(), dxvkReleaseClient()
	progressCtx := withDownloadProgress(context.Background(), updateDownloadUI)
	l4n := func() error {
		ctx, cancel := context.WithTimeout(progressCtx, 30*time.Minute)
		defer cancel()
		return checkL4NUpdates(ctx, steam, github, workshopAPI, l4nReleaseAPI, res)
	}
	workshop := func() error {
		ctx, cancel := context.WithTimeout(progressCtx, 16*time.Minute)
		defer cancel()
		var skeeto workshopResource
		err := checkWorkshopPlatforms(ctx, steam, workshopAPI, res, workshopPlatforms[1:], func(r workshopResource) {
			if r.Platform == "skeeto" {
				skeeto = r
			}
		})
		if skeeto.Platform != "" {
			if modErr := prepareSkeetoModCache(ctx, steam, workshopAPI, res, skeeto); modErr != nil {
				err = errors.Join(err, fmt.Errorf("Skeeto 工坊 MOD 准备失败: %w", modErr))
			}
		}
		return err
	}
	dxvk := func() error {
		ctx, cancel := context.WithTimeout(progressCtx, 6*time.Minute)
		defer cancel()
		_, err := checkDXVKUpdate(ctx, github, dxvkReleaseAPI, res)
		return err
	}
	return checkUpdateSources(updateSource{"L4N", l4n}, updateSource{"Skeeto / EVO", workshop}, updateSource{"DXVK", dxvk})
}

func runDownloadDXVKHistory() error {
	root, err := packageRoot()
	if err != nil {
		return err
	}
	defer invokeUI(loadDxvkOptionsIntoCombo)
	ctx, cancel := context.WithTimeout(withDownloadProgress(context.Background(), updateDownloadUI), 30*time.Minute)
	defer cancel()
	var history []catalogResource
	for _, r := range embeddedResourceCatalog.History {
		if r.Kind == "dxvk" {
			history = append(history, r)
		}
	}
	return downloadEmbeddedHistory(ctx, dxvkReleaseClient(), resourceRoot(root), history)
}
func runDeployPlatform() error {
	// Controls are frozen by guarded while the worker reads the selection.
	idx, _, _ := procSendMessageW.Call(comboPlatform, cbGetCurSel, 0, 0)
	i := int(int32(idx))
	if i < 0 || i >= len(platformChoices) {
		return fmt.Errorf("请先准备完整本地平台资源，再选择平台")
	}
	kind := platformChoices[i]
	platformReadyMu.Lock()
	r, ok := platformReady[kind]
	platformReadyMu.Unlock()
	if !ok {
		return fmt.Errorf("所选平台的本地资源未就绪")
	}
	root, e := packageRoot()
	if e != nil {
		return e
	}
	gameExe, e := resolveGameExe(root)
	if e != nil {
		return e
	}
	if e := checkGameStoppedFor("部署平台"); e != nil {
		return e
	}
	// Pin to the exact content verified in this check, even if another process
	// updates the on-disk index before deployment.
	selected, p, e := selectDeployablePlatformResource(resourceRoot(root), kind, "")
	if e != nil {
		return e
	}
	_ = p
	if selected.Detail.Content != r.Detail.Content || selected.SHA256 != r.SHA256 {
		return fmt.Errorf("资源记录已变化，请重新检查更新")
	}
	return withPlatformSubscriptions(kind, func() error {
		return deployPlatform(root, resourceRoot(root), filepath.Dir(gameExe), kind, "")
	}, func() { updateSkeetoSubscriptions(root, filepath.Dir(gameExe), true) })
}
func runCleanPlatform() error {
	root, e := packageRoot()
	if e != nil {
		return e
	}
	if e := checkCleanupGameStopped(); e != nil {
		return e
	}
	// Use the recorded game, not a newly auto-detected installation.
	data, e := readPlatformManifest(root)
	if e != nil {
		if os.IsNotExist(e) {
			return runManualCleanupUI(root, "platform")
		}
		return e
	}
	return withPlatformSubscriptions(data.Platform, func() error {
		return restorePlatform(root, data.GameRoot, true)
	}, func() { updateSkeetoSubscriptions(root, data.GameRoot, false) })
}
func openUsageGuide() {
	shell := syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")
	r, _, _ := shell.Call(hWnd, uintptr(unsafe.Pointer(utf16Ptr("open"))), uintptr(unsafe.Pointer(utf16Ptr(usageGuideURL))), 0, 0, swShow)
	if r <= 32 {
		appendLog("[help] 请打开 " + usageGuideURL)
	}
}
