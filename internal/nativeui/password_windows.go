//go:build windows

package nativeui

import (
	"strings"
	"syscall"
	"unsafe"
)

const (
	esPassword      = 0x0020
	wsCaption       = 0x00C00000
	wsSysMenu       = 0x00080000
	wsDlgFrame      = 0x00400000
	idPwdEdit       = 4001
	idPwdOK         = 1 // IDOK (handles Enter in IsDialogMessageW)
	idPwdCancel     = 2 // IDCANCEL (handles Esc in IsDialogMessageW)
	bsDefPushButton = 0x00000001
)

var (
	procSetFocus      = modUser32.NewProc("SetFocus")
	procGetWindowRect = modUser32.NewProc("GetWindowRect")
)

type pwdDialogState struct {
	owner     uintptr
	dlgHwnd   uintptr
	editHwnd  uintptr
	lblHwnd   uintptr
	okHwnd    uintptr
	canHwnd   uintptr
	res       *uiResources
	accepted  bool
	done      bool
	password  string
}

var activePwdDlg *pwdDialogState
var pwdClassRegistered bool

func pwdWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	st := activePwdDlg
	if st == nil {
		ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
		return ret
	}
	switch msg {
	case wmEraseBkgnd:
		var cr rect
		_, _, _ = procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
		_, _, _ = procFillRect.Call(wParam, uintptr(unsafe.Pointer(&cr)), st.res.brCard)
		return 1

	case wmCtlColorStatic:
		_, _, _ = procSetTextColor.Call(wParam, uintptr(st.res.pal.Text))
		_, _, _ = procSetBkColor.Call(wParam, uintptr(st.res.pal.Card))
		return st.res.brCard

	case wmCtlColorEdit:
		_, _, _ = procSetTextColor.Call(wParam, uintptr(st.res.pal.Text))
		_, _, _ = procSetBkColor.Call(wParam, uintptr(st.res.pal.InputBg))
		return st.res.brInput

	case wmCommand:
		id := loword(wParam)
		if hiword(wParam) == bnClicked {
			if id == idPwdOK {
				st.password = getWindowText(st.editHwnd)
				st.accepted = true
				st.done = true
				_, _, _ = procDestroyWindow.Call(hwnd)
				return 0
			}
			if id == idPwdCancel {
				st.accepted = false
				st.done = true
				_, _, _ = procDestroyWindow.Call(hwnd)
				return 0
			}
		}

	case wmClose:
		st.accepted = false
		st.done = true
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}

// promptPasswordDialog opens a crisp native Win32 modal masked password dialog centered on owner.
func (a *App) promptPasswordDialog(title, prompt string) (string, bool) {
	className := utf16Ptr("RcloneRelayPasswordDlg")
	if !pwdClassRegistered {
		cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
		wc := wndClassExW{
			CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			Style:         csHRedraw | csVRedraw,
			LpfnWndProc:   syscall.NewCallback(pwdWndProc),
			HInstance:     a.hInst,
			HCursor:       cursor,
			LpszClassName: className,
		}
		if atom, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom != 0 {
			pwdClassRegistered = true
		}
	}

	s := a.res.s
	dlgW, dlgH := s(420), s(192)
	var pr rect
	_, _, _ = procGetWindowRect.Call(a.hwnd, uintptr(unsafe.Pointer(&pr)))
	px := pr.Left + ((pr.Right-pr.Left)-dlgW)/2
	py := pr.Top + ((pr.Bottom-pr.Top)-dlgH)/2
	if px < 20 {
		px = 20
	}
	if py < 20 {
		py = 20
	}

	st := &pwdDialogState{
		owner: a.hwnd,
		res:   &a.res,
	}
	activePwdDlg = st
	defer func() {
		activePwdDlg = nil
	}()

	dlg, _, _ := procCreateWindowExW.Call(
		wsExControlPnt,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16Ptr(title))),
		wsPopup|wsCaption|wsSysMenu|wsDlgFrame|wsVisible,
		uintptr(px), uintptr(py), uintptr(dlgW), uintptr(dlgH),
		a.hwnd, 0, a.hInst, 0,
	)
	if dlg == 0 {
		return "", false
	}
	st.dlgHwnd = dlg
	applyDwmTheme(dlg, a.res.pal.Dark, a.res.pal.Card)

	var cr rect
	_, _, _ = procGetClientRect.Call(dlg, uintptr(unsafe.Pointer(&cr)))
	cw := cr.Right - cr.Left
	ch := cr.Bottom - cr.Top
	pad := s(16)

	st.lblHwnd, _, _ = procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(utf16Ptr("STATIC"))), uintptr(unsafe.Pointer(utf16Ptr(prompt))),
		wsChild|wsVisible|ssLeft,
		uintptr(pad), uintptr(pad), uintptr(cw-2*pad), uintptr(s(42)),
		dlg, 0, a.hInst, 0,
	)
	setFont(st.lblHwnd, a.res.fontUI)

	st.editHwnd, _, _ = procCreateWindowExW.Call(
		wsExClientEdge, uintptr(unsafe.Pointer(utf16Ptr("EDIT"))), 0,
		wsChild|wsVisible|wsTabStop|esLeft|esAutoHScroll|esPassword,
		uintptr(pad), uintptr(pad+s(46)), uintptr(cw-2*pad), uintptr(s(28)),
		dlg, idPwdEdit, a.hInst, 0,
	)
	setFont(st.editHwnd, a.res.fontUI)
	setCueBanner(st.editHwnd, "请输入 rclone.conf 密码…")

	btnW, btnH := s(88), s(30)
	btnY := ch - pad - btnH
	st.canHwnd, _, _ = procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(utf16Ptr("BUTTON"))), uintptr(unsafe.Pointer(utf16Ptr("取消"))),
		wsChild|wsVisible|wsTabStop|bsPushButton,
		uintptr(cw-pad-btnW), uintptr(btnY), uintptr(btnW), uintptr(btnH),
		dlg, idPwdCancel, a.hInst, 0,
	)
	setFont(st.canHwnd, a.res.fontUI)

	st.okHwnd, _, _ = procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(utf16Ptr("BUTTON"))), uintptr(unsafe.Pointer(utf16Ptr("确定"))),
		wsChild|wsVisible|wsTabStop|bsDefPushButton,
		uintptr(cw-pad-2*btnW-s(8)), uintptr(btnY), uintptr(btnW), uintptr(btnH),
		dlg, idPwdOK, a.hInst, 0,
	)
	setFont(st.okHwnd, a.res.fontBold)

	enableWin(a.hwnd, false)
	_, _, _ = procSetFocus.Call(st.editHwnd)

	var m winMsg
	for !st.done {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) == 0 {
			// Re-post WM_QUIT so the parent message loop exits cleanly instead of hanging.
			_, _, _ = procPostQuitMessage.Call(m.WParam)
			break
		}
		if int32(ret) < 0 {
			break
		}
		handled, _, _ := procIsDialogMessageW.Call(dlg, uintptr(unsafe.Pointer(&m)))
		if handled == 0 {
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}

	enableWin(a.hwnd, true)
	_, _, _ = procSetFocus.Call(a.hwnd)
	return strings.TrimRight(st.password, "\r\n"), st.accepted
}
