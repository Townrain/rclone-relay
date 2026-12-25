//go:build windows

package nativeui

import (
	"fmt"
	"strings"
	"unsafe"

	"rclone-relay/internal/config"
)

func (a *App) drawOwnerButton(dis *drawItemStruct) {
	variant := a.btnMeta[dis.HwndItem]
	pal := a.res.pal
	pressed := (dis.ItemState & odsSelected) != 0
	disabled := (dis.ItemState & odsDisabled) != 0

	if variant == btnHelp {
		_, _, _ = procFillRect.Call(dis.HDC, uintptr(unsafe.Pointer(&dis.RcItem)), a.res.brCard)
		bg, border, fg := pal.HelpBg, pal.HelpBorder, pal.HelpFg
		if pressed {
			bg, border, fg = pal.Accent, pal.Accent, pal.AccentText
		}
		w := dis.RcItem.Right - dis.RcItem.Left
		h := dis.RcItem.Bottom - dis.RcItem.Top
		d := w
		if h < d {
			d = h
		}
		ox := dis.RcItem.Left + (w-d)/2
		oy := dis.RcItem.Top + (h-d)/2
		circ := rect{Left: ox, Top: oy, Right: ox + d, Bottom: oy + d}
		fillCircleBorder(dis.HDC, circ, bg, border)
		drawTextRect(dis.HDC, a.res.fontSmallBold, "?", circ, fg, dtCenter|dtVCenter|dtSingleLine|dtNoPrefix)
		return
	}

	var bg, border, fg uint32
	drawBorder := true
	radius := a.res.s(8)
	font := a.res.fontUI

	switch variant {
	case btnPrimary:
		bg, fg = pal.Accent, pal.AccentText
		drawBorder = false
		font = a.res.fontBold
		if pressed {
			bg = pal.AccentHover
		}
		if disabled {
			bg, fg = pal.ProgressTrough, pal.TextMuted
		}
	case btnDanger:
		bg, border, fg = pal.DangerSoft, pal.Danger, pal.Danger
		font = a.res.fontBold
		if pressed {
			bg, fg = pal.Danger, pal.AccentText
		}
		if disabled {
			bg, border, fg = pal.BtnBg, pal.CardBorder, pal.TextMuted
		}
	case btnTab:
		tabIdx := int(dis.CtlID - idTabUpload)
		active := tabIdx == a.activeTab
		radius = a.res.s(8)
		if active {
			bg, fg = pal.AccentSoft, pal.Accent
			drawBorder = false
			font = a.res.fontBold
		} else {
			bg, fg = pal.Header, pal.TextMuted
			drawBorder = false
			if pressed {
				bg, fg = pal.BtnPressed, pal.Text
			}
		}
	case btnCompact:
		bg, border, fg = pal.BtnBg, pal.BtnBorder, pal.Text
		radius = a.res.s(6)
		font = a.res.fontSmall
		if pressed {
			bg = pal.BtnPressed
		}
	default: // btnSecondary
		bg, border, fg = pal.BtnBg, pal.BtnBorder, pal.Text
		if pressed {
			bg = pal.BtnPressed
		}
		if disabled {
			fg = pal.TextMuted
		}
	}

	parentBr := a.res.brCard
	if variant == btnTab || variant == btnCompact {
		parentBr = a.res.brHeader
	}
	_, _, _ = procFillRect.Call(dis.HDC, uintptr(unsafe.Pointer(&dis.RcItem)), parentBr)
	fillRoundRect(dis.HDC, dis.RcItem, radius, bg, border, drawBorder)

	if variant == btnTab && int(dis.CtlID-idTabUpload) == a.activeTab {
		bar := rect{
			Left:   dis.RcItem.Left + a.res.s(14),
			Right:  dis.RcItem.Right - a.res.s(14),
			Top:    dis.RcItem.Bottom - a.res.s(3),
			Bottom: dis.RcItem.Bottom - a.res.s(1),
		}
		fillRoundRect(dis.HDC, bar, a.res.s(2), pal.Accent, pal.Accent, false)
	}

	txt := getWindowText(dis.HwndItem)
	drawTextRect(dis.HDC, font, txt, dis.RcItem, fg, dtCenter|dtVCenter|dtSingleLine|dtNoPrefix)
}

func (a *App) paintMain(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	var cr rect
	_, _, _ = procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
	w := cr.Right - cr.Left
	h := cr.Bottom - cr.Top
	if w <= 0 || h <= 0 {
		return
	}

	// Double-buffered offscreen DC to eliminate flicker completely
	memDC, _, _ := procCreateCompatibleDC.Call(hdc)
	bmp, _, _ := procCreateCompatibleBitmap.Call(hdc, uintptr(w), uintptr(h))
	oldBmp, _, _ := procSelectObject.Call(memDC, bmp)
	defer func() {
		_, _, _ = procSelectObject.Call(memDC, oldBmp)
		_, _, _ = procDeleteObject.Call(bmp)
		_, _, _ = procDeleteDC.Call(memDC)
	}()

	pal := a.res.pal
	_, _, _ = procFillRect.Call(memDC, uintptr(unsafe.Pointer(&cr)), a.res.brCanvas)

	// 1. Header bar
	_, _, _ = procFillRect.Call(memDC, uintptr(unsafe.Pointer(&a.rcHeader)), a.res.brHeader)
	drawHLine(memDC, 0, w, a.rcHeader.Bottom-1, pal.CardBorder)

	brandRect := rect{Left: a.res.s(18), Top: a.res.s(8), Right: a.res.s(195), Bottom: a.rcHeader.Bottom - a.res.s(8)}
	drawTextRect(memDC, a.res.fontTitle, "Rclone Relay", brandRect, pal.Text, dtLeft|dtVCenter|dtSingleLine|dtNoPrefix)

	// Gateway status pill indicator in header
	dotCol := pal.Accent
	gwTxt := "直连模式"
	if a.gwStatus.Enabled {
		if a.gwStatus.Online {
			dotCol = pal.Success
			gwTxt = a.gwStatus.Name + " 在线"
		} else {
			dotCol = pal.Warning
			gwTxt = a.gwStatus.Name + " 未启动"
		}
	}
	cy := (a.rcGwStatus.Top + a.rcGwStatus.Bottom) / 2
	fillCircle(memDC, a.rcGwStatus.Left+a.res.s(8), cy, a.res.s(4), dotCol)
	gwTxtRect := rect{Left: a.rcGwStatus.Left + a.res.s(18), Top: a.rcGwStatus.Top, Right: a.rcGwStatus.Right, Bottom: a.rcGwStatus.Bottom}
	drawTextRect(memDC, a.res.fontSmall, gwTxt, gwTxtRect, pal.TextMuted, dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllip)

	// 2. Main workspace elevated card
	fillRoundRect(memDC, a.rcMainCard, a.res.s(12), pal.Card, pal.CardBorder, true)

	// 3. Docked Telemetry card
	fillRoundRect(memDC, a.rcTeleCard, a.res.s(12), pal.Card, pal.CardBorder, true)
	a.paintTelemetryContent(memDC)

	_, _, _ = procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srccopy)
}

func (a *App) paintTelemetryContent(hdc uintptr) {
	pal := a.res.pal
	snap := a.snap
	padX := a.res.s(16)
	top := a.rcTeleCard.Top + a.res.s(10)
	left := a.rcTeleCard.Left + padX
	right := a.rcTeleCard.Right - padX

	// Phase pill badge
	pillBg, pillFg := pal.ProgressTrough, pal.TextMuted
	if snap.Active {
		pillBg, pillFg = pal.AccentSoft, pal.Accent
	} else if snap.Phase == "done" {
		pillBg, pillFg = pal.AccentSoft, pal.Success
	} else if snap.Phase == "failed" {
		pillBg, pillFg = pal.DangerSoft, pal.Danger
	}
	pillRect := rect{Left: left, Top: top, Right: left + a.res.s(86), Bottom: top + a.res.s(22)}
	fillRoundRect(hdc, pillRect, a.res.s(10), pillBg, pillBg, false)
	drawTextRect(hdc, a.res.fontBold, phaseLabel(snap.Phase), pillRect, pillFg, dtCenter|dtVCenter|dtSingleLine|dtNoPrefix)

	// Status message + right-aligned percentage
	pct := snap.Percent
	if pct < 0 {
		pct = 0
	} else if pct > 100 {
		pct = 100
	}
	pctRect := rect{Left: right - a.res.s(76), Top: top, Right: right, Bottom: top + a.res.s(22)}
	drawTextRect(hdc, a.res.fontBold, fmt.Sprintf("%.1f%%", pct), pctRect, pal.Text, dtRight|dtVCenter|dtSingleLine|dtNoPrefix)

	msgText := snap.Message
	if snap.Error != "" {
		msgText = snap.Error
	}
	msgCol := pal.Text
	if snap.Phase == "failed" {
		msgCol = pal.Danger
	}
	msgRect := rect{Left: pillRect.Right + a.res.s(10), Top: top, Right: pctRect.Left - a.res.s(8), Bottom: top + a.res.s(22)}
	drawTextRect(hdc, a.res.fontUI, msgText, msgRect, msgCol, dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllip)

	// Smooth rounded progress bar
	tr := a.rcProgTrack
	fillRoundRect(hdc, tr, a.res.s(6), pal.ProgressTrough, pal.ProgressTrough, false)
	if pct > 0 {
		fw := int32(float64(tr.Right-tr.Left) * pct / 100.0)
		if fw < a.res.s(8) {
			fw = a.res.s(8)
		}
		if tr.Left+fw > tr.Right {
			fw = tr.Right - tr.Left
		}
		fillCol := pal.Accent
		if snap.Phase == "done" {
			fillCol = pal.Success
		} else if snap.Phase == "failed" {
			fillCol = pal.Danger
		}
		fillRect := rect{Left: tr.Left, Top: tr.Top, Right: tr.Left + fw, Bottom: tr.Bottom}
		fillRoundRect(hdc, fillRect, a.res.s(6), fillCol, fillCol, false)
	}

	// Telemetry metrics line
	bytesStr := "-"
	if snap.TotalBytes > 0 {
		bytesStr = fmt.Sprintf("%s / %s", config.FormatBytes(snap.DoneBytes), config.FormatBytes(snap.TotalBytes))
	}
	spdStr := "-"
	if snap.Stalled && snap.Active {
		spdStr = "等待中"
	} else if snap.SpeedBps >= 1024 {
		spdStr = config.FormatBytes(int64(snap.SpeedBps)) + "/s"
	}
	parts := []string{
		"进度: " + bytesStr,
		"速度: " + spdStr,
		"剩余: " + formatETA(snap.EtaSec),
	}
	if snap.SliceTotal > 0 && (snap.Mode == "slice" || snap.Mode == "restore") {
		label := "分片"
		if snap.Phase == "parity" {
			label = "纠删片"
		}
		s := fmt.Sprintf("%s %d/%d", label, snap.SliceIndex, snap.SliceTotal)
		if snap.SkippedSlices > 0 {
			s += fmt.Sprintf("（续传跳过 %d）", snap.SkippedSlices)
		}
		parts = append(parts, s)
	}
	if snap.SHA256 != "" {
		s := snap.SHA256
		if len(s) > 16 {
			s = s[:16] + "…"
		}
		parts = append(parts, "SHA256: "+s)
	} else if snap.MD5 != "" {
		parts = append(parts, "MD5: "+snap.MD5)
	}
	metRect := rect{Left: left, Top: tr.Bottom + a.res.s(5), Right: right, Bottom: tr.Bottom + a.res.s(23)}
	drawTextRect(hdc, a.res.fontSmall, strings.Join(parts, "   ｜   "), metRect, pal.TextMuted, dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllip)
}
