//go:build !windows

package nativeui

import (
	"errors"

	"rclone-relay/internal/config"
)

type LaunchOptions struct {
	BaseDir       string
	Profile       config.Profile
	Version       string
	InitialSource string
}

// Run is only implemented for Windows native Win32 GUI; non-Windows systems use CLI subcommands.
func Run(_ string, _ config.Profile, _ string) error {
	return RunWithOptions(LaunchOptions{})
}

func RunWithOptions(_ LaunchOptions) error {
	return errors.New("当前系统不支持 Windows 原生 GUI，请使用 CLI 子命令（upload / restore / list / remotes / doctor / clean）")
}
