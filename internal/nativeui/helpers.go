package nativeui

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var sizeExprRe = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([kmgt]?)`)

// splitSizeExpr splits expressions like "7G", "512M", "20M" into numeric text and unit ("G", "M", "K").
func splitSizeExpr(expr string, defNum string, defUnit string) (string, string) {
	raw := strings.ToLower(strings.TrimSpace(expr))
	if raw == "" || raw == "0" || raw == "off" {
		return "0", defUnit
	}
	m := sizeExprRe.FindStringSubmatch(raw)
	if len(m) != 3 {
		return defNum, defUnit
	}
	u := strings.ToUpper(m[2])
	if u != "G" && u != "M" && u != "K" {
		u = defUnit
	}
	return m[1], u
}

// joinSizeExpr joins a user numeric string and unit into a config byte/bandwidth string.
func joinSizeExpr(numStr, unit string) string {
	s := strings.TrimSpace(numStr)
	if s == "" {
		return "0"
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 {
		return "0"
	}
	return s + strings.ToUpper(strings.TrimSpace(unit))
}

func formatETA(sec float64) string {
	if sec <= 0 || sec > 315360000 {
		return "-"
	}
	if sec >= 86400 {
		return fmt.Sprintf("%.1f 天", sec/86400)
	}
	if sec >= 3600 {
		return fmt.Sprintf("%.1f 小时", sec/3600)
	}
	m := int(sec) / 60
	s := int(sec) % 60
	return fmt.Sprintf("%02d:%02d", m, s)
}

func phaseLabel(phase string) string {
	switch phase {
	case "idle", "":
		return "空闲"
	case "scan":
		return "准备中"
	case "transfer":
		return "直传中"
	case "slice":
		return "分片上传中"
	case "parity":
		return "生成纠删片中"
	case "verify":
		return "校验中"
	case "delete":
		return "清理本地中"
	case "restore":
		return "流式还原中"
	case "heal":
		return "纠删自愈中"
	case "done":
		return "已完成"
	case "failed":
		return "失败"
	case "cancelled":
		return "已取消"
	default:
		return phase
	}
}
