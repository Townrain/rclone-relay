package gateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"rclone-relay/internal/config"
)

// HTTPProvider implements Provider for OpenList or any local HTTP/WebDAV gateway.
type HTTPProvider struct {
	cfg     config.GatewayConfig
	baseDir string
}

func NewHTTPProvider(cfg config.GatewayConfig, baseDir string) *HTTPProvider {
	if strings.TrimSpace(cfg.Host) == "" {
		cfg.Host = "127.0.0.1"
	}
	if cfg.Type == "openlist" {
		if cfg.Port <= 0 {
			cfg.Port = 5244
		}
		if cfg.HealthPath == "" {
			cfg.HealthPath = "/ping"
		}
		if cfg.Name == "" {
			cfg.Name = "OpenList"
		}
	} else if cfg.Name == "" {
		cfg.Name = "HTTP 网关"
	}
	if cfg.StartupTimeoutSec <= 0 {
		cfg.StartupTimeoutSec = 15
	}
	return &HTTPProvider{cfg: cfg, baseDir: baseDir}
}

func (p *HTTPProvider) Name() string  { return p.cfg.Name }
func (p *HTTPProvider) Type() string  { return p.cfg.Type }
func (p *HTTPProvider) Enabled() bool { return true }

func (p *HTTPProvider) endpoint() string {
	return net.JoinHostPort(p.cfg.Host, strconv.Itoa(p.cfg.Port))
}

func (p *HTTPProvider) resolvedCommand() (cmdPath string, workDir string) {
	if strings.TrimSpace(p.cfg.StartCommand) == "" {
		return "", ""
	}
	cmdPath = config.ResolveRel(p.baseDir, p.cfg.StartCommand)
	if strings.TrimSpace(p.cfg.WorkDir) != "" {
		workDir = config.ResolveRel(p.baseDir, p.cfg.WorkDir)
	} else if filepath.IsAbs(cmdPath) {
		workDir = filepath.Dir(cmdPath)
	}
	return cmdPath, workDir
}

func (p *HTTPProvider) canStart() bool {
	cmdPath, _ := p.resolvedCommand()
	if cmdPath == "" {
		return false
	}
	if info, err := os.Stat(cmdPath); err == nil && !info.IsDir() {
		return true
	}
	_, err := exec.LookPath(p.cfg.StartCommand)
	return err == nil
}

func (p *HTTPProvider) Status(ctx context.Context) Status {
	ep := p.endpoint()
	st := Status{
		Enabled:  true,
		Type:     p.cfg.Type,
		Name:     p.cfg.Name,
		Endpoint: ep,
		CanStart: p.canStart(),
	}

	start := time.Now()
	dialer := &net.Dialer{Timeout: 800 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "tcp", ep)
	if err != nil {
		st.Online = false
		st.Detail = fmt.Sprintf("未监听 %s", ep)
		return st
	}
	_ = conn.Close()

	if p.cfg.HealthPath != "" {
		healthURL := fmt.Sprintf("http://%s/%s", ep, strings.TrimLeft(p.cfg.HealthPath, "/"))
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
		if reqErr == nil {
			client := &http.Client{Timeout: 1500 * time.Millisecond}
			resp, httpErr := client.Do(req)
			if httpErr != nil {
				st.Online = false
				st.Detail = fmt.Sprintf("端口 %s 已通，但健康检查失败: %v", ep, httpErr)
				return st
			}
			_ = resp.Body.Close()
			if resp.StatusCode >= 500 {
				st.Online = false
				st.Detail = fmt.Sprintf("健康检查异常: HTTP %d", resp.StatusCode)
				return st
			}
		}
	}

	st.Online = true
	st.LatencyMs = time.Since(start).Milliseconds()
	st.Detail = fmt.Sprintf("在线 (%s, %dms)", ep, st.LatencyMs)
	return st
}

func (p *HTTPProvider) Start(ctx context.Context) error {
	if p.Status(ctx).Online {
		return nil
	}
	cmdPath, workDir := p.resolvedCommand()
	if cmdPath == "" {
		return errors.New("当前网关未配置启动命令（start_command），请手动启动网关或 OpenList-Desktop")
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" && (strings.HasSuffix(strings.ToLower(cmdPath), ".bat") || strings.HasSuffix(strings.ToLower(cmdPath), ".cmd")) {
		args := append([]string{"/C", "start", "", "/D", workDir, cmdPath}, p.cfg.StartArgs...)
		cmd = exec.Command("cmd.exe", args...)
	} else {
		cmd = exec.Command(cmdPath, p.cfg.StartArgs...)
		if workDir != "" {
			cmd.Dir = workDir
		}
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动网关失败: %w", err)
	}
	// Reap exited child process asynchronously to avoid zombie processes / handle leaks.
	go func() {
		_ = cmd.Wait()
	}()

	deadline := time.Now().Add(time.Duration(p.cfg.StartupTimeoutSec) * time.Second)
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()

	for {
		if p.Status(ctx).Online {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("已触发启动 %s，但在 %d 秒内尚未就绪 (%s)", p.cfg.Name, p.cfg.StartupTimeoutSec, p.endpoint())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
