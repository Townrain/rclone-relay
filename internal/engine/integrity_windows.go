//go:build windows

package engine

import (
	"fmt"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

type tokenMandatoryLabel struct {
	Label syscall.SIDAndAttributes
}

// ProcessIntegrityLevel inspects the current Windows process token Mandatory Integrity Level.
// Returns (label, rid, isLow) where isLow is true whenever RID < SECURITY_MANDATORY_MEDIUM_RID (0x2000).
func ProcessIntegrityLevel() (string, uint32, bool) {
	const tokenIntegrityLevel = 25
	const mediumRID = 0x2000

	tok, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "Unknown", 0, false
	}
	defer tok.Close()

	var needed uint32
	_ = syscall.GetTokenInformation(tok, tokenIntegrityLevel, nil, 0, &needed)
	if needed == 0 {
		return "Unknown", 0, false
	}
	buf := make([]byte, needed)
	if err := syscall.GetTokenInformation(tok, tokenIntegrityLevel, &buf[0], needed, &needed); err != nil {
		return "Unknown", 0, false
	}
	tml := (*tokenMandatoryLabel)(unsafe.Pointer(&buf[0]))
	if tml.Label.Sid == nil {
		return "Unknown", 0, false
	}
	sidStr, err := tml.Label.Sid.String()
	if err != nil {
		return "Unknown", 0, false
	}
	idx := strings.LastIndexByte(sidStr, '-')
	if idx < 0 || idx+1 >= len(sidStr) {
		return sidStr, 0, false
	}
	v, err := strconv.ParseUint(sidStr[idx+1:], 10, 32)
	if err != nil {
		return sidStr, 0, false
	}
	rid := uint32(v)
	var name string
	switch {
	case rid < 0x1000:
		name = "Untrusted"
	case rid < 0x2000:
		name = "Low"
	case rid < 0x3000:
		name = "Medium"
	case rid < 0x4000:
		name = "High"
	default:
		name = fmt.Sprintf("System(0x%X)", rid)
	}
	return name, rid, rid < mediumRID
}
