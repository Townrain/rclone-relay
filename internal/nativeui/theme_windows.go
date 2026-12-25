//go:build windows

package nativeui

type themePalette struct {
	Dark           bool
	Canvas         uint32
	Header         uint32
	Card           uint32
	CardBorder     uint32
	InputBg        uint32
	InputBorder    uint32
	Text           uint32
	TextMuted      uint32
	Accent         uint32
	AccentHover    uint32
	AccentSoft     uint32
	AccentText     uint32
	BtnBg          uint32
	BtnBorder      uint32
	BtnPressed     uint32
	HelpBg         uint32
	HelpBorder     uint32
	HelpFg         uint32
	Danger         uint32
	DangerSoft     uint32
	Success        uint32
	Warning        uint32
	ProgressTrough uint32
	LogBg          uint32
	LogText        uint32
}

func lightPalette() themePalette {
	return themePalette{
		Dark:           false,
		Canvas:         rgb(244, 246, 250),
		Header:         rgb(255, 255, 255),
		Card:           rgb(255, 255, 255),
		CardBorder:     rgb(218, 224, 234),
		InputBg:        rgb(255, 255, 255),
		InputBorder:    rgb(198, 206, 220),
		Text:           rgb(22, 27, 38),
		TextMuted:      rgb(92, 104, 122),
		Accent:         rgb(15, 102, 240),
		AccentHover:    rgb(10, 84, 206),
		AccentSoft:     rgb(233, 242, 255),
		AccentText:     rgb(255, 255, 255),
		BtnBg:          rgb(248, 250, 253),
		BtnBorder:      rgb(206, 214, 226),
		BtnPressed:     rgb(232, 238, 248),
		HelpBg:         rgb(237, 242, 250),
		HelpBorder:     rgb(186, 200, 222),
		HelpFg:         rgb(56, 82, 122),
		Danger:         rgb(215, 48, 56),
		DangerSoft:     rgb(254, 236, 237),
		Success:        rgb(15, 148, 86),
		Warning:        rgb(214, 126, 12),
		ProgressTrough: rgb(228, 234, 243),
		LogBg:          rgb(248, 250, 253),
		LogText:        rgb(38, 46, 62),
	}
}

func darkPalette() themePalette {
	return themePalette{
		Dark:           true,
		Canvas:         rgb(22, 25, 31),
		Header:         rgb(30, 34, 42),
		Card:           rgb(32, 37, 46),
		CardBorder:     rgb(54, 62, 76),
		InputBg:        rgb(24, 28, 35),
		InputBorder:    rgb(66, 76, 92),
		Text:           rgb(238, 242, 248),
		TextMuted:      rgb(152, 164, 182),
		Accent:         rgb(56, 139, 253),
		AccentHover:    rgb(38, 118, 232),
		AccentSoft:     rgb(33, 52, 82),
		AccentText:     rgb(255, 255, 255),
		BtnBg:          rgb(42, 48, 60),
		BtnBorder:      rgb(68, 78, 94),
		BtnPressed:     rgb(54, 62, 78),
		HelpBg:         rgb(44, 53, 69),
		HelpBorder:     rgb(82, 96, 120),
		HelpFg:         rgb(176, 194, 224),
		Danger:         rgb(238, 82, 83),
		DangerSoft:     rgb(72, 32, 36),
		Success:        rgb(46, 204, 113),
		Warning:        rgb(245, 166, 35),
		ProgressTrough: rgb(46, 54, 68),
		LogBg:          rgb(20, 23, 29),
		LogText:        rgb(206, 214, 226),
	}
}

type uiResources struct {
	pal           themePalette
	dpi           int32
	fontUI        uintptr
	fontBold      uintptr
	fontTitle     uintptr
	fontSmall     uintptr
	fontSmallBold uintptr
	fontMono      uintptr
	brCanvas      uintptr
	brHeader      uintptr
	brCard        uintptr
	brInput       uintptr
	brLog         uintptr
}

func (r *uiResources) rebuildFonts(dpi int32) {
	r.freeFonts()
	if dpi < 72 {
		dpi = 96
	}
	r.dpi = dpi
	r.fontUI = createFont("Microsoft YaHei UI", 9, dpi, 400)
	r.fontBold = createFont("Microsoft YaHei UI", 9, dpi, 600)
	r.fontTitle = createFont("Microsoft YaHei UI", 12, dpi, 700)
	r.fontSmall = createFont("Microsoft YaHei UI", 8, dpi, 400)
	r.fontSmallBold = createFont("Microsoft YaHei UI", 8, dpi, 700)
	r.fontMono = createFont("Consolas", 9, dpi, 400)
}

func (r *uiResources) rebuildBrushes(pal themePalette) {
	r.freeBrushes()
	r.pal = pal
	r.brCanvas, _, _ = procCreateSolidBrush.Call(uintptr(pal.Canvas))
	r.brHeader, _, _ = procCreateSolidBrush.Call(uintptr(pal.Header))
	r.brCard, _, _ = procCreateSolidBrush.Call(uintptr(pal.Card))
	r.brInput, _, _ = procCreateSolidBrush.Call(uintptr(pal.InputBg))
	r.brLog, _, _ = procCreateSolidBrush.Call(uintptr(pal.LogBg))
}

func (r *uiResources) freeFonts() {
	for _, f := range []*uintptr{&r.fontUI, &r.fontBold, &r.fontTitle, &r.fontSmall, &r.fontSmallBold, &r.fontMono} {
		if *f != 0 {
			_, _, _ = procDeleteObject.Call(*f)
			*f = 0
		}
	}
}

func (r *uiResources) freeBrushes() {
	for _, b := range []*uintptr{&r.brCanvas, &r.brHeader, &r.brCard, &r.brInput, &r.brLog} {
		if *b != 0 {
			_, _, _ = procDeleteObject.Call(*b)
			*b = 0
		}
	}
}

func (r *uiResources) dispose() {
	r.freeFonts()
	r.freeBrushes()
}

func (r *uiResources) s(px int32) int32 {
	if r.dpi <= 0 {
		return px
	}
	return int32((int64(px)*int64(r.dpi) + 48) / 96)
}
