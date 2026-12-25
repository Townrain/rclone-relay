package config

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

const (
	KiB int64 = 1024
	MiB int64 = 1024 * KiB
	GiB int64 = 1024 * MiB
	TiB int64 = 1024 * GiB
)

var sizeExprRe = regexp.MustCompile(`(?i)^\s*([0-9]+(?:\.[0-9]+)?)\s*([kmgt]?)i?b?\s*$`)
var bwExprRe = regexp.MustCompile(`(?i)^\s*(?:0|off|[0-9]+(?:\.[0-9]+)?\s*[kmgt]?b?(?::(?:off|[0-9]+(?:\.[0-9]+)?\s*[kmgt]?b?))?)\s*$`)

// ParseByteSize parses human-friendly byte strings such as "0", "512K", "7G", "7.5GB", "1.5GiB".
func ParseByteSize(expr string) (int64, error) {
	s := strings.TrimSpace(expr)
	if s == "" || s == "0" {
		return 0, nil
	}
	m := sizeExprRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("无效的大小表达式: %q（示例: 512M、7G、8GB）", expr)
	}
	num, err := strconv.ParseFloat(m[1], 64)
	if err != nil || math.IsNaN(num) || math.IsInf(num, 0) || num < 0 {
		return 0, fmt.Errorf("无效的数字: %q", expr)
	}
	var mult float64 = 1
	switch strings.ToUpper(m[2]) {
	case "K":
		mult = float64(KiB)
	case "M":
		mult = float64(MiB)
	case "G":
		mult = float64(GiB)
	case "T":
		mult = float64(TiB)
	}
	v := num * mult
	if v > float64(math.MaxInt64/2) {
		return 0, fmt.Errorf("大小超出允许范围: %q", expr)
	}
	return int64(math.Round(v)), nil
}

// FormatBytes formats a byte count into a concise human-readable string.
func FormatBytes(b int64) string {
	if b < 0 {
		return "-"
	}
	f := float64(b)
	switch {
	case b >= TiB:
		return fmt.Sprintf("%.2f TB", f/float64(TiB))
	case b >= GiB:
		return fmt.Sprintf("%.2f GB", f/float64(GiB))
	case b >= MiB:
		return fmt.Sprintf("%.2f MB", f/float64(MiB))
	case b >= KiB:
		return fmt.Sprintf("%.2f KB", f/float64(KiB))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// NormalizeBandwidth validates and normalizes an rclone --bwlimit value.
// Empty, "0", or "off" returns "" (unlimited).
func NormalizeBandwidth(expr string) (string, error) {
	s := strings.TrimSpace(expr)
	if s == "" || s == "0" || strings.EqualFold(s, "off") {
		return "", nil
	}
	if !bwExprRe.MatchString(s) {
		return "", fmt.Errorf("无效的限速格式: %q（示例: 0 表示不限速，或 20M、500K、10M:off）", expr)
	}
	return strings.ReplaceAll(s, " ", ""), nil
}
