//go:build !windows

package engine

// ProcessIntegrityLevel is a no-op on non-Windows platforms.
func ProcessIntegrityLevel() (string, uint32, bool) {
	return "Normal", 0, false
}
