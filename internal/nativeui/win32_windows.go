//go:build windows

package nativeui

import (
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	modUser32   = syscall.NewLazyDLL("user32.dll")
	modGdi32    = syscall.NewLazyDLL("gdi32.dll")
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modComctl32 = syscall.NewLazyDLL("comctl32.dll")
	modComdlg32 = syscall.NewLazyDLL("comdlg32.dll")
	modShell32  = syscall.NewLazyDLL("shell32.dll")
	modDwmapi   = syscall.NewLazyDLL("dwmapi.dll")

	procGetModuleHandleW            = modKernel32.NewProc("GetModuleHandleW")
	procMulDiv                      = modKernel32.NewProc("MulDiv")
	procInitCommonControlsEx        = modComctl32.NewProc("InitCommonControlsEx")
	procRegisterClassExW            = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW             = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow               = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW              = modUser32.NewProc("DefWindowProcW")
	procShowWindow                  = modUser32.NewProc("ShowWindow")
	procUpdateWindow                = modUser32.NewProc("UpdateWindow")
	procGetMessageW                 = modUser32.NewProc("GetMessageW")
	procTranslateMessage            = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW            = modUser32.NewProc("DispatchMessageW")
	procIsDialogMessageW            = modUser32.NewProc("IsDialogMessageW")
	procPostQuitMessage             = modUser32.NewProc("PostQuitMessage")
	procPostMessageW                = modUser32.NewProc("PostMessageW")
	procSendMessageW                = modUser32.NewProc("SendMessageW")
	procLoadCursorW                 = modUser32.NewProc("LoadCursorW")
	procLoadImageW                  = modUser32.NewProc("LoadImageW")
	procGetClientRect               = modUser32.NewProc("GetClientRect")
	procMoveWindow                  = modUser32.NewProc("MoveWindow")
	procInvalidateRect              = modUser32.NewProc("InvalidateRect")
	procBeginPaint                  = modUser32.NewProc("BeginPaint")
	procEndPaint                    = modUser32.NewProc("EndPaint")
	procFillRect                    = modUser32.NewProc("FillRect")
	procDrawTextW                   = modUser32.NewProc("DrawTextW")
	procSetWindowTextW              = modUser32.NewProc("SetWindowTextW")
	procGetWindowTextW              = modUser32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW        = modUser32.NewProc("GetWindowTextLengthW")
	procEnableWindow                = modUser32.NewProc("EnableWindow")
	procMessageBoxW                 = modUser32.NewProc("MessageBoxW")
	procSetTimer                    = modUser32.NewProc("SetTimer")
	procKillTimer                   = modUser32.NewProc("KillTimer")
	procGetSystemMetrics            = modUser32.NewProc("GetSystemMetrics")
	procSetProcessDpiAwarenessCtx   = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware          = modUser32.NewProc("SetProcessDPIAware")
	procGetDpiForWindow             = modUser32.NewProc("GetDpiForWindow")
	procSetWindowPos                = modUser32.NewProc("SetWindowPos")
	procRedrawWindow                = modUser32.NewProc("RedrawWindow")
	procEnumChildWindows            = modUser32.NewProc("EnumChildWindows")
	procGetDC                       = modUser32.NewProc("GetDC")
	procReleaseDC                   = modUser32.NewProc("ReleaseDC")
	procSetCursor                   = modUser32.NewProc("SetCursor")

	procCreateFontW             = modGdi32.NewProc("CreateFontW")
	procCreateSolidBrush        = modGdi32.NewProc("CreateSolidBrush")
	procCreatePen               = modGdi32.NewProc("CreatePen")
	procSelectObject            = modGdi32.NewProc("SelectObject")
	procDeleteObject            = modGdi32.NewProc("DeleteObject")
	procSetTextColor            = modGdi32.NewProc("SetTextColor")
	procSetBkMode               = modGdi32.NewProc("SetBkMode")
	procSetBkColor              = modGdi32.NewProc("SetBkColor")
	procRoundRect               = modGdi32.NewProc("RoundRect")
	procEllipse                 = modGdi32.NewProc("Ellipse")
	procMoveToEx                = modGdi32.NewProc("MoveToEx")
	procLineTo                  = modGdi32.NewProc("LineTo")
	procCreateCompatibleDC      = modGdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap  = modGdi32.NewProc("CreateCompatibleBitmap")
	procDeleteDC                = modGdi32.NewProc("DeleteDC")
	procBitBlt                  = modGdi32.NewProc("BitBlt")
	procGetStockObject          = modGdi32.NewProc("GetStockObject")
	procGetTextExtentPoint32W   = modGdi32.NewProc("GetTextExtentPoint32W")

	procGetOpenFileNameW = modComdlg32.NewProc("GetOpenFileNameW")
	procGetSaveFileNameW = modComdlg32.NewProc("GetSaveFileNameW")
	procDragQueryFileW   = modShell32.NewProc("DragQueryFileW")
	procDragFinish       = modShell32.NewProc("DragFinish")
	procDwmSetWindowAttr = modDwmapi.NewProc("DwmSetWindowAttribute")
)

// Window & control constants
const (
	wsOverlappedWindow = 0x00CF0000
	wsPopup            = 0x80000000
	wsVisible          = 0x10000000
	wsChild            = 0x40000000
	wsTabStop          = 0x00010000
	wsGroup            = 0x00020000
	wsBorder           = 0x00800000
	wsVScroll          = 0x00200000
	wsClipChildren     = 0x02000000
	wsClipSiblings     = 0x04000000

	wsExTopMost     = 0x00000008
	wsExAcceptFiles = 0x00000010
	wsExClientEdge  = 0x00000200
	wsExControlPnt  = 0x00010000

	csHRedraw = 0x0002
	csVRedraw = 0x0001

	swHide = 0
	swShow = 5

	cwUseDefault = 0x80000000

	idcArrow = 32512
	idcHand  = 32649
	imageIcon = 1
	lrDefaultColor = 0x0000
	lrShared       = 0x8000

	smCxScreen = 0
	smCyScreen = 1

	// Window messages
	wmDestroy        = 0x0002
	wmSize           = 0x0005
	wmPaint          = 0x000F
	wmClose          = 0x0010
	wmEraseBkgnd     = 0x0014
	wmSetCursor      = 0x0020
	wmGetMinMaxInfo  = 0x0024
	wmDrawItem       = 0x002B
	wmSetFont        = 0x0030
	wmNotify         = 0x004E
	wmCommand        = 0x0111
	wmTimer          = 0x0113
	wmCtlColorEdit   = 0x0133
	wmCtlColorList   = 0x0134
	wmCtlColorBtn    = 0x0135
	wmCtlColorStatic = 0x0138
	wmDropFiles      = 0x0233
	wmDpiChanged     = 0x02E0
	wmApp            = 0x8000
	wmAppCallback    = wmApp + 1

	// Tooltip styles & messages
	ttsAlwaystip      = 0x01
	ttsNoPrefix       = 0x02
	ttfIdIsHwnd       = 0x0001
	ttfSubclass       = 0x0010
	ttmSetDelayTime   = 0x0400 + 3
	ttmSetMaxTipWidth = 0x0400 + 24
	ttmAddToolW       = 0x0400 + 50
	ttmSetTitleW      = 0x0400 + 33
	ttdtReshow        = 1
	ttdtAutopop       = 2
	ttdtInitial       = 3

	// Button styles & messages
	bsPushButton    = 0x00000000
	bsAutoCheckBox  = 0x00000003
	bsAutoRadioBtn  = 0x00000009
	bsOwnerDraw     = 0x0000000B
	bmGetCheck      = 0x00F0
	bmSetCheck      = 0x00F1
	bstUnchecked    = 0
	bstChecked      = 1
	bnClicked       = 0
	odsSelected     = 0x0001
	odsDisabled     = 0x0004
	odsFocus        = 0x0010

	// Edit styles & messages
	esLeft        = 0x0000
	esMultiline   = 0x0004
	esAutoVScroll = 0x0040
	esAutoHScroll = 0x0080
	esReadOnly    = 0x0800
	enChange      = 0x0300
	emSetSel      = 0x00B1
	emScrollCaret = 0x00B7
	emSetCueBanner = 0x1501

	// Static styles
	ssLeft        = 0x00000000
	ssCenterImage = 0x00000200
	ssEndEllipsis = 0x00008000

	// ComboBox styles & messages
	cbsDropDownList = 0x0003
	cbsHasStrings   = 0x0200
	cbAddString     = 0x0143
	cbResetContent  = 0x014B
	cbGetCurSel     = 0x0147
	cbSetCurSel     = 0x014E
	cbGetLBText     = 0x0148
	cbGetLBTextLen  = 0x0149
	cbnSelChange    = 1

	// ListView styles & messages
	lvsReport        = 0x0001
	lvsSingleSel     = 0x0004
	lvsShowSelAlways = 0x0008
	lvsExGridLines   = 0x00000001
	lvsExFullRowSel  = 0x00000020
	lvsExDoubleBuf   = 0x00010000
	lvmFirst         = 0x1000
	lvmDeleteAll     = lvmFirst + 9
	lvmGetNextItem   = lvmFirst + 12
	lvmSetBkColor    = lvmFirst + 1
	lvmSetTextColor  = lvmFirst + 36
	lvmSetTextBkCol  = lvmFirst + 38
	lvmSetExtStyle   = lvmFirst + 54
	lvmInsertItemW   = lvmFirst + 77
	lvmInsertColW    = lvmFirst + 97
	lvmSetColWidth   = lvmFirst + 30
	lvmSetItemTextW  = lvmFirst + 116
	lvniSelected     = 0x0002
	lvcfFmt          = 0x0001
	lvcfWidth        = 0x0002
	lvcfText         = 0x0004
	lvcfSubItem      = 0x0008
	lvifText         = 0x0001
	nmClick          = ^uint32(1) // (UINT)-2
	nmDblClk         = ^uint32(2) // (UINT)-3
	lvnItemChanged   = ^uint32(100) // (UINT)-101

	// GDI / DrawText
	dtLeft       = 0x00000000
	dtCenter     = 0x00000001
	dtRight      = 0x00000002
	dtVCenter    = 0x00000004
	dtSingleLine = 0x00000020
	dtNoPrefix   = 0x00000800
	dtEndEllip   = 0x00008000
	transparent  = 1
	opaque       = 2
	psSolid      = 0
	nullPen      = 8
	srccopy      = 0x00CC0020

	// MessageBox
	mbOK            = 0x00000000
	mbYesNo         = 0x00000004
	mbIconError     = 0x00000010
	mbIconWarning   = 0x00000030
	mbIconInfo      = 0x00000040
	mbSetForeground = 0x00010000
	idYes           = 6

	// DWM
	dwmwaUseImmersiveDarkMode = 20
	dwmwaWindowCornerPref     = 33
	dwmwaCaptionColor         = 35
	dwmwcpRound               = 2

	// RedrawWindow
	rdwInvalidate  = 0x0001
	rdwErase       = 0x0004
	rdwAllChildren = 0x0080
	rdwUpdateNow   = 0x0100
)

type point struct {
	X, Y int32
}

type winSize struct {
	CX, CY int32
}

type rect struct {
	Left, Top, Right, Bottom int32
}

type toolInfoW struct {
	CbSize     uint32
	UFlags     uint32
	Hwnd       uintptr
	UId        uintptr
	Rect       rect
	Hinst      uintptr
	LpszText   *uint16
	LParam     uintptr
	LpReserved unsafe.Pointer
}

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type paintStruct struct {
	HDC         uintptr
	FErase      int32
	RcPaint     rect
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}

type minMaxInfo struct {
	PtReserved     point
	PtMaxSize      point
	PtMaxPosition  point
	PtMinTrackSize point
	PtMaxTrackSize point
}

type initCommonControlsExStruct struct {
	DwSize uint32
	DwICC  uint32
}

type drawItemStruct struct {
	CtlType    uint32
	CtlID      uint32
	ItemID     uint32
	ItemAction uint32
	ItemState  uint32
	HwndItem   uintptr
	HDC        uintptr
	RcItem     rect
	ItemData   uintptr
}

type nmhdr struct {
	HwndFrom uintptr
	IDFrom   uintptr
	Code     uint32
}

type nmListView struct {
	Hdr       nmhdr
	IItem     int32
	ISubItem  int32
	UNewState uint32
	UOldState uint32
	UChanged  uint32
	PtAction  point
	LParam    uintptr
}

type lvColumnW struct {
	Mask       uint32
	Fmt        int32
	Cx         int32
	PszText    *uint16
	CchTextMax int32
	ISubItem   int32
	IImage     int32
	IOrder     int32
	CxMin      int32
	CxDefault  int32
	CxIdeal    int32
}

type lvItemW struct {
	Mask       uint32
	IItem      int32
	ISubItem   int32
	State      uint32
	StateMask  uint32
	PszText    *uint16
	CchTextMax int32
	IImage     int32
	LParam     uintptr
	IIndent    int32
	IGroupId   int32
	CColumns   uint32
	PuColumns  *uint32
	PiColFmt   *int32
	IGroup     int32
}

type openFileNameW struct {
	LStructSize       uint32
	HwndOwner         uintptr
	HInstance         uintptr
	LpstrFilter       *uint16
	LpstrCustomFilter *uint16
	NMaxCustFilter    uint32
	NFilterIndex      uint32
	LpstrFile         *uint16
	NMaxFile          uint32
	LpstrFileTitle    *uint16
	NMaxFileTitle     uint32
	LpstrInitialDir   *uint16
	LpstrTitle        *uint16
	Flags             uint32
	NFileOffset       uint16
	NFileExtension    uint16
	LpstrDefExt       *uint16
	LCustData         uintptr
	LpfnHook          uintptr
	LpTemplateName    *uint16
	PvReserved        unsafe.Pointer
	DwReserved        uint32
	FlagsEx           uint32
}

// ptrFromWin32 converts an OS-owned Win32 lParam address (such as MINMAXINFO, DRAWITEMSTRUCT,
// NMHDR, or RECT during WM_DPICHANGED) to unsafe.Pointer. Only valid for non-Go OS-allocated
// structures delivered inside Win32 callbacks for the duration of that message.
func ptrFromWin32(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

func utf16Ptr(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		p, _ = syscall.UTF16PtrFromString("")
	}
	return p
}

func rgb(r, g, b uint8) uint32 {
	return uint32(r) | (uint32(g) << 8) | (uint32(b) << 16)
}

func loword(v uintptr) uint16 { return uint16(v & 0xFFFF) }
func hiword(v uintptr) uint16 { return uint16((v >> 16) & 0xFFFF) }

func initDPIAndControls() {
	// PerMonitorV2 (-4 as signed intptr)
	if procSetProcessDpiAwarenessCtx.Find() == nil {
		perMonV2 := ^uintptr(3)
		_, _, _ = procSetProcessDpiAwarenessCtx.Call(perMonV2)
	} else if procSetProcessDPIAware.Find() == nil {
		_, _, _ = procSetProcessDPIAware.Call()
	}
	icc := initCommonControlsExStruct{
		DwSize: uint32(unsafe.Sizeof(initCommonControlsExStruct{})),
		DwICC:  0x00004000 | 0x000000FF | 0x00000001 | 0x00000020, // STANDARD | WIN95 | LISTVIEW | PROGRESS
	}
	_, _, _ = procInitCommonControlsEx.Call(uintptr(unsafe.Pointer(&icc)))
}

func getWindowDPI(hwnd uintptr) int32 {
	if procGetDpiForWindow.Find() == nil && hwnd != 0 {
		d, _, _ := procGetDpiForWindow.Call(hwnd)
		if d >= 72 && d <= 480 {
			return int32(d)
		}
	}
	return 96
}

func getModuleHandle() uintptr {
	h, _, _ := procGetModuleHandleW.Call(0)
	return h
}

func loadAppIcon(hInst uintptr, size int32) uintptr {
	// Resource ID 1 matches RT_GROUP_ICON in rsrc_windows_amd64.syso
	h, _, _ := procLoadImageW.Call(hInst, 1, imageIcon, uintptr(size), uintptr(size), lrDefaultColor|lrShared)
	return h
}

func createFont(face string, pt int32, dpi int32, weight int32) uintptr {
	h, _, _ := procMulDiv.Call(uintptr(pt), uintptr(dpi), 72)
	negH := -int32(h)
	f, _, _ := procCreateFontW.Call(
		uintptr(negH),
		0, 0, 0,
		uintptr(weight),
		0, 0, 0,
		1, // DEFAULT_CHARSET
		0, 0,
		5, // CLEARTYPE_QUALITY
		0,
		uintptr(unsafe.Pointer(utf16Ptr(face))),
	)
	return f
}

func setFont(hwnd, font uintptr) {
	if hwnd != 0 && font != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetFont, font, 1)
	}
}

func setWindowText(hwnd uintptr, s string) {
	if hwnd != 0 {
		_, _, _ = procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(utf16Ptr(s))))
	}
}

func getWindowText(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+2)
	_, _, _ = procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

func setCueBanner(hwnd uintptr, text string) {
	if hwnd != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, emSetCueBanner, 1, uintptr(unsafe.Pointer(utf16Ptr(text))))
	}
}

func moveWin(hwnd uintptr, x, y, w, h int32) {
	if hwnd != 0 {
		_, _, _ = procMoveWindow.Call(hwnd, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 1)
	}
}

func showWin(hwnd uintptr, visible bool) {
	if hwnd == 0 {
		return
	}
	cmd := uintptr(swHide)
	if visible {
		cmd = swShow
	}
	_, _, _ = procShowWindow.Call(hwnd, cmd)
}

func enableWin(hwnd uintptr, enabled bool) {
	if hwnd == 0 {
		return
	}
	v := uintptr(0)
	if enabled {
		v = 1
	}
	_, _, _ = procEnableWindow.Call(hwnd, v)
}

func checkGet(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procSendMessageW.Call(hwnd, bmGetCheck, 0, 0)
	return r == bstChecked
}

func checkSet(hwnd uintptr, checked bool) {
	if hwnd == 0 {
		return
	}
	v := uintptr(bstUnchecked)
	if checked {
		v = bstChecked
	}
	_, _, _ = procSendMessageW.Call(hwnd, bmSetCheck, v, 0)
}

func comboReset(hwnd uintptr) {
	if hwnd != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, cbResetContent, 0, 0)
	}
}

func comboAdd(hwnd uintptr, text string) {
	if hwnd != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, cbAddString, 0, uintptr(unsafe.Pointer(utf16Ptr(text))))
	}
}

func comboSetSel(hwnd uintptr, idx int) {
	if hwnd != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, cbSetCurSel, uintptr(idx), 0)
	}
}

func comboGetSel(hwnd uintptr) int {
	if hwnd == 0 {
		return -1
	}
	r, _, _ := procSendMessageW.Call(hwnd, cbGetCurSel, 0, 0)
	return int(int32(r))
}

func comboGetText(hwnd uintptr) string {
	idx := comboGetSel(hwnd)
	if idx < 0 {
		return ""
	}
	n, _, _ := procSendMessageW.Call(hwnd, cbGetLBTextLen, uintptr(idx), 0)
	if int32(n) <= 0 {
		return ""
	}
	buf := make([]uint16, n+2)
	_, _, _ = procSendMessageW.Call(hwnd, cbGetLBText, uintptr(idx), uintptr(unsafe.Pointer(&buf[0])))
	return syscall.UTF16ToString(buf)
}

func lvClear(hwnd uintptr) {
	if hwnd != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, lvmDeleteAll, 0, 0)
	}
}

func lvSetExtStyle(hwnd uintptr, style uint32) {
	if hwnd != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, lvmSetExtStyle, uintptr(style), uintptr(style))
	}
}

func lvInsertColumn(hwnd uintptr, idx int32, title string, width int32) {
	if hwnd == 0 {
		return
	}
	col := lvColumnW{
		Mask:     lvcfFmt | lvcfWidth | lvcfText | lvcfSubItem,
		Fmt:      0, // LVCFMT_LEFT
		Cx:       width,
		PszText:  utf16Ptr(title),
		ISubItem: idx,
	}
	_, _, _ = procSendMessageW.Call(hwnd, lvmInsertColW, uintptr(idx), uintptr(unsafe.Pointer(&col)))
}

func lvSetColumnWidth(hwnd uintptr, idx int32, width int32) {
	if hwnd != 0 && width > 20 {
		_, _, _ = procSendMessageW.Call(hwnd, lvmSetColWidth, uintptr(idx), uintptr(width))
	}
}

func lvAddRow(hwnd uintptr, rowIdx int32, cols ...string) {
	if hwnd == 0 || len(cols) == 0 {
		return
	}
	item := lvItemW{
		Mask:    lvifText,
		IItem:   rowIdx,
		PszText: utf16Ptr(cols[0]),
	}
	inserted, _, _ := procSendMessageW.Call(hwnd, lvmInsertItemW, 0, uintptr(unsafe.Pointer(&item)))
	idx := int32(inserted)
	for i := 1; i < len(cols); i++ {
		sub := lvItemW{
			ISubItem: int32(i),
			PszText:  utf16Ptr(cols[i]),
		}
		_, _, _ = procSendMessageW.Call(hwnd, lvmSetItemTextW, uintptr(idx), uintptr(unsafe.Pointer(&sub)))
	}
}

func lvGetSelected(hwnd uintptr) int {
	if hwnd == 0 {
		return -1
	}
	r, _, _ := procSendMessageW.Call(hwnd, lvmGetNextItem, ^uintptr(0), lvniSelected)
	return int(int32(r))
}

func lvSetColors(hwnd uintptr, bg, text uint32) {
	if hwnd == 0 {
		return
	}
	_, _, _ = procSendMessageW.Call(hwnd, lvmSetBkColor, 0, uintptr(bg))
	_, _, _ = procSendMessageW.Call(hwnd, lvmSetTextBkCol, 0, uintptr(bg))
	_, _, _ = procSendMessageW.Call(hwnd, lvmSetTextColor, 0, uintptr(text))
}

func msgBox(hwnd uintptr, title, text string, flags uint32) int {
	r, _, _ := procMessageBoxW.Call(
		hwnd,
		uintptr(unsafe.Pointer(utf16Ptr(text))),
		uintptr(unsafe.Pointer(utf16Ptr(title))),
		uintptr(flags|mbSetForeground),
	)
	return int(r)
}

func applyDwmTheme(hwnd uintptr, dark bool, captionColor uint32) {
	if procDwmSetWindowAttr.Find() != nil || hwnd == 0 {
		return
	}
	var darkVal uint32
	if dark {
		darkVal = 1
	}
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&darkVal)), 4)
	corner := uint32(dwmwcpRound)
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaWindowCornerPref, uintptr(unsafe.Pointer(&corner)), 4)
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaCaptionColor, uintptr(unsafe.Pointer(&captionColor)), 4)
}

// buildFilterUTF16 turns "Label1|*.ext1|Label2|*.*" into Windows double-NUL filter buffer.
func buildFilterUTF16(spec string) []uint16 {
	if strings.TrimSpace(spec) == "" {
		spec = "所有文件 (*.*)|*.*"
	}
	parts := strings.Split(spec, "|")
	var out []uint16
	for _, p := range parts {
		out = append(out, utf16.Encode([]rune(p))...)
		out = append(out, 0)
	}
	out = append(out, 0)
	return out
}

func openFileDialogWin32(owner uintptr, title, filterSpec string) string {
	buf := make([]uint16, 4096)
	flt := buildFilterUTF16(filterSpec)
	ofn := openFileNameW{
		LStructSize: uint32(unsafe.Sizeof(openFileNameW{})),
		HwndOwner:   owner,
		LpstrFilter: &flt[0],
		LpstrFile:   &buf[0],
		NMaxFile:    uint32(len(buf)),
		LpstrTitle:  utf16Ptr(title),
		Flags:       0x00080000 | 0x00001000 | 0x00000800 | 0x00000008, // EXPLORER | FILEMUSTEXIST | PATHMUSTEXIST | NOCHANGEDIR
	}
	ok, _, _ := procGetOpenFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
	if ok == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

func saveFileDialogWin32(owner uintptr, title, filterSpec, defaultName string) string {
	buf := make([]uint16, 4096)
	if defaultName != "" {
		enc := utf16.Encode([]rune(defaultName))
		if len(enc) < len(buf)-1 {
			copy(buf, enc)
		}
	}
	flt := buildFilterUTF16(filterSpec)
	ofn := openFileNameW{
		LStructSize: uint32(unsafe.Sizeof(openFileNameW{})),
		HwndOwner:   owner,
		LpstrFilter: &flt[0],
		LpstrFile:   &buf[0],
		NMaxFile:    uint32(len(buf)),
		LpstrTitle:  utf16Ptr(title),
		Flags:       0x00080000 | 0x00000002 | 0x00000800 | 0x00000008, // EXPLORER | OVERWRITEPROMPT | PATHMUSTEXIST | NOCHANGEDIR
	}
	ok, _, _ := procGetSaveFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
	if ok == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

func dragQueryAllFiles(hDrop uintptr) []string {
	defer procDragFinish.Call(hDrop)
	cnt, _, _ := procDragQueryFileW.Call(hDrop, 0xFFFFFFFF, 0, 0)
	if cnt == 0 || cnt > 64 {
		return nil
	}
	out := make([]string, 0, cnt)
	for i := uintptr(0); i < cnt; i++ {
		n, _, _ := procDragQueryFileW.Call(hDrop, i, 0, 0)
		if n == 0 {
			continue
		}
		buf := make([]uint16, n+2)
		_, _, _ = procDragQueryFileW.Call(hDrop, i, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if s := syscall.UTF16ToString(buf); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func fillRoundRect(hdc uintptr, r rect, radius int32, fillCol, borderCol uint32, drawBorder bool) {
	br, _, _ := procCreateSolidBrush.Call(uintptr(fillCol))
	var pen uintptr
	if drawBorder {
		pen, _, _ = procCreatePen.Call(psSolid, 1, uintptr(borderCol))
	} else {
		pen, _, _ = procGetStockObject.Call(nullPen)
	}
	oldBr, _, _ := procSelectObject.Call(hdc, br)
	oldPen, _, _ := procSelectObject.Call(hdc, pen)
	_, _, _ = procRoundRect.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom), uintptr(radius), uintptr(radius))
	_, _, _ = procSelectObject.Call(hdc, oldBr)
	_, _, _ = procSelectObject.Call(hdc, oldPen)
	_, _, _ = procDeleteObject.Call(br)
	if drawBorder {
		_, _, _ = procDeleteObject.Call(pen)
	}
}

func fillCircle(hdc uintptr, cx, cy, rad int32, fillCol uint32) {
	br, _, _ := procCreateSolidBrush.Call(uintptr(fillCol))
	pen, _, _ := procGetStockObject.Call(nullPen)
	oldBr, _, _ := procSelectObject.Call(hdc, br)
	oldPen, _, _ := procSelectObject.Call(hdc, pen)
	_, _, _ = procEllipse.Call(hdc, uintptr(cx-rad), uintptr(cy-rad), uintptr(cx+rad), uintptr(cy+rad))
	_, _, _ = procSelectObject.Call(hdc, oldBr)
	_, _, _ = procSelectObject.Call(hdc, oldPen)
	_, _, _ = procDeleteObject.Call(br)
}

func fillCircleBorder(hdc uintptr, r rect, fillCol, borderCol uint32) {
	br, _, _ := procCreateSolidBrush.Call(uintptr(fillCol))
	pen, _, _ := procCreatePen.Call(psSolid, 1, uintptr(borderCol))
	oldBr, _, _ := procSelectObject.Call(hdc, br)
	oldPen, _, _ := procSelectObject.Call(hdc, pen)
	_, _, _ = procEllipse.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom))
	_, _, _ = procSelectObject.Call(hdc, oldBr)
	_, _, _ = procSelectObject.Call(hdc, oldPen)
	_, _, _ = procDeleteObject.Call(br)
	_, _, _ = procDeleteObject.Call(pen)
}

func measureTextWidth(hwnd, font uintptr, text string) int32 {
	if text == "" {
		return 0
	}
	hdc, _, _ := procGetDC.Call(hwnd)
	if hdc == 0 {
		return int32(len([]rune(text)) * 12)
	}
	defer procReleaseDC.Call(hwnd, hdc)
	oldFont, _, _ := procSelectObject.Call(hdc, font)
	u16 := utf16.Encode([]rune(text))
	var sz winSize
	if len(u16) > 0 {
		_, _, _ = procGetTextExtentPoint32W.Call(hdc, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)), uintptr(unsafe.Pointer(&sz)))
	}
	_, _, _ = procSelectObject.Call(hdc, oldFont)
	return sz.CX
}

func createTooltipWindow(owner, hInst uintptr, maxWidth int32) uintptr {
	tt, _, _ := procCreateWindowExW.Call(
		wsExTopMost,
		uintptr(unsafe.Pointer(utf16Ptr("tooltips_class32"))),
		0,
		wsPopup|ttsAlwaystip|ttsNoPrefix,
		cwUseDefault, cwUseDefault, cwUseDefault, cwUseDefault,
		owner, 0, hInst, 0,
	)
	if tt != 0 {
		_, _, _ = procSendMessageW.Call(tt, ttmSetMaxTipWidth, 0, uintptr(maxWidth))
		_, _, _ = procSendMessageW.Call(tt, ttmSetDelayTime, ttdtInitial, 160)
		_, _, _ = procSendMessageW.Call(tt, ttmSetDelayTime, ttdtAutopop, 25000)
		_, _, _ = procSendMessageW.Call(tt, ttmSetDelayTime, ttdtReshow, 80)
	}
	return tt
}

func addControlTooltip(tt, owner, ctrl uintptr, text string) {
	if tt == 0 || ctrl == 0 || text == "" {
		return
	}
	ti := toolInfoW{
		CbSize:   uint32(unsafe.Sizeof(toolInfoW{})),
		UFlags:   ttfIdIsHwnd | ttfSubclass,
		Hwnd:     owner,
		UId:      ctrl,
		LpszText: utf16Ptr(text),
	}
	_, _, _ = procSendMessageW.Call(tt, ttmAddToolW, 0, uintptr(unsafe.Pointer(&ti)))
}

func drawHLine(hdc uintptr, x1, x2, y int32, col uint32) {
	pen, _, _ := procCreatePen.Call(psSolid, 1, uintptr(col))
	oldPen, _, _ := procSelectObject.Call(hdc, pen)
	_, _, _ = procMoveToEx.Call(hdc, uintptr(x1), uintptr(y), 0)
	_, _, _ = procLineTo.Call(hdc, uintptr(x2), uintptr(y))
	_, _, _ = procSelectObject.Call(hdc, oldPen)
	_, _, _ = procDeleteObject.Call(pen)
}

func drawTextRect(hdc, font uintptr, text string, r rect, col uint32, flags uint32) {
	if text == "" {
		return
	}
	oldFont, _, _ := procSelectObject.Call(hdc, font)
	_, _, _ = procSetBkMode.Call(hdc, transparent)
	_, _, _ = procSetTextColor.Call(hdc, uintptr(col))
	u16 := utf16.Encode([]rune(text))
	if len(u16) > 0 {
		_, _, _ = procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)), uintptr(unsafe.Pointer(&r)), uintptr(flags))
	}
	_, _, _ = procSelectObject.Call(hdc, oldFont)
}
