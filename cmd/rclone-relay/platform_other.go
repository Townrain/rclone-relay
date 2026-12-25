//go:build !windows

package main

func isGUISubsystem() bool { return false }

func showErrorDialog(_, _ string) {}
