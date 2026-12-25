package engine

import (
	"runtime"
	"testing"
)

func TestProcessIntegrityLevel(t *testing.T) {
	label, rid, isLow := ProcessIntegrityLevel()
	if label == "" {
		t.Fatalf("expected non-empty integrity label")
	}
	if runtime.GOOS == "windows" {
		if label == "Unknown" || rid == 0 {
			t.Fatalf("expected resolved Windows integrity level, got label=%q rid=%d", label, rid)
		}
		if (rid < 0x2000) != isLow {
			t.Fatalf("isLow mismatch: rid=0x%X isLow=%v", rid, isLow)
		}
	} else if isLow {
		t.Fatalf("expected isLow=false on non-Windows")
	}
}
