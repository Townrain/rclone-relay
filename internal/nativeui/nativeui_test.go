package nativeui

import "testing"

func TestSizeExprHelpers(t *testing.T) {
	num, unit := splitSizeExpr("7G", "8", "G")
	if num != "7" || unit != "G" {
		t.Fatalf("got %s %s", num, unit)
	}
	num, unit = splitSizeExpr("512m", "8", "G")
	if num != "512" || unit != "M" {
		t.Fatalf("got %s %s", num, unit)
	}
	num, unit = splitSizeExpr("0", "8", "G")
	if num != "0" || unit != "G" {
		t.Fatalf("got %s %s", num, unit)
	}
	if got := joinSizeExpr("3.5", "G"); got != "3.5G" {
		t.Fatalf("joinSizeExpr got %q", got)
	}
	if got := joinSizeExpr("0", "M"); got != "0" {
		t.Fatalf("joinSizeExpr(0) got %q", got)
	}
	if got := formatETA(125); got != "02:05" {
		t.Fatalf("formatETA(125) got %q", got)
	}
}
