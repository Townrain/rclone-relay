package engine

import (
	"os"
	"path/filepath"
	"strings"
)

type CleanupReport struct {
	DryRun   bool     `json:"dry_run"`
	Found    []string `json:"found"`
	Removed  []string `json:"removed"`
	Failed   []string `json:"failed"`
	Notes    []string `json:"notes"`
}

// RunCleanup clears local runtime logs, caches, and temp files left on a shared machine.
// It never touches user data or rclone.conf.
func RunCleanup(logDir, cacheDir string, dryRun bool) CleanupReport {
	rep := CleanupReport{
		DryRun: dryRun,
		Notes: []string{
			"不会修改系统注册表、计划任务或 %APPDATA%\\rclone",
			"不会删除 rclone.conf 密钥文件（离开公用机前请自行拔走 U 盘或安全删除便携目录）",
		},
	}

	var targets []string
	collectFiles := func(dir string) {
		if strings.TrimSpace(dir) == "" {
			return
		}
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			targets = append(targets, path)
			return nil
		})
	}
	collectFiles(logDir)
	collectFiles(cacheDir)

	// Current relay temp files in os.TempDir()
	tmpDir := os.TempDir()
	patterns := []string{
		"rclone-relay-*",
	}
	for _, pat := range patterns {
		matches, _ := filepath.Glob(filepath.Join(tmpDir, pat))
		targets = append(targets, matches...)
	}

	rep.Found = targets
	if dryRun {
		return rep
	}
	for _, p := range targets {
		if err := os.RemoveAll(p); err != nil {
			rep.Failed = append(rep.Failed, p+": "+err.Error())
		} else {
			rep.Removed = append(rep.Removed, p)
		}
	}
	return rep
}
