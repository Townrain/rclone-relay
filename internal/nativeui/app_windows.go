//go:build windows

package nativeui

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"rclone-relay/internal/config"
	"rclone-relay/internal/engine"
	"rclone-relay/internal/gateway"
	"rclone-relay/internal/rclone"
)

var (
	modUxtheme         = syscall.NewLazyDLL("uxtheme.dll")
	procSetWindowTheme = modUxtheme.NewProc("SetWindowTheme")
)

func setWindowTheme(hwnd uintptr, appName, idList string) {
	if procSetWindowTheme.Find() != nil || hwnd == 0 {
		return
	}
	var p1, p2 uintptr
	if appName != "<nil>" {
		p1 = uintptr(unsafe.Pointer(utf16Ptr(appName)))
	}
	if idList != "<nil>" {
		p2 = uintptr(unsafe.Pointer(utf16Ptr(idList)))
	}
	_, _, _ = procSetWindowTheme.Call(hwnd, p1, p2)
}

// Control IDs
const (
	idTabUpload = 1001 + iota
	idTabRestore
	idTabDoctor
	idTabSettings
	idBtnStartGw
	idBtnThemeToggle

	// Upload tab
	idCmbPreset
	idEditSrcPath
	idBtnBrowseSrc
	idLblPlanPreview
	idCmbRemote
	idEditRemotePath
	idRadAuto
	idRadAlways
	idRadNever
	idEditThreshNum
	idCmbThreshUnit
	idEditSliceNum
	idCmbSliceUnit
	idEditBwNum
	idCmbBwUnit
	idEditTransfers
	idEditParity
	idCmbVerifyMode
	idChkResume
	idChkDeleteLocal
	idBtnStartUpload
	idBtnCancelUpload

	// Restore tab
	idCmbRestoreRemote
	idEditRestorePath
	idBtnScanRestore
	idLvRestore
	idEditRestoreBase
	idEditRestoreOut
	idBtnBrowseOut
	idEditRestoreMD5
	idBtnStartRestore
	idBtnCancelRestore

	// Doctor & Cleanup tab
	idBtnRunDoctor
	idLvDoctor
	idBtnCleanPreview
	idBtnCleanExec
	idEditCleanOut

	// Settings & Gateway tab
	idBtnExportEncConf
	idEditCfgConf
	idBtnBrowseConf
	idBtnRescanRemotes
	idEditCfgHardMax
	idEditCfgChunkCheck
	idEditCfgRetries
	idEditCfgLowRetries
	idEditCfgTimeout
	idEditCfgConTimeout
	idEditCfgStall
	idCmbGwType
	idEditGwHost
	idEditGwPort
	idEditGwHealth
	idEditGwStartCmd
	idEditGwWorkDir
	idBtnApplySettings
	idBtnSaveProfile

	// Telemetry
	idEditLogs

	// Circular (?) help badge IDs
	idHelpPreset = 2001 + iota
	idHelpSrc
	idHelpRemote
	idHelpRemotePath
	idHelpSliceMode
	idHelpThresh
	idHelpSliceSz
	idHelpBw
	idHelpTransfers
	idHelpParity
	idHelpVerify
	idHelpResume
	idHelpDeleteLocal
	idHelpRsScan
	idHelpRsBase
	idHelpRsMD5
	idHelpRsOut
	idHelpDoctor
	idHelpCleanup
	idHelpCfgConf
	idHelpCfgHardMax
	idHelpCfgChunk
	idHelpCfgRetry
	idHelpGwType

	timerGatewayPoll = 1
)

type btnVariant int

const (
	btnSecondary btnVariant = iota
	btnPrimary
	btnDanger
	btnTab
	btnCompact
	btnHelp
)

type helpInfo struct {
	Title string
	Text  string
}

type App struct {
	baseDir     string
	profilesDir string
	logDir      string
	cacheDir    string
	version     string

	hwnd  uintptr
	hInst uintptr
	res   uiResources

	activeTab   int
	tabButtons  [4]uintptr
	tabCtrls    [4][]uintptr
	btnMeta     map[uintptr]btnVariant
	cardLabels  map[uintptr]bool
	mutedLbls   map[uintptr]bool
	accentLbls  map[uintptr]uint32 // optional status color override
	editCtrls   map[uintptr]bool
	comboCtrls  map[uintptr]bool
	checkCtrls  map[uintptr]bool
	helpHwnds   map[uintptr]bool
	helpMap     map[uintptr]helpInfo
	tooltipHwnd uintptr
	handCursor  uintptr

	// Circular (?) help badge HWNDs
	hlpPreset, hlpSrc, hlpRemote, hlpRemotePath         uintptr
	hlpSliceMode, hlpThresh, hlpSliceSz, hlpBw          uintptr
	hlpTransfers, hlpParity, hlpVerify, hlpResume, hlpDeleteLocal uintptr
	hlpRsScan, hlpRsBase, hlpRsMD5, hlpRsOut            uintptr
	hlpDoctor, hlpCleanup                               uintptr
	hlpCfgConf, hlpCfgHardMax, hlpCfgChunk, hlpCfgRetry uintptr
	hlpGwType                                           uintptr

	// Layout rects painted directly in WM_PAINT
	rcHeader    rect
	rcMainCard  rect
	rcTeleCard  rect
	rcGwStatus  rect
	rcProgTrack rect

	// Header controls
	btnStartGw uintptr
	btnTheme   uintptr

	// Tab 0: Upload controls
	lblPreset, cmbPreset             uintptr
	lblSrc, editSrc, btnBrowseSrc    uintptr
	lblPlanPreview                   uintptr
	lblRemote, cmbRemote             uintptr
	lblRemotePath, editRemotePath    uintptr
	lblSliceMode                     uintptr
	radAuto, radAlways, radNever     uintptr
	lblThresh, editThresh, cmbThresh uintptr
	lblSliceSz, editSlice, cmbSlice  uintptr
	lblBw, editBw, cmbBw             uintptr
	lblTransfers, editTransfers      uintptr
	lblParity, editParity            uintptr
	lblVerify, cmbVerify             uintptr
	chkResume, chkDeleteLocal        uintptr
	btnStartUpload, btnCancelUpload  uintptr

	// Tab 1: Restore controls
	lblRsRemote, cmbRsRemote          uintptr
	lblRsPath, editRsPath             uintptr
	btnScanRestore                    uintptr
	lvRestore                         uintptr
	lblRsBase, editRsBase             uintptr
	lblRsOut, editRsOut, btnBrowseOut uintptr
	lblRsMD5, editRsMD5               uintptr
	btnStartRestore, btnCancelRestore uintptr

	// Tab 2: Doctor & Cleanup controls
	btnRunDoctor    uintptr
	lvDoctor        uintptr
	lblCleanTitle   uintptr
	btnCleanPreview uintptr
	btnCleanExec    uintptr
	editCleanOut    uintptr

	// Tab 3: Settings & Gateway controls
	lblEngineInfo, btnExportEncConf        uintptr
	lblCfgConf, editCfgConf, btnBrowseConf uintptr
	btnRescanRemotes                       uintptr
	lblCfgHardMax, editCfgHardMax          uintptr
	lblCfgChunkCheck, editCfgChunkCheck    uintptr
	lblCfgRetries, editCfgRetries          uintptr
	lblCfgLowRetries, editCfgLowRetries    uintptr
	lblCfgTimeout, editCfgTimeout          uintptr
	lblCfgConTimeout, editCfgConTimeout    uintptr
	lblCfgStall, editCfgStall              uintptr
	lblGwType, cmbGwType                   uintptr
	lblGwHost, editGwHost                  uintptr
	lblGwPort, editGwPort                  uintptr
	lblGwHealth, editGwHealth              uintptr
	lblGwStartCmd, editGwStartCmd          uintptr
	lblGwWorkDir, editGwWorkDir            uintptr
	btnApplySettings, btnSaveProfile       uintptr

	// Telemetry
	editLogs uintptr

	// Domain state
	profile       config.Profile
	profiles      []config.ProfileEntry
	remotes       []config.RemoteInfo
	gw            gateway.Provider
	gwStatus      gateway.Status
	restoreGroups []engine.SliceGroup

	taskMu     sync.Mutex
	taskActive bool
	taskKind   string
	cancelFn   context.CancelFunc
	snap       engine.ProgressSnapshot
	lastLogTxt string

	// Thread-safe UI callback queue
	uiMu          sync.Mutex
	uiQueue       []func()
	suppressEvt   bool
	initialSource string
}

// LaunchOptions controls initial native GUI state (supporting dragging files onto the .exe icon).
type LaunchOptions struct {
	BaseDir       string
	Profile       config.Profile
	Version       string
	InitialSource string
}

var activeApp *App

// Run launches the pure native Windows Win32 desktop UI and blocks until the window is closed.
func Run(baseDir string, initial config.Profile, version string) error {
	return RunWithOptions(LaunchOptions{
		BaseDir: baseDir,
		Profile: initial,
		Version: version,
	})
}

// RunWithOptions launches the native GUI with optional pre-dropped source file or rclone.conf.
func RunWithOptions(opts LaunchOptions) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	initDPIAndControls()
	initial := opts.Profile
	baseDir := opts.BaseDir
	version := opts.Version
	if err := initial.Validate(); err != nil {
		return err
	}
	gw, err := gateway.New(initial.Gateway, baseDir)
	if err != nil {
		return err
	}

	cacheDir := initial.Rclone.CacheDir
	if strings.TrimSpace(cacheDir) == "" {
		cacheDir = filepath.Join(baseDir, ".cache")
	}

	app := &App{
		baseDir:       baseDir,
		profilesDir:   filepath.Join(baseDir, "profiles"),
		logDir:        filepath.Join(baseDir, "logs"),
		cacheDir:      cacheDir,
		version:       version,
		initialSource: strings.TrimSpace(opts.InitialSource),
		hInst:         getModuleHandle(),
		btnMeta:       map[uintptr]btnVariant{},
		cardLabels:    map[uintptr]bool{},
		mutedLbls:     map[uintptr]bool{},
		accentLbls:    map[uintptr]uint32{},
		editCtrls:     map[uintptr]bool{},
		comboCtrls:    map[uintptr]bool{},
		checkCtrls:    map[uintptr]bool{},
		helpHwnds:     map[uintptr]bool{},
		helpMap:       map[uintptr]helpInfo{},
		profile:       initial,
		gw:            gw,
		snap: engine.ProgressSnapshot{
			Phase:     "idle",
			Message:   "就绪 · 支持拖入待上传文件或直接拖入 rclone.conf 自动识别密钥",
			UpdatedAt: time.Now(),
			Logs:      []string{},
		},
	}
	activeApp = app
	defer func() {
		app.res.dispose()
		activeApp = nil
	}()

	className := utf16Ptr("RcloneRelayNativeWindow")
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	iconBig := loadAppIcon(app.hInst, 48)
	iconSmall := loadAppIcon(app.hInst, 16)

	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		Style:         csHRedraw | csVRedraw,
		LpfnWndProc:   syscall.NewCallback(wndProc),
		HInstance:     app.hInst,
		HIcon:         iconBig,
		HIconSm:       iconSmall,
		HCursor:       cursor,
		LpszClassName: className,
	}
	if atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		return fmt.Errorf("注册窗口类失败: %v", regErr)
	}

	// Compute centered DPI-appropriate initial bounds
	scrW, _, _ := procGetSystemMetrics.Call(smCxScreen)
	scrH, _, _ := procGetSystemMetrics.Call(smCyScreen)
	initW, initH := int32(940), int32(690)
	if int32(scrW) > 0 && initW > int32(scrW)*92/100 {
		initW = int32(scrW) * 92 / 100
	}
	if int32(scrH) > 0 && initH > int32(scrH)*90/100 {
		initH = int32(scrH) * 90 / 100
	}
	posX := (int32(scrW) - initW) / 2
	posY := (int32(scrH) - initH) / 2
	if posX < 16 {
		posX = 16
	}
	if posY < 16 {
		posY = 16
	}

	title := fmt.Sprintf("Rclone Relay %s", version)
	hwnd, _, createErr := procCreateWindowExW.Call(
		wsExAcceptFiles|wsExControlPnt,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16Ptr(title))),
		wsOverlappedWindow|wsClipChildren,
		uintptr(posX), uintptr(posY), uintptr(initW), uintptr(initH),
		0, 0, app.hInst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("创建主窗口失败: %v", createErr)
	}
	app.hwnd = hwnd

	dpi := getWindowDPI(hwnd)
	app.res.rebuildFonts(dpi)
	app.res.rebuildBrushes(lightPalette())
	applyDwmTheme(hwnd, false, app.res.pal.Header)
	app.handCursor, _, _ = procLoadCursorW.Call(0, idcHand)
	app.tooltipHwnd = createTooltipWindow(hwnd, app.hInst, app.res.s(360))

	// Re-scale window size cleanly if running on high-DPI display (> 96 DPI)
	if dpi > 96 {
		scaledW := app.res.s(940)
		scaledH := app.res.s(690)
		if int32(scrW) > 0 && scaledW > int32(scrW)*94/100 {
			scaledW = int32(scrW) * 94 / 100
		}
		if int32(scrH) > 0 && scaledH > int32(scrH)*92/100 {
			scaledH = int32(scrH) * 92 / 100
		}
		sx := (int32(scrW) - scaledW) / 2
		sy := (int32(scrH) - scaledH) / 2
		if sx < 10 {
			sx = 10
		}
		if sy < 10 {
			sy = 10
		}
		moveWin(hwnd, sx, sy, scaledW, scaledH)
	}

	app.createControls()
	app.loadInitialData()
	app.switchTab(0)
	app.relayout()

	if app.initialSource != "" {
		setWindowText(app.editSrc, app.initialSource)
		app.updatePlanPreview()
		app.appendLog("[启动载入] 已自动识别拖入的源文件: " + app.initialSource)
	}

	// Note Low Integrity transparently in log without blocking startup
	if label, rid, isLow := engine.ProcessIntegrityLevel(); isLow {
		app.appendLog(fmt.Sprintf("[提示] 当前目录带有 Windows %s Integrity (S-1-16-%d) 标签，可正常使用界面与加密上传；如需将分卷还原保存到普通目录，请将程序移至普通目录或 U 盘运行。", label, rid))
	}

	_, _, _ = procShowWindow.Call(hwnd, swShow)
	_, _, _ = procUpdateWindow.Call(hwnd)
	_, _, _ = procSetTimer.Call(hwnd, timerGatewayPoll, 6000, 0)
	app.pollGatewayAsync()

	// If startup config was encrypted (RCLONE_ENCRYPT_V0), unlock it right after window becomes visible.
	if startupCfg := config.DiscoverRcloneConfig(app.profile.Rclone.ConfigPath, app.baseDir); startupCfg != "" && rclone.IsEncryptedFile(startupCfg) {
		app.postUI(func() {
			app.loadRcloneConfigInteractive(startupCfg, true)
		})
	}

	var m winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		handled, _, _ := procIsDialogMessageW.Call(hwnd, uintptr(unsafe.Pointer(&m)))
		if handled == 0 {
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}
	return nil
}

func (a *App) postUI(fn func()) {
	a.uiMu.Lock()
	a.uiQueue = append(a.uiQueue, fn)
	a.uiMu.Unlock()
	if a.hwnd != 0 {
		_, _, _ = procPostMessageW.Call(a.hwnd, wmAppCallback, 0, 0)
	}
}

func (a *App) drainUICallbacks() {
	for {
		a.uiMu.Lock()
		if len(a.uiQueue) == 0 {
			a.uiMu.Unlock()
			return
		}
		batch := a.uiQueue
		a.uiQueue = nil
		a.uiMu.Unlock()
		for _, fn := range batch {
			fn()
		}
	}
}

func (a *App) switchTab(idx int) {
	if idx < 0 || idx >= 4 {
		return
	}
	a.activeTab = idx
	for t := 0; t < 4; t++ {
		vis := t == idx
		for _, h := range a.tabCtrls[t] {
			showWin(h, vis)
		}
		_, _, _ = procInvalidateRect.Call(a.tabButtons[t], 0, 1)
	}
	_, _, _ = procInvalidateRect.Call(a.hwnd, 0, 1)
}

func (a *App) toggleTheme() {
	if a.res.pal.Dark {
		a.res.rebuildBrushes(lightPalette())
		setWindowText(a.btnTheme, "深色")
	} else {
		a.res.rebuildBrushes(darkPalette())
		setWindowText(a.btnTheme, "浅色")
	}
	applyDwmTheme(a.hwnd, a.res.pal.Dark, a.res.pal.Header)
	a.applyListViewTheme()
	a.updatePlanPreview()
	_, _, _ = procRedrawWindow.Call(a.hwnd, 0, 0, rdwInvalidate|rdwErase|rdwAllChildren|rdwUpdateNow)
}

func (a *App) appendLog(line string) {
	a.snap.Logs = append(a.snap.Logs, line)
	if len(a.snap.Logs) > 300 {
		a.snap.Logs = a.snap.Logs[len(a.snap.Logs)-300:]
	}
	a.syncLogBox()
}

func (a *App) syncLogBox() {
	txt := strings.Join(a.snap.Logs, "\r\n")
	if txt == a.lastLogTxt {
		return
	}
	a.lastLogTxt = txt
	setWindowText(a.editLogs, txt)
	n := len(txt)
	_, _, _ = procSendMessageW.Call(a.editLogs, emSetSel, uintptr(n), uintptr(n))
	_, _, _ = procSendMessageW.Call(a.editLogs, emScrollCaret, 0, 0)
}

func (a *App) renderSnapshot(snap engine.ProgressSnapshot) {
	a.snap = snap
	a.syncLogBox()
	a.syncSliceInputs()
	if a.hwnd != 0 {
		_, _, _ = procInvalidateRect.Call(a.hwnd, uintptr(unsafe.Pointer(&a.rcTeleCard)), 0)
	}
}

func (a *App) pollGatewayAsync() {
	gw := a.gw
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		st := gw.Status(ctx)
		a.postUI(func() {
			a.gwStatus = st
			showWin(a.btnStartGw, st.Enabled && !st.Online && st.CanStart && !a.isTaskActive())
			_, _, _ = procInvalidateRect.Call(a.hwnd, uintptr(unsafe.Pointer(&a.rcHeader)), 0)
		})
	}()
}

func (a *App) isTaskActive() bool {
	a.taskMu.Lock()
	defer a.taskMu.Unlock()
	return a.taskActive
}

func wndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	a := activeApp
	if a == nil {
		ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
		return ret
	}

	switch msg {
	case wmEraseBkgnd:
		return 1

	case wmPaint:
		a.paintMain(hwnd)
		return 0

	case wmSize:
		a.relayout()
		_, _, _ = procInvalidateRect.Call(hwnd, 0, 0)
		return 0

	case wmGetMinMaxInfo:
		mmi := (*minMaxInfo)(ptrFromWin32(lParam))
		mmi.PtMinTrackSize.X = a.res.s(820)
		mmi.PtMinTrackSize.Y = a.res.s(620)
		return 0

	case wmSetCursor:
		if a.helpHwnds[wParam] && a.handCursor != 0 {
			_, _, _ = procSetCursor.Call(a.handCursor)
			return 1
		}

	case wmDpiChanged:
		newDPI := int32(loword(wParam))
		a.res.rebuildFonts(newDPI)
		a.reapplyFonts()
		if a.tooltipHwnd != 0 {
			_, _, _ = procSendMessageW.Call(a.tooltipHwnd, ttmSetMaxTipWidth, 0, uintptr(a.res.s(360)))
		}
		suggested := (*rect)(ptrFromWin32(lParam))
		moveWin(hwnd, suggested.Left, suggested.Top, suggested.Right-suggested.Left, suggested.Bottom-suggested.Top)
		a.relayout()
		_, _, _ = procRedrawWindow.Call(hwnd, 0, 0, rdwInvalidate|rdwErase|rdwAllChildren|rdwUpdateNow)
		return 0

	case wmDrawItem:
		dis := (*drawItemStruct)(ptrFromWin32(lParam))
		if _, ok := a.btnMeta[dis.HwndItem]; ok {
			a.drawOwnerButton(dis)
			return 1
		}

	case wmCtlColorStatic, wmCtlColorBtn:
		hdc := wParam
		ctrl := lParam
		if ctrl == a.editLogs || ctrl == a.editCleanOut {
			_, _, _ = procSetTextColor.Call(hdc, uintptr(a.res.pal.LogText))
			_, _, _ = procSetBkColor.Call(hdc, uintptr(a.res.pal.LogBg))
			return a.res.brLog
		}
		if a.cardLabels[ctrl] {
			col := a.res.pal.Text
			if a.mutedLbls[ctrl] {
				col = a.res.pal.TextMuted
			}
			if ov, ok := a.accentLbls[ctrl]; ok {
				col = ov
			}
			_, _, _ = procSetTextColor.Call(hdc, uintptr(col))
			_, _, _ = procSetBkColor.Call(hdc, uintptr(a.res.pal.Card))
			return a.res.brCard
		}

	case wmCtlColorEdit, wmCtlColorList:
		hdc := wParam
		ctrl := lParam
		if ctrl == a.editLogs || ctrl == a.editCleanOut {
			_, _, _ = procSetTextColor.Call(hdc, uintptr(a.res.pal.LogText))
			_, _, _ = procSetBkColor.Call(hdc, uintptr(a.res.pal.LogBg))
			return a.res.brLog
		}
		if a.editCtrls[ctrl] {
			_, _, _ = procSetTextColor.Call(hdc, uintptr(a.res.pal.Text))
			_, _, _ = procSetBkColor.Call(hdc, uintptr(a.res.pal.InputBg))
			return a.res.brInput
		}

	case wmCommand:
		a.handleCommand(wParam, lParam)
		return 0

	case wmNotify:
		a.handleNotify(lParam)
		return 0

	case wmDropFiles:
		if paths := dragQueryAllFiles(wParam); len(paths) > 0 {
			a.handleDroppedFiles(paths)
		}
		return 0

	case wmTimer:
		if wParam == timerGatewayPoll {
			a.pollGatewayAsync()
		}
		return 0

	case wmAppCallback:
		a.drainUICallbacks()
		return 0

	case wmClose:
		if a.isTaskActive() {
			if msgBox(hwnd, "正在传输中", "当前有上传或还原任务正在执行，关闭窗口将中止传输。\n\n确认中止并退出？", mbYesNo|mbIconWarning) != idYes {
				return 0
			}
			a.onCancelTask()
			time.Sleep(200 * time.Millisecond)
		}
		_, _, _ = procKillTimer.Call(hwnd, timerGatewayPoll)
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0

	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}

func (a *App) reapplyFonts() {
	for t := 0; t < 4; t++ {
		for _, h := range a.tabCtrls[t] {
			setFont(h, a.res.fontUI)
		}
	}
	for _, h := range a.tabButtons {
		setFont(h, a.res.fontBold)
	}
	setFont(a.btnStartGw, a.res.fontSmall)
	setFont(a.btnTheme, a.res.fontSmall)
	setFont(a.lblPlanPreview, a.res.fontBold)
	setFont(a.btnStartUpload, a.res.fontBold)
	setFont(a.btnStartRestore, a.res.fontBold)
	setFont(a.btnRunDoctor, a.res.fontBold)
	setFont(a.btnApplySettings, a.res.fontBold)
	setFont(a.lblEngineInfo, a.res.fontBold)
	setFont(a.editLogs, a.res.fontMono)
	setFont(a.editCleanOut, a.res.fontMono)
	for h := range a.helpHwnds {
		setFont(h, a.res.fontSmallBold)
	}
}

func parseIntRaw(s string, def int) int {
	t := strings.TrimSpace(s)
	if t == "" {
		return def
	}
	v, err := strconv.Atoi(t)
	if err != nil {
		return def
	}
	return v
}

func (a *App) validateNumericInputs() error {
	if !checkGet(a.radNever) {
		if t := strings.TrimSpace(getWindowText(a.editParity)); t != "" {
			v, err := strconv.Atoi(t)
			if err != nil || v < 0 || v > 32 {
				return fmt.Errorf("纠删冗余片数必须为 0~32 的整数，当前输入: %q", t)
			}
		}
	}
	if t := strings.TrimSpace(getWindowText(a.editTransfers)); t != "" {
		v, err := strconv.Atoi(t)
		if err != nil || v < 1 || v > 32 {
			return fmt.Errorf("直传并发数必须为 1~32 的整数，当前输入: %q", t)
		}
	}
	return nil
}

func parseIntOr(s string, def, minV, maxV int) int {
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
