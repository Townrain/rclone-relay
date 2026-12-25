package config

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// RemoteInfo describes one configured section inside rclone.conf (never includes secrets).
type RemoteInfo struct {
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	Underlying string   `json:"underlying,omitempty"`
	Chain      []string `json:"chain"`
}

// ParseRcloneConf reads rclone.conf INI sections and resolves wrapper chains (e.g. chunker -> crypt -> webdav).
func ParseRcloneConf(path string) ([]RemoteInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("无法读取 rclone 配置 (%s): %w", path, err)
	}
	defer f.Close()

	type rawSec struct {
		typ    string
		remote string
	}
	sections := map[string]*rawSec{}
	var order []string
	var cur *rawSec

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			name := strings.TrimSpace(line[1 : len(line)-1])
			if name == "" {
				cur = nil
				continue
			}
			cur = &rawSec{}
			sections[name] = cur
			order = append(order, name)
			continue
		}
		if cur == nil {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:idx]))
		v := strings.TrimSpace(line[idx+1:])
		switch k {
		case "type":
			cur.typ = v
		case "remote":
			cur.remote = v
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}

	resolveChain := func(start string) []string {
		var chain []string
		visited := map[string]bool{}
		name := start
		for name != "" && !visited[name] {
			visited[name] = true
			sec, ok := sections[name]
			if !ok {
				break
			}
			chain = append(chain, fmt.Sprintf("%s(%s)", name, sec.typ))
			if sec.remote == "" {
				break
			}
			colon := strings.IndexByte(sec.remote, ':')
			if colon <= 0 {
				break
			}
			name = sec.remote[:colon]
		}
		return chain
	}

	sort.Strings(order)
	out := make([]RemoteInfo, 0, len(order))
	for _, name := range order {
		sec := sections[name]
		out = append(out, RemoteInfo{
			Name:       name,
			Type:       sec.typ,
			Underlying: sec.remote,
			Chain:      resolveChain(name),
		})
	}
	return out, nil
}

// DiscoverRcloneBinary locates an executable rclone binary cleanly without hardcoded user paths.
func DiscoverRcloneBinary(explicit, baseDir string) string {
	exeName := "rclone"
	if runtime.GOOS == "windows" {
		exeName = "rclone.exe"
	}
	candidates := []string{}
	if strings.TrimSpace(explicit) != "" {
		candidates = append(candidates, ResolveRel(baseDir, explicit))
	}
	if self, err := os.Executable(); err == nil {
		selfDir := filepath.Dir(self)
		candidates = append(candidates, filepath.Join(selfDir, exeName))
		candidates = append(candidates, filepath.Join(filepath.Dir(selfDir), exeName))
	}
	if baseDir != "" {
		candidates = append(candidates,
			filepath.Join(baseDir, exeName),
			filepath.Join(baseDir, "bin", exeName),
		)
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	if p, err := exec.LookPath(exeName); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
			link := filepath.Join(localApp, "Microsoft", "WinGet", "Links", "rclone.exe")
			if info, err := os.Stat(link); err == nil && !info.IsDir() {
				return link
			}
		}
	}
	return ""
}

// DiscoverRcloneConfig finds a portable rclone.conf first, avoiding global %APPDATA% by default on shared hosts.
func DiscoverRcloneConfig(explicit, baseDir string) string {
	candidates := []string{}
	if strings.TrimSpace(explicit) != "" {
		candidates = append(candidates, ResolveRel(baseDir, explicit))
	}
	if envCfg := strings.TrimSpace(os.Getenv("RCLONE_CONFIG")); envCfg != "" {
		candidates = append(candidates, envCfg)
	}
	if self, err := os.Executable(); err == nil {
		selfDir := filepath.Dir(self)
		candidates = append(candidates,
			filepath.Join(selfDir, "rclone.conf"),
			filepath.Join(selfDir, "config", "rclone.conf"),
		)
	}
	if baseDir != "" {
		candidates = append(candidates,
			filepath.Join(baseDir, "rclone.conf"),
			filepath.Join(baseDir, "config", "rclone.conf"),
		)
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

// ResolveRel resolves relative paths against baseDir while keeping absolute paths unchanged.
func ResolveRel(baseDir, p string) string {
	p = strings.TrimSpace(p)
	if p == "" || filepath.IsAbs(p) || baseDir == "" {
		return p
	}
	return filepath.Join(baseDir, p)
}
