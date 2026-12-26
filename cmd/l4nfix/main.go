//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"l4nfix/internal/pathguard"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	appTitle                     = "L4N"
	defaultLaunchOptions         = "-heapsize 2097152 -processheap -high -novid -nojoy -steam -lv -vulkan"
	resourceDirName              = "resources"
	genericPatchDirName          = "L4N_dxvk2.7.1"
	dxvkVersionsDirName          = "dxvk"
	l4nVersionsDirName           = "l4n"
	modBackupDirName             = "addons_backup"
	displaySettingsBackupDirName = "display_settings_backup"
	videoSettingsRelativePath    = "left4dead2/cfg/video.txt"
	configRelativePath           = "left4dead2/neko/config.vdf"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	comctl32 = syscall.NewLazyDLL("comctl32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")
	dwmapi   = syscall.NewLazyDLL("dwmapi.dll")

	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procLoadCursorW      = user32.NewProc("LoadCursorW")
	procLoadIconW        = user32.NewProc("LoadIconW")
	procLoadImageW       = user32.NewProc("LoadImageW")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	procPostMessageW     = user32.NewProc("PostMessageW")
	procRegisterClassExW = user32.NewProc("RegisterClassExW")
	procSendMessageW     = user32.NewProc("SendMessageW")
	procSetWindowTextW   = user32.NewProc("SetWindowTextW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procUpdateWindow     = user32.NewProc("UpdateWindow")
	procShowWindow       = user32.NewProc("ShowWindow")
	procEnableWindow     = user32.NewProc("EnableWindow")
	procGetDlgCtrlID     = user32.NewProc("GetDlgCtrlID")

	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	procGetStockObject   = gdi32.NewProc("GetStockObject")
	procCreateSolidBrush = gdi32.NewProc("CreateSolidBrush")
	procCreateFontW      = gdi32.NewProc("CreateFontW")
	procDeleteObject     = gdi32.NewProc("DeleteObject")
	procSelectObject     = gdi32.NewProc("SelectObject")
	procSetBkMode        = gdi32.NewProc("SetBkMode")
	procSetTextColor     = gdi32.NewProc("SetTextColor")

	procInitCommonControls   = comctl32.NewProc("InitCommonControls")
	procInitCommonControlsEx = comctl32.NewProc("InitCommonControlsEx")
	procDrawTextW            = user32.NewProc("DrawTextW")
	procFillRect             = user32.NewProc("FillRect")

	procRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
	procRegCloseKey      = advapi32.NewProc("RegCloseKey")

	procDwmSetWindowAttribute = dwmapi.NewProc("DwmSetWindowAttribute")

	hInstance           uintptr
	hWnd                uintptr
	btnRun              uintptr
	comboDxvk           uintptr
	comboL4n            uintptr
	btnBackupMod        uintptr
	btnRestoreMod       uintptr
	btnClean            uintptr
	btnClose            uintptr
	progress            uintptr
	statusCtl           uintptr
	installedVersionCtl uintptr
	btnRefreshVersion   uintptr
	logCtl              uintptr
	blackBr             uintptr
	textFont            uintptr
	titleFont           uintptr
	buttonFont          uintptr
	guideFont           uintptr
	busyMu              sync.Mutex
	busy                bool
	progressMu          sync.Mutex
	lastProgress        int
	uiMu                sync.Mutex
	uiNext              uintptr
	uiWork              = map[uintptr]func(){}
	dxvkOptions         []dxvkOption
	l4nOptions          []dxvkOption
)

const (
	cwUseDefault = uintptr(0x80000000)
	swShow       = 5

	wmCreate         = 0x0001
	wmDestroy        = 0x0002
	wmDrawItem       = 0x002B
	wmCommand        = 0x0111
	wmCtlColorEdit   = 0x0133
	wmCtlColorStatic = 0x0138
	wmSetFont        = 0x0030
	wmAppInvoke      = 0x8001
	wmSetIcon        = 0x0080

	bnClicked = 0

	wsOverlapped  = 0x00000000
	wsCaption     = 0x00C00000
	wsSysMenu     = 0x00080000
	wsMinimizeBox = 0x00020000
	wsVisible     = 0x10000000
	wsChild       = 0x40000000
	wsTabStop     = 0x00010000
	wsBorder      = 0x00800000
	bsOwnerDraw   = 0x0000000B
	bsGroupBox    = 0x00000007
	cbsDropList   = 0x0003
	cbsHasStrings = 0x0200
	esMultiline   = 0x0004
	esAutovScroll = 0x0040
	esReadOnly    = 0x0800
	wsVScroll     = 0x00200000

	cbs = wsCaption | wsSysMenu | wsMinimizeBox

	idRun            = 1001
	idClean          = 1002
	idClose          = 1003
	idBackupMod      = 1005
	idRestoreMod     = 1006
	idRefreshVersion = 1007

	cbAddString   = 0x0143
	cbGetCurSel   = 0x0147
	cbSetCurSel   = 0x014E
	pbmSetRange32 = 0x0400 + 6
	pbmSetPos     = 0x0400 + 2
	emSetSel      = 0x00B1
	emReplaceSel  = 0x00C2

	colorBlack         = 0x0f0f0f
	colorWhite         = 0x00ffffff
	colorButton        = 0x24201c
	colorButtonPressed = 0x3b332c
	colorAccent        = 0x00d38a1f

	defaultGuiFont   = 17
	transparent      = 1
	imageIcon        = 1
	iconSmall        = 0
	iconBig          = 1
	lrDefaultColor   = 0
	iccProgressClass = 0x00000020

	dtCenter     = 0x00000001
	dtVCenter    = 0x00000004
	dtSingleLine = 0x00000020

	odsSelected = 0x0001

	dwmwaUseImmersiveDarkMode       = 20
	dwmwaUseImmersiveDarkModeBefore = 19

	hkeyCurrentUser  = 0x80000001
	hkeyLocalMachine = 0x80000002
	keyRead          = 0x20019
)

type wchar uint16

type point struct {
	x, y int32
}

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type wndClassEx struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type initCommonControlsEx struct {
	dwSize uint32
	dwICC  uint32
}

type rect struct {
	left, top, right, bottom int32
}

type drawItemStruct struct {
	ctrlType   uint32
	ctrlID     uint32
	itemID     uint32
	itemAction uint32
	itemState  uint32
	hwndItem   uintptr
	hdc        uintptr
	rcItem     rect
	itemData   uintptr
}

type manifest struct {
	Platform          string           `json:"platform,omitempty"`
	PlatformVersion   string           `json:"platformVersion,omitempty"`
	CreatedAt         string           `json:"createdAt"`
	GameRoot          string           `json:"gameRoot"`
	Files             []fileEntry      `json:"files"`
	SteamConfigs      []steamEntry     `json:"steamConfigs"`
	LaunchOptions     string           `json:"launchOptions"`
	LaunchInstruction *launchSelection `json:"launchInstruction,omitempty"`
	PackageSources    []packageSource  `json:"packageSources,omitempty"`
}

type fileEntry struct {
	Target       string `json:"target"`
	Source       string `json:"source,omitempty"`
	SourceSHA256 string `json:"sourceSHA256,omitempty"`
	BackupSHA256 string `json:"backupSHA256,omitempty"`
	Rel          string `json:"relative"`
	Existed      bool   `json:"existed"`
	Backup       string `json:"backup,omitempty"`
	Mode         uint32 `json:"mode,omitempty"`
	ModTime      string `json:"modTime,omitempty"`
}

type steamEntry struct {
	Target         string  `json:"target"`
	Existed        bool    `json:"existed"`
	Backup         string  `json:"backup"`
	BackupSHA256   string  `json:"backupSHA256,omitempty"`
	AppliedOptions *string `json:"appliedOptions,omitempty"`
}

type dxvkOption struct {
	Name string
	Dir  string
}

type patchFile struct {
	Src string
	Rel string
}

func main() {
	runtime.LockOSThread()
	hInstance, _, _ = procGetModuleHandleW.Call(0)
	procInitCommonControls.Call()
	icc := initCommonControlsEx{
		dwSize: uint32(unsafe.Sizeof(initCommonControlsEx{})),
		dwICC:  iccProgressClass,
	}
	procInitCommonControlsEx.Call(uintptr(unsafe.Pointer(&icc)))
	blackBr, _, _ = procCreateSolidBrush.Call(colorBlack)
	textFont = createFont(16, 400)
	titleFont = createFont(18, 600)
	buttonFont = createFont(16, 600)
	guideFont = createFont(14, 400)

	className := utf16Ptr("L4NFixWindow")
	iconBigHandle := loadAppIcon(32)
	iconSmallHandle := loadAppIcon(16)
	if iconBigHandle == 0 {
		iconBigHandle, _, _ = procLoadIconW.Call(0, 32512)
	}
	if iconSmallHandle == 0 {
		iconSmallHandle = iconBigHandle
	}
	cursor, _, _ := procLoadCursorW.Call(0, 32512)
	wc := wndClassEx{
		cbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		lpfnWndProc:   syscall.NewCallback(wndProc),
		hInstance:     hInstance,
		hIcon:         iconBigHandle,
		hCursor:       cursor,
		hbrBackground: blackBr,
		lpszClassName: className,
		hIconSm:       iconSmallHandle,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hWnd, _, _ = procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16Ptr(windowTitle()))),
		cbs|wsVisible,
		cwUseDefault, cwUseDefault,
		windowWidth, windowHeight,
		0, 0, hInstance, 0,
	)
	refreshInstalledVersions()
	procSendMessageW.Call(hWnd, wmSetIcon, iconBig, iconBigHandle)
	procSendMessageW.Call(hWnd, wmSetIcon, iconSmall, iconSmallHandle)
	enableDarkTitleBar(hWnd)
	procShowWindow.Call(hWnd, swShow)
	procUpdateWindow.Call(hWnd)

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func enableDarkTitleBar(hwnd uintptr) {
	enabled := int32(1)
	size := unsafe.Sizeof(enabled)
	ret, _, _ := procDwmSetWindowAttribute.Call(
		hwnd,
		dwmwaUseImmersiveDarkMode,
		uintptr(unsafe.Pointer(&enabled)),
		size,
	)
	if ret != 0 {
		procDwmSetWindowAttribute.Call(
			hwnd,
			dwmwaUseImmersiveDarkModeBefore,
			uintptr(unsafe.Pointer(&enabled)),
			size,
		)
	}
}

func wndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case wmCreate:
		createControls(hwnd)
		return 0
	case wmAppInvoke:
		runUIWork(wParam)
		return 0
	case wmCommand:
		id, _, _ := procGetDlgCtrlID.Call(lParam)
		code := uint16(wParam >> 16)
		if code == bnClicked {
			switch id {
			case idCheckNetwork:
				go guardedNetworkCheck()
			case idCheckUpdates:
				go guarded("检查平台更新", runCheckUpdatesWithGuidance)
			case idDownloadDXVKHistory:
				go guarded("补下载 DXVK 历史版本", runDownloadDXVKHistory)
			case idDeployPlatform:
				go guarded("部署平台", runDeployPlatform)
			case idCleanPlatform:
				go guarded("清理平台", runCleanPlatform)
			case idHelp:
				openUsageGuide()
			case idRefreshVersion:
				refreshInstalledVersions()
			case idRun:
				go guarded("一键处理", runInstall)
			case idBackupMod:
				go guarded("备份MOD", runBackupMods)
			case idRestoreMod:
				go guarded("恢复MOD", runRestoreMods)
			case idClean:
				go guarded("一键清理", runRestore)
			case idClose:
				go guarded("切换字体", runToggleFont)
			}
		}
		return 0
	case wmDrawItem:
		drawButton(copyDrawItem(lParam))
		return 1
	case wmCtlColorStatic, wmCtlColorEdit:
		hdc := wParam
		procSetBkMode.Call(hdc, transparent)
		procSetTextColor.Call(hdc, colorWhite)
		id, _, _ := procGetDlgCtrlID.Call(lParam)
		if lParam == logCtl || id == idSectionHeading {
			// An opaque, high-contrast caption masks only the original left
			// border gap. Native themed group-box captions can ignore colors.
			// Read-only EDIT sends WM_CTLCOLORSTATIC too. Its background must
			// also be opaque: prepending/scrolling otherwise leaves old glyphs.
			procSetBkMode.Call(hdc, 2) // OPAQUE
			gdi32.NewProc("SetBkColor").Call(hdc, colorBlack)
		}
		return blackBr
	case wmDestroy:
		for _, font := range []uintptr{textFont, titleFont, buttonFont, guideFont} {
			if font != 0 {
				procDeleteObject.Call(font)
			}
		}
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

func createControls(hwnd uintptr) {
	title := label(hwnd, "L4N + DXVK · 平台部署工具", 20, 16, 580, 26)
	procSendMessageW.Call(title, wmSetFont, titleFont, 1)
	desc := label(hwnd, "本地资源可直接部署 · 1 / 2 联网操作可选 → 3 基础部署 → 4 可选增强；清理独立", 20, 50, 968, 22)
	procSendMessageW.Call(desc, wmSetFont, textFont, 1)
	btnRefreshVersion = button(hwnd, "刷新版本", idRefreshVersion, 686, 14, 120, 32)
	btnHelp = button(hwnd, "使用说明（在线）", idHelp, 818, 14, 170, 32)

	groupBox(hwnd, "1  检测网络 · 与 2 同级", 16, 82, 480, 136)
	label(hwnd, "检测 Steam / GitHub 接口及实际资源下载链路。", 32, 110, 448, 32)
	btnCheckNetwork = button(hwnd, "检测资源网络", idCheckNetwork, 32, 158, 170, 36)
	networkStatusCtl = label(hwnd, "", 216, 156, 264, 48)
	groupBox(hwnd, "2  检测更新 · 可直接开始", 508, 82, 480, 136)
	updateStatusCtl = label(hwnd, "", 524, 110, 448, 32)
	btnCheckUpdates = button(hwnd, "检查最新版并下载", idCheckUpdates, 524, 158, 186, 36)
	btnDownloadDXVKHistory = button(hwnd, "补下载 DXVK 历史版本", idDownloadDXVKHistory, 726, 158, 246, 36)

	groupBox(hwnd, "3  L4N + DXVK · 基础部署", 16, 230, 480, 290)
	label(hwnd, "DXVK 版本", 32, 256, 216, 20)
	label(hwnd, "L4N 版本", 264, 256, 216, 20)
	comboDxvk = create("COMBOBOX", "", wsChild|wsVisible|wsTabStop|wsVScroll|cbsDropList|cbsHasStrings, 32, 280, 216, 200, hwnd, 0)
	comboL4n = create("COMBOBOX", "", wsChild|wsVisible|wsTabStop|wsVScroll|cbsDropList|cbsHasStrings, 264, 280, 216, 200, hwnd, 0)
	btnRun = button(hwnd, "一键处理", idRun, 32, 322, 216, 36)
	btnClean = button(hwnd, "一键清理", idClean, 264, 322, 216, 36)
	btnBackupMod = button(hwnd, "备份MOD", idBackupMod, 32, 372, 116, 34)
	btnRestoreMod = button(hwnd, "恢复MOD", idRestoreMod, 160, 372, 116, 34)
	btnClose = button(hwnd, "系统字体/游戏默认", idClose, 288, 372, 192, 34)
	installedVersionCtl = label(hwnd, "当前游戏：正在检测版本…", 32, 420, 448, 46)
	label(hwnd, "本地版本可离线部署；已有基础可直接用于 4。", 32, 474, 448, 24)
	createPlatformControls(hwnd)

	groupBox(hwnd, "5  日志 · 最新消息置顶", 16, 532, 972, 170)
	progress = create("msctls_progress32", "", wsChild|wsVisible, 32, 558, 500, 16, hwnd, 0)
	procSendMessageW.Call(progress, pbmSetRange32, 0, 100)
	procSendMessageW.Call(progress, pbmSetPos, 0, 0)
	statusCtl = label(hwnd, "就绪 · 本地资源可离线部署", 548, 554, 424, 24)
	logCtl = create("EDIT", "", wsChild|wsVisible|wsBorder|esMultiline|esAutovScroll|esReadOnly|wsVScroll, 32, 588, 940, 98, hwnd, 0)
	// Enough for recent UI messages; chronological session logs remain on disk.
	procSendMessageW.Call(logCtl, 0x00C5, 1<<20, 0) // EM_SETLIMITTEXT
	refreshWorkflowControls()

	loadLocalResourceChoices()
	appendLog("[prepare] ready; resources directory: " + resourceDirName)
	appendLog("[prepare] select L4N directory or archive from resources")
	appendLog("[prepare] DXVK versions directory: " + dxvkVersionsDirName)
}

func label(hwnd uintptr, text string, x, y, w, h int32) uintptr {
	child := create("STATIC", text, wsChild|wsVisible, x, y, w, h, hwnd, 0)
	procSendMessageW.Call(child, wmSetFont, textFont, 1)
	return child
}

func button(hwnd uintptr, text string, id uintptr, x, y, w, h int32) uintptr {
	return create("BUTTON", text, wsChild|wsVisible|wsTabStop|bsOwnerDraw, x, y, w, h, hwnd, id)
}

const idSectionHeading = 1020

func groupBox(hwnd uintptr, text string, x, y, w, h int32) uintptr {
	// Keep the frame and the caption independent: the gap stays at the
	// original left inset instead of moving to the center of the whole frame.
	child := create("BUTTON", "", wsChild|wsVisible|bsGroupBox, x, y, w, h, hwnd, 0)
	procSendMessageW.Call(child, wmSetFont, titleFont, 1)
	dc, _, _ := user32.NewProc("GetDC").Call(hwnd)
	oldFont, _, _ := procSelectObject.Call(dc, titleFont)
	measured := rect{}
	procDrawTextW.Call(dc, uintptr(unsafe.Pointer(utf16Ptr(text))), ^uintptr(0), uintptr(unsafe.Pointer(&measured)), 0x0400|dtSingleLine)
	procSelectObject.Call(dc, oldFont)
	user32.NewProc("ReleaseDC").Call(hwnd, dc)
	captionWidth := measured.right - measured.left + 12
	if captionWidth > w-20 {
		captionWidth = w - 20
	}
	// SS_CENTER | SS_CENTERIMAGE: center within this small left-hand gap,
	// horizontally and vertically, not within the entire section border.
	heading := create("STATIC", text, wsChild|wsVisible|0x0001|0x0200, x+10, y, captionWidth, 24, hwnd, idSectionHeading)
	procSendMessageW.Call(heading, wmSetFont, titleFont, 1)
	return child
}

func create(class, text string, style uintptr, x, y, w, h int32, parent, id uintptr) uintptr {
	child, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(utf16Ptr(class))),
		uintptr(unsafe.Pointer(utf16Ptr(text))),
		style,
		uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		parent, id, hInstance, 0,
	)
	procSendMessageW.Call(child, wmSetFont, textFont, 1)
	return child
}

func loadAppIcon(size int32) uintptr {
	for id := uint16(1); id <= 32; id++ {
		icon, _, _ := procLoadImageW.Call(
			hInstance,
			uintptr(id),
			imageIcon,
			uintptr(size),
			uintptr(size),
			lrDefaultColor,
		)
		if icon != 0 {
			return icon
		}
	}
	return 0
}

func createFont(height int32, weight int32) uintptr {
	font, _, _ := procCreateFontW.Call(
		uintptr(^uint32(uint32(height-1))),
		0, 0, 0,
		uintptr(weight),
		0, 0, 0,
		1,
		0, 0, 5, 0,
		uintptr(unsafe.Pointer(utf16Ptr("Segoe UI"))),
	)
	if font == 0 {
		font, _, _ = procGetStockObject.Call(defaultGuiFont)
	}
	return font
}

func drawButton(dis *drawItemStruct) {
	if dis == nil {
		return
	}
	bg := uintptr(colorButton)
	if dis.itemState&odsSelected != 0 {
		bg = colorButtonPressed
	}
	brush, _, _ := procCreateSolidBrush.Call(bg)
	procFillRect.Call(dis.hdc, uintptr(unsafe.Pointer(&dis.rcItem)), brush)
	procDeleteObject.Call(brush)

	accentColor := uintptr(colorAccent)
	textColor := uintptr(colorWhite)
	if dis.itemState&0x0004 != 0 { // ODS_DISABLED
		accentColor, textColor = 0x505050, 0x909090
	}
	accentBrush, _, _ := procCreateSolidBrush.Call(accentColor)
	accent := dis.rcItem
	accent.bottom = accent.top + 3
	procFillRect.Call(dis.hdc, uintptr(unsafe.Pointer(&accent)), accentBrush)
	procDeleteObject.Call(accentBrush)

	oldFont, _, _ := procSelectObject.Call(dis.hdc, buttonFont)
	procSetBkMode.Call(dis.hdc, transparent)
	procSetTextColor.Call(dis.hdc, textColor)
	text := buttonText(dis.ctrlID)
	rc := dis.rcItem
	rc.top += 3
	procDrawTextW.Call(dis.hdc, uintptr(unsafe.Pointer(utf16Ptr(text))), ^uintptr(0), uintptr(unsafe.Pointer(&rc)), dtCenter|dtVCenter|dtSingleLine)
	if oldFont != 0 {
		procSelectObject.Call(dis.hdc, oldFont)
	}
}

func buttonText(id uint32) string {
	switch id {
	case idCheckNetwork:
		return "检测资源网络"
	case idCheckUpdates:
		return "检查最新版并下载"
	case idDownloadDXVKHistory:
		return "补下载 DXVK 历史版本"
	case idDeployPlatform:
		return "部署所选平台"
	case idCleanPlatform:
		return "清理已部署平台"
	case idHelp:
		return "使用说明（在线）"
	case idRefreshVersion:
		return "刷新版本"
	case idRun:
		return "一键处理"
	case idBackupMod:
		return "备份MOD"
	case idRestoreMod:
		return "恢复MOD"
	case idClean:
		return "一键清理"
	case idClose:
		return "系统字体/游戏默认"
	default:
		return ""
	}
}

func loadDxvkOptionsIntoCombo() {
	root, err := packageRoot()
	if err != nil {
		appendLog("[prepare] " + err.Error())
		return
	}
	resRoot := resourceRoot(root)
	procSendMessageW.Call(comboDxvk, 0x014B, 0, 0) // CB_RESETCONTENT
	dxvkOptions = discoverDxvkOptions(root, resRoot)
	changeWorkflow(func(s *workflowState) { s.DXVKReady = len(dxvkOptions) > 0 })
	if len(dxvkOptions) == 0 {
		appendLog("[prepare] no DXVK versions found under " + dxvkVersionsDirName)
		return
	}
	for _, opt := range dxvkOptions {
		procSendMessageW.Call(comboDxvk, cbAddString, 0, uintptr(unsafe.Pointer(utf16Ptr(opt.Name))))
	}
	procSendMessageW.Call(comboDxvk, cbSetCurSel, 0, 0)
	appendLog(fmt.Sprintf("[prepare] loaded %d DXVK versions", len(dxvkOptions)))
}

func selectedDxvkOption() (dxvkOption, error) {
	if len(dxvkOptions) == 0 {
		return dxvkOption{}, errors.New("未找到可用 DXVK 版本")
	}
	ret, _, _ := procSendMessageW.Call(comboDxvk, cbGetCurSel, 0, 0)
	idx := int(ret)
	if idx < 0 || idx >= len(dxvkOptions) {
		return dxvkOption{}, errors.New("请选择 DXVK 版本")
	}
	return dxvkOptions[idx], nil
}

func invokeUI(fn func()) {
	if fn == nil {
		return
	}
	if hWnd == 0 {
		fn()
		return
	}
	uiMu.Lock()
	uiNext++
	id := uiNext
	uiWork[id] = fn
	uiMu.Unlock()
	ok, _, _ := procPostMessageW.Call(hWnd, wmAppInvoke, id, 0)
	if ok == 0 {
		uiMu.Lock()
		delete(uiWork, id)
		uiMu.Unlock()
	}
}

func runUIWork(id uintptr) {
	uiMu.Lock()
	fn := uiWork[id]
	delete(uiWork, id)
	uiMu.Unlock()
	if fn != nil {
		fn()
	}
}

func guarded(name string, fn func() error) {
	guardedWithStatus(name, fn, nil)
}

func guardedWithStatus(name string, fn func() error, finalStatus func(error) string) {
	busyMu.Lock()
	if busy {
		busyMu.Unlock()
		return
	}
	busy = true
	versionRefreshID.Add(1)
	progressMu.Lock()
	lastProgress = -1
	progressMu.Unlock()
	busyMu.Unlock()
	setBusy(true)
	setProgress(0)
	setStatus(name + "中...")
	appendLog("")
	appendLog("[start] " + name)
	err := withPortableOperationLock(fn)
	if err != nil {
		appendLog("[error] " + err.Error())
	} else {
		appendLog("[done] " + name + "完成")
	}
	var caption string
	if finalStatus != nil {
		caption = finalStatus(err)
	}
	finishOperationUI(err, caption)
	busyMu.Lock()
	busy = false
	busyMu.Unlock()
	setBusy(false)
	refreshInstalledVersions()
}

func finishOperationUI(err error, caption string) {
	if err == nil {
		setProgress(100)
	}
	if caption == "" {
		if err != nil {
			caption = "失败 - 查看日志"
		} else {
			caption = "完成"
		}
	}
	setStatus(caption)
}

func setBusy(v bool) {
	invokeUI(refreshWorkflowControls)
}

func setStatus(s string) {
	invokeUI(func() {
		procSetWindowTextW.Call(statusCtl, uintptr(unsafe.Pointer(utf16Ptr(s))))
	})
}

func setProgress(v int) {
	if v < 0 {
		v = 0
	} else if v > 100 {
		v = 100
	}
	progressMu.Lock()
	if v == lastProgress {
		progressMu.Unlock()
		return
	}
	lastProgress = v
	progressMu.Unlock()
	invokeUI(func() {
		procSendMessageW.Call(progress, pbmSetPos, uintptr(v), 0)
	})
}

func appendLog(s string) {
	if root, err := packageRoot(); err == nil {
		if err := appendSessionLog(root, s); err != nil {
			s += "\r\n[log] 日志保存失败: " + err.Error()
		}
	}
	invokeUI(func() {
		// Treat prepend + tail trimming + scroll-to-top as one paint update.
		// Repaint the EDIT itself, including background, after restoring draw.
		procSendMessageW.Call(logCtl, 0x000B, 0, 0) // WM_SETREDRAW(FALSE)
		line := s + "\r\n"
		procSendMessageW.Call(logCtl, emSetSel, 0, 0)
		procSendMessageW.Call(logCtl, emReplaceSel, 0, uintptr(unsafe.Pointer(utf16Ptr(line))))
		// Trim the oldest UI tail, not the newest entry. Persistent logs are
		// untouched and remain chronological for troubleshooting.
		n, _, _ := user32.NewProc("GetWindowTextLengthW").Call(logCtl)
		if n > 200000 {
			procSendMessageW.Call(logCtl, emSetSel, 180000, ^uintptr(0))
			procSendMessageW.Call(logCtl, emReplaceSel, 0, uintptr(unsafe.Pointer(utf16Ptr(""))))
		}
		procSendMessageW.Call(logCtl, emSetSel, 0, 0)
		procSendMessageW.Call(logCtl, 0x00B7, 0, 0)                             // EM_SCROLLCARET
		procSendMessageW.Call(logCtl, 0x000B, 1, 0)                             // WM_SETREDRAW(TRUE)
		user32.NewProc("RedrawWindow").Call(logCtl, 0, 0, 0x0001|0x0004|0x0100) // INVALIDATE|ERASE|UPDATENOW
	})
}

func runInstall() error {
	if !workflowSnapshot().canDeployBase() {
		return fmt.Errorf("缺少本地 L4N 或 DXVK 资源；请放入离线资源包，或联网检查更新后补充")
	}
	opt, err := selectedDxvkOption()
	if err != nil {
		return err
	}
	return runInstallWithDxvk(opt)
}

func runBackupMods() error {
	root, err := packageRoot()
	if err != nil {
		return err
	}
	gameExe, err := resolveGameExe(root)
	if err != nil {
		return err
	}
	return backupModsAt(filepath.Dir(gameExe), resourceRoot(root))
}

func runRestoreMods() error {
	root, err := packageRoot()
	if err != nil {
		return err
	}
	gameExe, err := resolveGameExe(root)
	if err != nil {
		return err
	}
	return restoreModsAt(filepath.Dir(gameExe), resourceRoot(root))
}

func runToggleFont() error {
	root, err := packageRoot()
	if err != nil {
		return err
	}
	gameExe, err := resolveGameExe(root)
	if err != nil {
		return err
	}
	gameRoot := filepath.Dir(gameExe)
	configPath := filepath.Join(gameRoot, filepath.FromSlash(configRelativePath))
	if err := pathguard.Within(gameRoot, configPath); err != nil {
		return err
	}
	if !exists(configPath) {
		return errors.New("没有进行一键处理，一键处理后再次点击本按钮")
	}

	systemFont := systemDefaultFont()
	appendLog("[font] config: " + configPath)
	appendLog("[font] system default font: " + systemFont)
	setProgress(10)
	mode, err := toggleConfigFont(configPath, systemFont)
	if err != nil {
		return err
	}
	setProgress(95)
	if mode == "system" {
		appendLog("[font] switched to system font")
	} else {
		appendLog("[font] switched to game default")
	}
	return nil
}

func runInstallWithDxvk(opt dxvkOption) error {
	if e := checkGameStoppedFor("部署 L4N＋DXVK"); e != nil {
		return e
	}
	root, err := packageRoot()
	if err != nil {
		return err
	}
	if platformInstalled(root) {
		return fmt.Errorf("请先清理已部署的平台，再更换 L4N＋DXVK")
	}
	resRoot := resourceRoot(root)
	appendLog("[prepare] exe root: " + root)
	appendLog("[prepare] resource root: " + resRoot)
	appendLog("[prepare] selected DXVK: " + opt.Name)
	runtimeDir := resRoot
	l4nOpt, err := selectedL4nOption()
	if err != nil {
		return err
	}
	baseSource, err := preparePackage(l4nOpt.Dir, resRoot, "l4n")
	if err != nil {
		return fmt.Errorf("L4N 校验失败: %w", err)
	}
	dxvkSource, err := preparePackage(opt.Dir, resRoot, "dxvk")
	if err != nil {
		return fmt.Errorf("DXVK 校验失败: %w", err)
	}
	appendLog("[prepare] normalized L4N: " + baseSource.NormalizedDir)
	appendLog("[prepare] normalized DXVK: " + dxvkSource.NormalizedDir)
	patchFiles, err := buildPatchFileList(baseSource.NormalizedDir, dxvkOption{Name: opt.Name, Dir: dxvkSource.NormalizedDir})
	if err != nil {
		return err
	}
	launchInstruction, err := resolveL4nLaunchOptions(baseSource, resRoot)
	if err != nil {
		return fmt.Errorf("启动指令提取失败: %w", err)
	}
	launchOptions := launchInstruction.Options
	appendLog("[steam] launch instruction source: " + launchInstruction.Scope)
	for _, doc := range launchInstruction.Documents {
		appendLog("[steam] launch instruction TXT: " + doc.Path)
	}
	appendLog("[steam] launch options: " + launchOptions)

	setProgress(25)
	gameExe, err := resolveGameExe(root)
	if err != nil {
		return err
	}
	gameRoot := filepath.Dir(gameExe)
	appendLog("[steam] game: " + gameExe)
	release, err := acquireOperationLock(gameRoot, ".l4n-game-operation.lock")
	if err != nil {
		return err
	}
	defer release()

	backupRoot := filepath.Join(root, ".l4n_auto_backup")
	man, err := checkedInstallManifest(backupRoot, gameRoot)
	if err != nil {
		return err
	}
	return installWithSteamChoice(func(writeLaunchOptions bool) error {
		archivedConfig, err := archiveL4nConfigIfChanged(gameRoot, resRoot, filepath.Join(baseSource.NormalizedDir, filepath.FromSlash(configRelativePath)), man)
		if err != nil {
			return fmt.Errorf("配置留档失败，已停止覆盖: %w", err)
		}
		if archivedConfig != "" {
			appendLog("[config] 已保留现有配置: " + archivedConfig)
		} else {
			appendLog("[config] 配置未变化或尚未安装，无需留档")
		}
		if err := installRuntimes(runtimeDir); err != nil {
			appendLog("[runtime] " + err.Error())
		}
		man.LaunchOptions = launchOptions
		man.LaunchInstruction = &launchInstruction
		man.PackageSources = append(man.PackageSources, baseSource, dxvkSource)
		if err := saveManifest(man, backupRoot); err != nil {
			return err
		}
		appendLog("[backup] manifest: " + filepath.Join(backupRoot, "manifest.json"))

		setProgress(40)
		if err := copyPatchFiles(man, backupRoot, gameRoot, patchFiles); err != nil {
			return err
		}

		setProgress(78)
		if writeLaunchOptions {
			if err := setSteamLaunchOptions(man, backupRoot, launchOptions); err != nil {
				return fmt.Errorf("game files deployed and rollback retained; Steam launch options incomplete: %w", err)
			}
		} else {
			appendLog("[steam] 请手动粘贴到 求生之路2 → 属性 → 启动选项：" + launchOptions)
		}

		setProgress(92)
		if err := saveManifest(man, backupRoot); err != nil {
			return err
		}
		appendLog("[verify] 游戏内可用 mat_info / mem_dump 验证")
		return nil
	})
}

func runRestore() error {
	if err := checkCleanupGameStopped(); err != nil {
		return err
	}
	root, err := packageRoot()
	if err != nil {
		return err
	}
	if platformInstalled(root) {
		return fmt.Errorf("请先清理已部署的平台，再清理 L4N＋DXVK")
	}
	manifestPath := filepath.Join(root, ".l4n_auto_backup", "manifest.json")
	if err := pathguard.Within(root, manifestPath); err != nil {
		return err
	}
	if _, err := os.Lstat(manifestPath); os.IsNotExist(err) {
		return runManualCleanupUI(root, "base")
	} else if err != nil {
		return err
	}
	return restoreFromBackup(filepath.Join(root, ".l4n_auto_backup"))
}

func restoreFromBackup(backupRoot string) error {
	manifestPath := filepath.Join(backupRoot, "manifest.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("未找到备份清单: %s", manifestPath)
	}
	var man manifest
	if err := json.Unmarshal(data, &man); err != nil {
		return err
	}
	if man.Platform == "" && len(man.Files) > 0 {
		release, err := acquireOperationLock(man.GameRoot, ".l4n-game-operation.lock")
		if err != nil {
			return err
		}
		defer release()
	}
	if err := resolveBackupLocations(&man, backupRoot); err != nil {
		return err
	}
	if err := validateManifestBackupPaths(&man, backupRoot); err != nil {
		return err
	}
	if err := validateManifestTargets(&man); err != nil {
		return err
	}
	// Validate every original backup before any restore/removal takes place.
	if err := validateOriginalBackups(&man); err != nil {
		return err
	}
	steamEdits, err := planSteamRestore(&man)
	if err != nil {
		return err
	}
	// Validate all editable navigation blocks before restoring/removing any
	// platform file; malformed user edits must not leave a partial cleanup.
	for _, entry := range man.Files {
		if _, err := restoreModifiedSkeetoAddonList(&man, entry, false); err != nil {
			return err
		}
		if _, err := restoreModifiedPlatformAutoexec(&man, entry, false); err != nil {
			return err
		}
	}
	if archived, err := archiveConfigBeforeRestore(backupRoot, &man); err != nil {
		return fmt.Errorf("清理前配置留档失败，已停止还原: %w", err)
	} else if archived != "" {
		appendLog("[config] 清理前保留现有配置: " + archived)
	}
	var restoreErrs []string
	setProgress(15)
	for i, e := range man.Files {
		if handled, err := restoreModifiedSkeetoAddonList(&man, e, true); handled {
			if err != nil {
				restoreErrs = append(restoreErrs, err.Error())
			}
			continue
		}
		if handled, err := restoreModifiedPlatformAutoexec(&man, e, true); handled {
			if err != nil {
				restoreErrs = append(restoreErrs, err.Error())
			}
			continue
		}
		if e.Existed {
			if e.Backup == "" {
				msg := "missing backup path: " + e.Target
				restoreErrs = append(restoreErrs, msg)
				appendLog("[restore] " + msg)
				continue
			}
			if err := copyFile(e.Backup, e.Target); err != nil {
				restoreErrs = append(restoreErrs, err.Error())
				appendLog("[restore] " + err.Error())
			} else {
				restoreFileMetadata(e)
				appendLog("[restore] " + e.Rel)
			}
		} else if exists(e.Target) {
			if err := os.Remove(e.Target); err != nil {
				restoreErrs = append(restoreErrs, err.Error())
				appendLog("[remove] " + err.Error())
			} else {
				removeEmptyParents(filepath.Dir(e.Target), man.GameRoot)
				appendLog("[remove] " + e.Rel)
			}
		}
		setProgress(15 + i*55/max(1, len(man.Files)))
	}
	for _, edit := range steamEdits {
		if err := edit.apply(); err != nil {
			restoreErrs = append(restoreErrs, err.Error())
			appendLog("[steam] " + err.Error())
		} else {
			appendLog("[steam] restored: " + edit.path)
		}
	}
	setProgress(85)
	if len(restoreErrs) > 0 {
		appendLog("[clean] backup directory kept because restore had errors")
		return fmt.Errorf("restore incomplete; kept backup directory: %s", backupRoot)
	}
	if err := os.RemoveAll(backupRoot); err != nil {
		return err
	}
	appendLog("[clean] removed backup directory")
	return nil
}

func installRuntimes(root string) error {
	appendLog("[runtime] installing VC++ runtimes")
	for _, name := range []string{"VC_redist.x86.exe", "VC_redist.x64.exe"} {
		path := filepath.Join(root, name)
		if !exists(path) {
			appendLog("[runtime] skipped missing: " + name)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		cmd := exec.CommandContext(ctx, path, "/install", "/quiet", "/norestart")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		err := cmd.Run()
		cancel()
		if ctx.Err() == context.DeadlineExceeded {
			appendLog("[runtime] timeout; continuing after: " + name)
			continue
		}
		code := exitCode(err)
		switch {
		case err == nil:
			appendLog("[runtime] ok: " + name)
		case code == 1638 || code == 3010 || code == 5100:
			appendLog(fmt.Sprintf("[runtime] skipped %s, exit code %d", name, code))
		default:
			appendLog(fmt.Sprintf("[runtime] continue after %s, exit code %d", name, code))
		}
	}
	return nil
}

func copyPatchFiles(man *manifest, backupRoot, gameRoot string, files []patchFile) error {
	appendLog("[copy] target game directory: " + gameRoot)
	if err := validateManifestBackupPaths(man, backupRoot); err != nil {
		return err
	}
	for _, f := range files {
		rel, err := packageRelative(f.Rel)
		if err != nil || rel == "" {
			return fmt.Errorf("补丁目标路径无效: %s", f.Rel)
		}
		if err := pathguard.FileTarget(gameRoot, filepath.Join(gameRoot, rel)); err != nil {
			return err
		}
	}
	if err := validateManifestTargets(man); err != nil {
		return err
	}
	if err := validateOriginalBackups(man); err != nil {
		return err
	}
	sort.Slice(files, func(i, j int) bool {
		return strings.ToLower(files[i].Rel) < strings.ToLower(files[j].Rel)
	})
	for i, file := range files {
		dst := filepath.Join(gameRoot, file.Rel)
		if err := copyWithBackup(man, backupRoot, gameRoot, file.Src, dst); err != nil {
			return err
		}
		if i%5 == 0 {
			setProgress(40 + i*35/max(1, len(files)))
		}
	}
	appendLog(fmt.Sprintf("[copy] %d patch files copied over the game files with backup", len(files)))
	return nil
}

func buildPatchFileList(basePatchDir string, opt dxvkOption) ([]patchFile, error) {
	appendLog("[copy] source L4N base directory: " + basePatchDir)
	appendLog("[copy] source DXVK directory: " + opt.Dir)
	files, err := collectBasePatchFiles(basePatchDir)
	if err != nil {
		return nil, err
	}
	dxvkFiles, err := collectDxvkPatchFiles(opt.Dir)
	if err != nil {
		return nil, err
	}
	files = append(files, dxvkFiles...)
	return files, nil
}

func collectBasePatchFiles(basePatchDir string) ([]patchFile, error) {
	var files []patchFile
	err := filepath.WalkDir(basePatchDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(basePatchDir, path)
		if err != nil {
			return err
		}
		if isDxvkTargetRel(rel) {
			return nil
		}
		files = append(files, patchFile{Src: path, Rel: rel})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

func collectDxvkPatchFiles(versionDir string) ([]patchFile, error) {
	x32, err := findDxvkX32Dir(versionDir)
	if err != nil {
		return nil, err
	}
	dxgi := filepath.Join(x32, "dxgi.dll")
	d3d9 := filepath.Join(x32, "dxvk_d3d9.dll")
	if !exists(dxgi) || !exists(d3d9) {
		return nil, fmt.Errorf("DXVK x32 directory is incomplete: %s", x32)
	}
	binD3D9 := filepath.Join(x32, "bin", "dxvk_d3d9.dll")
	if !exists(binD3D9) {
		binD3D9 = d3d9
	}
	return []patchFile{
		{Src: dxgi, Rel: "dxgi.dll"},
		{Src: d3d9, Rel: "dxvk_d3d9.dll"},
		{Src: binD3D9, Rel: filepath.Join("bin", "dxvk_d3d9.dll")},
	}, nil
}

func findDxvkX32Dir(versionDir string) (string, error) {
	var matches []string
	err := filepath.WalkDir(versionDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() || !strings.EqualFold(d.Name(), "x32") {
			return nil
		}
		if exists(filepath.Join(path, "dxgi.dll")) && exists(filepath.Join(path, "dxvk_d3d9.dll")) {
			matches = append(matches, path)
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "", fmt.Errorf("未找到有效 DXVK x32 目录: %s", versionDir)
	}
	sort.Slice(matches, func(i, j int) bool {
		return len(matches[i]) < len(matches[j])
	})
	return matches[0], nil
}

func isDxvkTargetRel(rel string) bool {
	rel = filepath.ToSlash(strings.ToLower(filepath.Clean(rel)))
	switch rel {
	case "dxgi.dll", "dxvk_d3d9.dll", "bin/dxvk_d3d9.dll":
		return true
	default:
		return false
	}
}

func copyWithBackup(man *manifest, backupRoot, gameRoot, src, dst string) error {
	if err := validateManifestBackupPaths(man, backupRoot); err != nil {
		return err
	}
	if err := pathguard.FileTarget(gameRoot, dst); err != nil {
		return err
	}
	if err := validateManifestTargets(man); err != nil {
		return err
	}
	if !strings.EqualFold(clean(man.GameRoot), clean(gameRoot)) {
		return fmt.Errorf("备份清单属于其他游戏目录")
	}
	for _, e := range man.Files {
		if strings.EqualFold(clean(e.Target), clean(dst)) {
			if err := validateOriginalBackups(&manifest{Files: []fileEntry{e}}); err != nil {
				return err
			}
		}
	}
	sourceHash, err := fileHash(src)
	if err != nil {
		return err
	}
	if !manifestHasFile(man, dst) {
		rel, _ := filepath.Rel(gameRoot, dst)
		entry := fileEntry{Target: dst, Rel: rel, Existed: exists(dst), Source: src, SourceSHA256: sourceHash}
		if entry.Existed {
			info, err := os.Stat(dst)
			if err != nil {
				return err
			}
			entry.Mode = uint32(info.Mode().Perm())
			entry.ModTime = info.ModTime().Format(time.RFC3339Nano)
			entry.Backup = filepath.Join(backupRoot, "files", rel)
			if err := copyFile(dst, entry.Backup); err != nil {
				return err
			}
			entry.BackupSHA256, err = fileHash(entry.Backup)
			if err != nil {
				return err
			}
			restoreBackupMetadata(entry)
		}
		man.Files = append(man.Files, entry)
		if err := saveManifest(man, backupRoot); err != nil {
			return err
		}
	}
	for i := range man.Files {
		if strings.EqualFold(clean(man.Files[i].Target), clean(dst)) {
			man.Files[i].Source = src
			man.Files[i].SourceSHA256 = sourceHash
			break
		}
	}
	if err := saveManifest(man, backupRoot); err != nil {
		return err
	}
	if err := copyFile(src, dst); err != nil {
		return err
	}
	installedHash, err := fileHash(dst)
	if err != nil {
		return err
	}
	if installedHash != sourceHash {
		return fmt.Errorf("安装文件校验失败: %s", dst)
	}
	return nil
}

func manifestHasFile(man *manifest, target string) bool {
	target = clean(target)
	for _, e := range man.Files {
		if strings.EqualFold(clean(e.Target), target) {
			return true
		}
	}
	return false
}

func setSteamLaunchOptions(man *manifest, backupRoot, options string) error {
	appendLog("[steam] writing launch options")
	running, err := steamProcessesRunning()
	if err != nil {
		return err
	}
	if running {
		return fmt.Errorf("Steam 已重新运行，停止写启动项；请关闭后重试或手动填写参数")
	}
	return setSteamLaunchOptionsForRoots(man, backupRoot, options, steamRoots(""))
}

func setSteamLaunchOptionsForRoots(man *manifest, backupRoot, options string, roots []string) error {
	updated := 0
	var failures []string
	for _, root := range roots {
		userdata := filepath.Join(root, "userdata")
		if !exists(userdata) {
			continue
		}
		walkErr := filepath.WalkDir(userdata, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				failures = append(failures, path+": "+err.Error())
				return nil
			}
			if d.IsDir() || !strings.EqualFold(d.Name(), "localconfig.vdf") {
				return nil
			}
			textBytes, err := os.ReadFile(path)
			if err != nil {
				failures = append(failures, path+": "+err.Error())
				appendLog("[steam] read failed: " + path)
				return nil
			}
			old := string(textBytes)
			newText, err := setAppLaunchOptionsInText(old, options)
			if err != nil {
				failures = append(failures, path+": "+err.Error())
				appendLog("[steam] " + err.Error())
				return nil
			}
			if newText != old {
				if err := backupSteamConfig(man, backupRoot, path, options); err != nil {
					failures = append(failures, path+": "+err.Error())
					appendLog("[steam] backup failed: " + err.Error())
					return nil
				}
				if err := writeFileAtomic(path, []byte(newText), 0644); err != nil {
					failures = append(failures, path+": "+err.Error())
					appendLog("[steam] write failed: " + err.Error())
					return nil
				}
				appendLog("[steam] updated: " + path)
			} else {
				appendLog("[steam] already up to date: " + path)
			}
			updated++
			return nil
		})
		if walkErr != nil {
			failures = append(failures, walkErr.Error())
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("Steam launch options updated in %d configs; errors: %s", updated, strings.Join(failures, "; "))
	}
	if updated == 0 {
		return fmt.Errorf("没有找到可写入的 Steam 配置；请手动设置启动项: %s", options)
	}
	return nil
}

func backupSteamConfig(man *manifest, backupRoot, path, options string) error {
	for i, e := range man.SteamConfigs {
		if strings.EqualFold(clean(e.Target), clean(path)) {
			man.SteamConfigs[i].AppliedOptions = &options
			return saveManifest(man, backupRoot)
		}
	}
	name := strings.NewReplacer(":", "_", "\\", "_", "/", "_").Replace(clean(path))
	backup := filepath.Join(backupRoot, "steam", name)
	if err := copyFile(path, backup); err != nil {
		return err
	}
	hash, err := fileHash(backup)
	if err != nil {
		return err
	}
	man.SteamConfigs = append(man.SteamConfigs, steamEntry{Target: path, Existed: true, Backup: backup, BackupSHA256: hash, AppliedOptions: &options})
	return saveManifest(man, backupRoot)
}

func matchingBrace(s string, open int) int {
	depth := 0
	inString := false
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if inString && i+1 < len(s) {
				i++
			}
		case '"':
			inString = !inString
		case '{':
			if !inString {
				depth++
			}
		case '}':
			if !inString {
				depth--
				if depth == 0 {
					return i
				}
			}
		}
	}
	return -1
}

func resolveGameExe(packageRoot string) (string, error) {
	for _, root := range steamRoots("") {
		if found := findGameExeFromSteamRoot(root, packageRoot); found != "" {
			return found, nil
		}
	}
	if found := searchEverything(packageRoot); found != "" {
		return found, nil
	}
	if found := searchCommonDirs(packageRoot); found != "" {
		return found, nil
	}
	return "", errors.New("无法自动定位真实 left4dead2.exe")
}

func findGameExeFromSteamRoot(root, packageRoot string) string {
	for _, lib := range steamLibraries(root) {
		manifestPath := filepath.Join(lib, "steamapps", "appmanifest_550.acf")
		installDir := "Left 4 Dead 2"
		if data, err := os.ReadFile(manifestPath); err == nil {
			if m := regexp.MustCompile(`"installdir"\s+"([^"]+)"`).FindStringSubmatch(string(data)); len(m) == 2 {
				installDir = m[1]
			}
			candidate := filepath.Join(lib, "steamapps", "common", installDir, "left4dead2.exe")
			if isRealGameExe(candidate, packageRoot) {
				return candidate
			}
		}
		fallback := filepath.Join(lib, "steamapps", "common", "Left 4 Dead 2", "left4dead2.exe")
		if isRealGameExe(fallback, packageRoot) {
			return fallback
		}
	}
	return ""
}

func steamRoots(extra string) []string {
	var roots []string
	if extra != "" {
		roots = append(roots, extra)
	}
	for _, key := range []struct {
		root uintptr
		path string
	}{
		{hkeyCurrentUser, `Software\Valve\Steam`},
		{hkeyLocalMachine, `SOFTWARE\WOW6432Node\Valve\Steam`},
		{hkeyLocalMachine, `SOFTWARE\Valve\Steam`},
	} {
		for _, name := range []string{"SteamPath", "InstallPath"} {
			if v := regString(key.root, key.path, name); v != "" {
				roots = append(roots, v)
			}
		}
	}
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
		if v := os.Getenv(env); v != "" {
			roots = append(roots, filepath.Join(v, "Steam"))
		}
	}
	return uniqueExistingDirs(roots)
}

func steamLibraries(root string) []string {
	libs := []string{root}
	data, err := os.ReadFile(filepath.Join(root, "steamapps", "libraryfolders.vdf"))
	if err == nil {
		for _, m := range regexp.MustCompile(`"path"\s+"([^"]+)"`).FindAllStringSubmatch(string(data), -1) {
			libs = append(libs, strings.ReplaceAll(m[1], `\\`, `\`))
		}
	}
	return uniqueExistingDirs(libs)
}

func searchEverything(packageRoot string) string {
	resRoot := resourceRoot(packageRoot)
	exe := filepath.Join(resRoot, "tools", "Everything", "everything.exe")
	if exists(exe) {
		cmd := exec.Command(exe, "-startup")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		_ = cmd.Start()
		time.Sleep(2 * time.Second)
	}
	for _, es := range []string{
		filepath.Join(resRoot, "tools", "Everything", "es.exe"),
		filepath.Join(resRoot, "tools", "es.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Everything", "es.exe"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Everything", "es.exe"),
	} {
		if !exists(es) {
			continue
		}
		appendLog("[search] Everything CLI: " + es)
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		cmd := exec.CommandContext(ctx, es, "-n", "50", "left4dead2.exe")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		out, err := cmd.Output()
		cancel()
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(out), "\n") {
			path := strings.TrimSpace(line)
			if isRealGameExe(path, packageRoot) {
				return path
			}
		}
	}
	return ""
}

func searchCommonDirs(packageRoot string) string {
	var roots []string
	for _, steam := range steamRoots("") {
		for _, lib := range steamLibraries(steam) {
			roots = append(roots, filepath.Join(lib, "steamapps", "common"))
		}
	}
	for c := 'A'; c <= 'Z'; c++ {
		drive := fmt.Sprintf("%c:\\", c)
		for _, rel := range []string{`SteamLibrary\steamapps\common`, `Program Files (x86)\Steam\steamapps\common`, `Program Files\Steam\steamapps\common`} {
			roots = append(roots, filepath.Join(drive, rel))
		}
	}
	for _, root := range uniqueExistingDirs(roots) {
		var found string
		filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.EqualFold(d.Name(), "left4dead2.exe") {
				return nil
			}
			if isRealGameExe(path, packageRoot) {
				found = path
				return filepath.SkipAll
			}
			return nil
		})
		if found != "" {
			return found
		}
	}
	return ""
}

func isRealGameExe(path, packageRoot string) bool {
	if path == "" || !exists(path) {
		return false
	}
	full := clean(path)
	pkg := clean(packageRoot)
	if strings.HasPrefix(strings.ToLower(full), strings.ToLower(pkg)) {
		return false
	}
	parent := filepath.Dir(full)
	return exists(filepath.Join(parent, "left4dead2", "pak01_dir.vpk")) ||
		exists(filepath.Join(parent, "left4dead2", "gameinfo.txt")) ||
		strings.Contains(strings.ToLower(full), `\steamapps\common\left 4 dead 2\left4dead2.exe`)
}

func regString(root uintptr, path, name string) string {
	var key uintptr
	r, _, _ := procRegOpenKeyExW.Call(root, uintptr(unsafe.Pointer(utf16Ptr(path))), 0, keyRead, uintptr(unsafe.Pointer(&key)))
	if r != 0 {
		return ""
	}
	defer procRegCloseKey.Call(key)
	var typ uint32
	var size uint32
	r, _, _ = procRegQueryValueExW.Call(key, uintptr(unsafe.Pointer(utf16Ptr(name))), 0, uintptr(unsafe.Pointer(&typ)), 0, uintptr(unsafe.Pointer(&size)))
	if r != 0 || size == 0 {
		return ""
	}
	buf := make([]uint16, size/2+1)
	r, _, _ = procRegQueryValueExW.Call(key, uintptr(unsafe.Pointer(utf16Ptr(name))), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r != 0 {
		return ""
	}
	return strings.TrimRight(syscall.UTF16ToString(buf), "\x00")
}

func processExists(name string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tasklist", "/FI", "IMAGENAME eq "+name)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(string(out)), strings.ToLower(name))
}

func findPackageDir(root string, required []string) (string, error) {
	var dirs []string
	entries, _ := os.ReadDir(root)
	dirs = append(dirs, root)
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, filepath.Join(root, e.Name()))
		}
	}
	for _, dir := range dirs {
		ok := true
		for _, rel := range required {
			if !exists(filepath.Join(dir, rel)) {
				ok = false
				break
			}
		}
		if ok {
			return dir, nil
		}
	}
	return "", errors.New("未找到补丁目录")
}

func findNamedPackageDir(root, name string) (string, error) {
	for _, base := range packageSearchRoots(root) {
		dir := filepath.Join(base, name)
		if isNamedPackageDir(dir) {
			return dir, nil
		}
	}
	return "", fmt.Errorf("未找到完整补丁目录: %s", name)
}

func isNamedPackageDir(dir string) bool {
	required := []string{"readme_l4n.txt", filepath.Join("bin", "left4neko.dll"), "dxgi.dll", "dxvk_d3d9.dll"}
	for _, rel := range required {
		if !exists(filepath.Join(dir, rel)) {
			return false
		}
	}
	return true
}

func discoverDxvkOptions(_ string, resRoot string) []dxvkOption {
	return discoverVersionOptions(resRoot, dxvkVersionsDirName, "dxvk")
}

func packageSearchRoots(root string) []string {
	var roots []string
	add := func(path string) {
		if path != "" && exists(path) {
			roots = append(roots, path)
		}
	}
	add(resourceRoot(root))
	add(root)
	add(filepath.Join(root, "resources"))
	add(filepath.Join(root, "L4N_Go_Win32_Portable", "resources"))
	add(filepath.Join(filepath.Dir(root), "resources"))
	add(filepath.Join(filepath.Dir(root), "L4N_Go_Win32_Portable", "resources"))
	return uniqueExistingDirs(roots)
}

func loadManifest(root, gameRoot string) *manifest {
	path := filepath.Join(root, "manifest.json")
	if data, err := os.ReadFile(path); err == nil {
		var m manifest
		if json.Unmarshal(data, &m) == nil {
			return &m
		}
	}
	return &manifest{CreatedAt: time.Now().Format(time.RFC3339), GameRoot: gameRoot}
}

func checkedInstallManifest(root, gameRoot string) (*manifest, error) {
	data, err := os.ReadFile(filepath.Join(root, "manifest.json"))
	if os.IsNotExist(err) {
		entries, e := os.ReadDir(root)
		if e == nil && len(entries) != 0 {
			return nil, fmt.Errorf("备份目录非空但清单缺失，请先检查原备份")
		}
		if e != nil && !os.IsNotExist(e) {
			return nil, e
		}
		return &manifest{CreatedAt: time.Now().Format(time.RFC3339), GameRoot: gameRoot}, nil
	}
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("备份清单损坏，请先保留并检查原备份: %w", err)
	}
	if !strings.EqualFold(clean(m.GameRoot), clean(gameRoot)) {
		return nil, fmt.Errorf("现有备份属于另一游戏目录，请先还原原目录")
	}
	if err := resolveBackupLocations(&m, root); err != nil {
		return nil, err
	}
	if err := validateManifestBackupPaths(&m, root); err != nil {
		return nil, err
	}
	if err := validateManifestTargets(&m); err != nil {
		return nil, err
	}
	if err := validateOriginalBackups(&m); err != nil {
		return nil, err
	}
	return &m, nil
}

func validateOriginalBackups(m *manifest) error {
	for _, e := range m.Files {
		if !e.Existed {
			continue
		}
		if e.Backup == "" {
			return fmt.Errorf("原文件备份路径缺失: %s", e.Target)
		}
		hash, err := fileHash(e.Backup)
		if err != nil {
			return fmt.Errorf("原文件备份缺失或不可读: %s: %w", e.Backup, err)
		}
		if e.BackupSHA256 != "" && !strings.EqualFold(e.BackupSHA256, hash) {
			return fmt.Errorf("原文件备份校验失败: %s", e.Backup)
		}
	}
	for _, e := range m.SteamConfigs {
		if e.Existed {
			hash, err := fileHash(e.Backup)
			if err != nil {
				return fmt.Errorf("Steam 原配置备份缺失: %w", err)
			}
			if e.BackupSHA256 != "" && !strings.EqualFold(hash, e.BackupSHA256) {
				return fmt.Errorf("Steam 原配置备份校验失败: %s", e.Backup)
			}
		}
	}
	return nil
}

func validateManifestTargets(m *manifest) error {
	if !filepath.IsAbs(m.GameRoot) {
		return fmt.Errorf("备份清单缺少游戏目录")
	}
	seen := map[string]bool{}
	for _, e := range m.Files {
		if err := pathguard.FileTarget(m.GameRoot, e.Target); err != nil {
			return err
		}
		key := strings.ToLower(clean(e.Target))
		if seen[key] {
			return fmt.Errorf("duplicate manifest target: %s", e.Target)
		}
		seen[key] = true
		rel, err := filepath.Rel(clean(m.GameRoot), clean(e.Target))
		if err != nil {
			return err
		}
		normalized, err := packageRelative(rel)
		if err != nil || normalized == "" {
			return fmt.Errorf("备份清单目标超出游戏目录: %s", e.Target)
		}
		declared, err := packageRelative(e.Rel)
		if err != nil || declared == "" || !strings.EqualFold(declared, normalized) {
			return fmt.Errorf("备份清单相对路径与实际目标不符: %s / %s", e.Rel, e.Target)
		}
	}
	return nil
}

func saveManifest(m *manifest, root string) error {
	portable, err := portableManifest(m, root)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(portable, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0755); err != nil {
		return err
	}
	path := filepath.Join(root, "manifest.json")
	return writeFileAtomic(path, data, 0644)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(dst), ".copy-*.tmp")
	if err != nil {
		return err
	}
	tmp := out.Name()
	defer os.Remove(tmp)
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := in.Close(); err != nil {
		return err
	}
	return renameFileRetry(tmp, dst)
}

func copyDirContents(srcRoot, dstRoot string, progressStart, progressSpan int) error {
	return copyDirContentsSkipping(srcRoot, dstRoot, progressStart, progressSpan, nil)
}

func copyDirContentsSkipping(srcRoot, dstRoot string, progressStart, progressSpan int, skip map[string]bool) error {
	srcRoot = clean(srcRoot)
	dstRoot = clean(dstRoot)
	var files []string
	var dirs []string
	if info, err := os.Lstat(dstRoot); err == nil && pathguard.Linked(info) {
		return fmt.Errorf("linked copy destination: %s", dstRoot)
	}
	if err := filepath.WalkDir(srcRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		if pathguard.Linked(info) {
			return fmt.Errorf("linked copy source: %s", path)
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil || rel == "." {
			return err
		}
		if skip[rel] {
			return nil
		}
		dst := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			if err := pathguard.Within(dstRoot, dst); err != nil {
				return err
			}
			info, err := os.Lstat(dst)
			if err == nil && !info.IsDir() {
				return fmt.Errorf("copy target is not a directory: %s", dst)
			}
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			dirs = append(dirs, dst)
			return nil
		}
		if err := pathguard.FileTarget(dstRoot, dst); err != nil {
			return err
		}
		files = append(files, path)
		return nil
	}); err != nil {
		return err
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	sort.Strings(files)
	if len(files) == 0 {
		return os.MkdirAll(dstRoot, 0755)
	}
	for i, src := range files {
		rel, err := filepath.Rel(srcRoot, src)
		if err != nil {
			return err
		}
		dst := filepath.Join(dstRoot, rel)
		if err := copyFile(src, dst); err != nil {
			return err
		}
		if info, err := os.Stat(src); err == nil {
			_ = os.Chmod(dst, info.Mode().Perm())
			_ = os.Chtimes(dst, info.ModTime(), info.ModTime())
		}
		setProgress(progressStart + i*progressSpan/max(1, len(files)))
	}
	appendLog(fmt.Sprintf("[copy] %d files copied", len(files)))
	return nil
}

func replaceDir(src, dst string) error {
	if !filepath.IsAbs(src) || !filepath.IsAbs(dst) || strings.EqualFold(clean(src), clean(dst)) {
		return fmt.Errorf("invalid directory replacement paths")
	}
	parent := filepath.Dir(dst)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	old, err := os.MkdirTemp(parent, ".replace-old-")
	if err != nil {
		return err
	}
	if err := os.Remove(old); err != nil {
		return err
	}
	hadOriginal := false
	if _, err := os.Lstat(dst); err == nil {
		if err := os.Rename(dst, old); err != nil {
			return err
		}
		hadOriginal = true
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		if hadOriginal {
			if restoreErr := os.Rename(old, dst); restoreErr != nil {
				return fmt.Errorf("replace failed: %v; original retained at %s; restore failed: %w", err, old, restoreErr)
			}
		}
		return err
	}
	if hadOriginal {
		return os.RemoveAll(old)
	}
	return nil
}

func videoSettingsPath(gameRoot string) string {
	return filepath.Join(gameRoot, filepath.FromSlash(videoSettingsRelativePath))
}

func displaySettingsBackupPath(resRoot string) string {
	return filepath.Join(resRoot, displaySettingsBackupDirName, "video.txt")
}

func restoreFileMetadata(entry fileEntry) {
	if entry.Mode != 0 {
		_ = os.Chmod(entry.Target, os.FileMode(entry.Mode))
	}
	if entry.ModTime != "" {
		if t, err := time.Parse(time.RFC3339Nano, entry.ModTime); err == nil {
			_ = os.Chtimes(entry.Target, t, t)
		}
	}
}

func restoreBackupMetadata(entry fileEntry) {
	if entry.Backup == "" {
		return
	}
	if entry.Mode != 0 {
		_ = os.Chmod(entry.Backup, os.FileMode(entry.Mode))
	}
	if entry.ModTime != "" {
		if t, err := time.Parse(time.RFC3339Nano, entry.ModTime); err == nil {
			_ = os.Chtimes(entry.Backup, t, t)
		}
	}
}

func removeEmptyParents(dir, stop string) {
	dir = clean(dir)
	stop = clean(stop)
	for dir != "" && !strings.EqualFold(dir, stop) {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) > 0 {
			return
		}
		_ = os.Remove(dir)
		dir = filepath.Dir(dir)
	}
}

func packageRoot() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Dir(exe), nil
}

func resourceRoot(exeRoot string) string {
	res := filepath.Join(exeRoot, resourceDirName)
	if exists(res) {
		return res
	}
	return exeRoot
}

func toggleConfigFont(path, systemFont string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	text := string(data)
	updated, mode, err := toggleFontBlock(text, systemFont)
	if err != nil {
		return "", err
	}
	if err := backupConfigFile(path); err != nil {
		return "", err
	}
	if err := writeFileAtomic(path, []byte(updated), 0644); err != nil {
		return "", err
	}
	return mode, nil
}

func backupConfigFile(path string) error {
	backup := path + ".l4nfontchange.bak"
	if exists(backup) {
		return nil
	}
	if err := copyFile(path, backup); err != nil {
		return err
	}
	if info, err := os.Stat(path); err == nil {
		_ = os.Chmod(backup, info.Mode().Perm())
		_ = os.Chtimes(backup, info.ModTime(), info.ModTime())
	}
	appendLog("[font] backup config: " + backup)
	return nil
}

func toggleFontBlock(text, systemFont string) (string, string, error) {
	lines := strings.SplitAfter(text, "\n")
	start, end, err := findFontBlockLines(lines)
	if err != nil {
		return "", "", err
	}
	if fontBlockUsesSystem(lines[start:end]) {
		for i := start; i < end; i++ {
			lines[i] = commentConfigLine(lines[i])
		}
		return strings.Join(lines, ""), "game", nil
	}
	if fontBlockIsCommented(lines[start:end]) {
		for i := start; i < end; i++ {
			lines[i] = uncommentConfigLine(lines[i])
		}
	}
	if err := activateTahomaFontLine(lines[start:end], systemFont); err != nil {
		return "", "", err
	}
	return strings.Join(lines, ""), "system", nil
}

func findFontBlockLines(lines []string) (int, int, error) {
	start := -1
	for i, line := range lines {
		if regexp.MustCompile(`^\s*(//\s*)?"font"(\s|//|$)`).MatchString(lineWithoutLineBreak(line)) {
			start = i
			break
		}
	}
	if start < 0 {
		return 0, 0, errors.New("config.vdf 中未找到 font 配置块")
	}
	depth := 0
	seenOpen := false
	for i := start; i < len(lines); i++ {
		body := lineWithoutLineBreak(lines[i])
		if strings.HasPrefix(strings.TrimSpace(lines[start]), "//") {
			body = uncommentConfigLine(body)
		}
		inString := false
		for j := 0; j < len(body); j++ {
			r := body[j]
			if inString && r == '\\' && j+1 < len(body) {
				j++
				continue
			}
			if r == '"' {
				inString = !inString
				continue
			}
			if inString {
				continue
			}
			if r == '/' && j+1 < len(body) && body[j+1] == '/' {
				break
			}
			switch r {
			case '{':
				depth++
				seenOpen = true
			case '}':
				if seenOpen {
					depth--
					if depth == 0 {
						return start, i + 1, nil
					}
				}
			}
		}
	}
	return 0, 0, errors.New("config.vdf 中 font 配置块不完整")
}

func fontBlockUsesSystem(lines []string) bool {
	for _, line := range lines {
		body := lineWithoutLineBreak(line)
		if regexp.MustCompile(`^\s*"Tahoma"\s+"[^"]+"`).MatchString(body) {
			return true
		}
	}
	return false
}

func fontBlockIsCommented(lines []string) bool {
	for _, line := range lines {
		body := strings.TrimSpace(lineWithoutLineBreak(line))
		if body == "" {
			continue
		}
		return strings.HasPrefix(body, `// "font"`)
	}
	return false
}

func activateTahomaFontLine(lines []string, systemFont string) error {
	re := regexp.MustCompile(`^(\s*)(//\s*)?"Tahoma"\s+"((?:\\.|[^"\\])*)"([^\r\n]*)`)
	for i, line := range lines {
		body, br := splitLineBreak(line)
		m := re.FindStringSubmatch(body)
		if len(m) == 5 {
			lines[i] = fmt.Sprintf(`%s"Tahoma" "%s"%s%s`, m[1], strings.ReplaceAll(strings.ReplaceAll(systemFont, `\`, `\\`), `"`, `\"`), m[4], br)
			return nil
		}
	}
	return errors.New("config.vdf 中未找到 Tahoma 字体替换行")
}

func commentConfigLine(line string) string {
	body, br := splitLineBreak(line)
	if strings.TrimSpace(body) == "" {
		return line
	}
	indentLen := len(body) - len(strings.TrimLeft(body, " \t"))
	return body[:indentLen] + "// " + body[indentLen:] + br
}

func uncommentConfigLine(line string) string {
	body, br := splitLineBreak(line)
	re := regexp.MustCompile(`^([ \t]*)// ?(.*)$`)
	if m := re.FindStringSubmatch(body); len(m) == 3 {
		return m[1] + m[2] + br
	}
	return line
}

func lineWithoutLineBreak(line string) string {
	body, _ := splitLineBreak(line)
	return body
}

func splitLineBreak(line string) (string, string) {
	if strings.HasSuffix(line, "\r\n") {
		return strings.TrimSuffix(line, "\r\n"), "\r\n"
	}
	if strings.HasSuffix(line, "\n") {
		return strings.TrimSuffix(line, "\n"), "\n"
	}
	if strings.HasSuffix(line, "\r") {
		return strings.TrimSuffix(line, "\r"), "\r"
	}
	return line, ""
}

func systemDefaultFont() string {
	return fallbackSystemFont()
}

func fallbackSystemFont() string {
	build := regString(hkeyLocalMachine, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, "CurrentBuildNumber")
	if build == "" {
		build = regString(hkeyLocalMachine, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, "CurrentBuild")
	}
	if build != "" {
		var n int
		if _, err := fmt.Sscanf(build, "%d", &n); err == nil && n >= 6000 {
			return "Segoe UI"
		}
	}
	product := strings.ToLower(regString(hkeyLocalMachine, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, "ProductName"))
	if strings.Contains(product, "xp") || strings.Contains(product, "2003") {
		return "Tahoma"
	}
	return "Segoe UI"
}

func uniqueExistingDirs(paths []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range paths {
		if p == "" || !exists(p) {
			continue
		}
		c := clean(p)
		k := strings.ToLower(c)
		if !seen[k] {
			seen[k] = true
			out = append(out, c)
		}
	}
	return out
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func clean(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return filepath.Clean(abs)
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

func utf16Ptr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func loadL4nOptionsIntoCombo() {
	root, err := packageRoot()
	if err != nil {
		return
	}
	procSendMessageW.Call(comboL4n, 0x014B, 0, 0)
	l4nOptions = discoverL4nOptions(root, resourceRoot(root))
	changeWorkflow(func(s *workflowState) { s.L4NReady = len(l4nOptions) > 0 })
	for _, opt := range l4nOptions {
		procSendMessageW.Call(comboL4n, cbAddString, 0, uintptr(unsafe.Pointer(utf16Ptr(opt.Name))))
	}
	if len(l4nOptions) > 0 {
		procSendMessageW.Call(comboL4n, cbSetCurSel, 0, 0)
	}
	appendLog(fmt.Sprintf("[prepare] loaded %d L4N versions", len(l4nOptions)))
}
func selectedL4nOption() (dxvkOption, error) {
	if len(l4nOptions) == 0 {
		return dxvkOption{}, errors.New("未找到 L4N 资源目录或压缩包")
	}
	ret, _, _ := procSendMessageW.Call(comboL4n, cbGetCurSel, 0, 0)
	i := int(int32(ret))
	if i < 0 || i >= len(l4nOptions) {
		return dxvkOption{}, errors.New("请选择 L4N 版本")
	}
	return l4nOptions[i], nil
}
