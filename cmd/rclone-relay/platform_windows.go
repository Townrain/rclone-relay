//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	kernel32             = syscall.NewLazyDLL("kernel32.dll")
	procMessageBoxW      = user32.NewProc("MessageBoxW")
	procGetConsoleWindow = kernel32.NewProc("GetConsoleWindow")
)

// isGUISubsystem returns true when the binary runs without an attached console
// (e.g. RcloneRelay.exe built with -H=windowsgui), ensuring startup/drop errors
// always display a native dialog instead of disappearing silently.
func isGUISubsystem() bool {
	hwnd, _, _ := procGetConsoleWindow.Call()
	return hwnd == 0
}

func showErrorDialog(title, msg string) {
	tPtr, _ := syscall.UTF16PtrFromString(title)
	mPtr, _ := syscall.UTF16PtrFromString(msg)
	const mbIconError = 0x00000010
	const mbSetForeground = 0x00010000
	_, _, _ = procMessageBoxW.Call(
		0,
		uintptr(unsafe.Pointer(mPtr)),
		uintptr(unsafe.Pointer(tPtr)),
		mbIconError|mbSetForeground,
	)
}
