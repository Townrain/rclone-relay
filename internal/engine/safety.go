package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// CheckSafeToDelete fails closed on any dangerous local path before allowing local deletion.
func CheckSafeToDelete(targetPath string, protectedDirs ...string) error {
	trimmed := strings.TrimSpace(targetPath)
	if trimmed == "" {
		return errors.New("路径为空，拒绝删除")
	}
	// Reject UNC / network shares (\\server\share)
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`) {
		return fmt.Errorf("UNC/网络共享路径不做自动删除: %s", targetPath)
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return fmt.Errorf("路径无法规范化，拒绝删除: %w", err)
	}
	clean := filepath.Clean(abs)

	// Reject filesystem roots: "C:\", "/"
	vol := filepath.VolumeName(clean)
	if clean == vol+string(os.PathSeparator) || clean == vol || clean == "/" {
		return fmt.Errorf("不允许删除盘符或系统根目录: %s", clean)
	}

	// Reject OS system directories
	sysDirs := systemProtectedDirs()
	for _, sd := range sysDirs {
		if sd == "" {
			continue
		}
		if sameOrInside(clean, sd) {
			return fmt.Errorf("位于系统保护目录内，拒绝删除: %s", clean)
		}
	}

	// Reject user home directory itself
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if samePath(clean, home) {
			return fmt.Errorf("这是用户主目录，拒绝删除: %s", clean)
		}
	}

	// Reject protected application/workspace directories and their parents
	for _, pd := range protectedDirs {
		if strings.TrimSpace(pd) == "" {
			continue
		}
		if pdAbs, err := filepath.Abs(pd); err == nil {
			if sameOrInside(clean, pdAbs) || samePath(clean, filepath.Dir(pdAbs)) {
				return fmt.Errorf("涉及程序或工作目录，拒绝删除: %s", clean)
			}
		}
	}

	// Reject symlinks and Windows junctions/reparse points
	linfo, err := os.Lstat(clean)
	if err == nil {
		if linfo.Mode()&os.ModeSymlink != 0 || isReparsePoint(clean, linfo) {
			return fmt.Errorf("符号链接或目录联接点 (junction) 拒绝自动删除: %s", clean)
		}
	}
	return nil
}

// RemoveLocalGated validates targetPath through CheckSafeToDelete before removing a single local file.
func RemoveLocalGated(targetPath string, protectedDirs ...string) error {
	if err := CheckSafeToDelete(targetPath, protectedDirs...); err != nil {
		return fmt.Errorf("安全闸门拒绝删除本地文件: %w", err)
	}
	linfo, err := os.Lstat(targetPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("安全闸门无法检查本地文件: %w", err)
	}
	if linfo.IsDir() {
		return fmt.Errorf("安全闸门拒绝递归删除目录: %s", targetPath)
	}
	if err := os.Remove(targetPath); err != nil {
		return fmt.Errorf("云端已成功校验，但本地删除失败: %w", err)
	}
	if _, err := os.Stat(targetPath); err == nil {
		return fmt.Errorf("云端已成功校验，但本地文件仍存在（可能被占用）: %s", targetPath)
	}
	return nil
}

func systemProtectedDirs() []string {
	if runtime.GOOS == "windows" {
		return []string{
			os.Getenv("SystemRoot"),
			os.Getenv("ProgramFiles"),
			os.Getenv("ProgramFiles(x86)"),
			os.Getenv("ProgramData"),
		}
	}
	return []string{"/bin", "/sbin", "/usr", "/etc", "/lib", "/System", "/Library", "/Applications"}
}

func samePath(a, b string) bool {
	ca := strings.TrimRight(filepath.Clean(a), `\/`)
	cb := strings.TrimRight(filepath.Clean(b), `\/`)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func sameOrInside(path, parent string) bool {
	cp := strings.TrimRight(filepath.Clean(path), `\/`)
	cb := strings.TrimRight(filepath.Clean(parent), `\/`)
	if samePath(cp, cb) {
		return true
	}
	sep := string(os.PathSeparator)
	if runtime.GOOS == "windows" {
		return strings.HasPrefix(strings.ToLower(cp), strings.ToLower(cb)+sep)
	}
	return strings.HasPrefix(cp, cb+sep)
}
