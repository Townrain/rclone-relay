//go:build windows && amd64

package nativeui

import (
	"testing"
	"unsafe"
)

func TestWin32ABIStructSizes(t *testing.T) {
	checks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"WNDCLASSEXW", unsafe.Sizeof(wndClassExW{}), 80},
		{"PAINTSTRUCT", unsafe.Sizeof(paintStruct{}), 72},
		{"DRAWITEMSTRUCT", unsafe.Sizeof(drawItemStruct{}), 64},
		{"NMHDR", unsafe.Sizeof(nmhdr{}), 24},
		{"NMLISTVIEW", unsafe.Sizeof(nmListView{}), 64},
		{"LVCOLUMNW", unsafe.Sizeof(lvColumnW{}), 56},
		{"LVITEMW", unsafe.Sizeof(lvItemW{}), 88},
		{"OPENFILENAMEW", unsafe.Sizeof(openFileNameW{}), 152},
		{"TOOLINFOW", unsafe.Sizeof(toolInfoW{}), 72},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s size = %d, want %d", c.name, c.got, c.want)
		}
	}
}
