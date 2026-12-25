package gateway

import (
	"context"
	"fmt"
	"strings"

	"rclone-relay/internal/config"
)

// Status represents a snapshot of a gateway provider's health.
type Status struct {
	Enabled   bool   `json:"enabled"`
	Type      string `json:"type"`
	Name      string `json:"name"`
	Online    bool   `json:"online"`
	Endpoint  string `json:"endpoint,omitempty"`
	LatencyMs int64  `json:"latency_ms,omitempty"`
	Detail    string `json:"detail"`
	CanStart  bool   `json:"can_start"`
}

// Provider decouples any optional local proxy/gateway (such as OpenList or AList) from the transfer engine.
type Provider interface {
	Name() string
	Type() string
	Enabled() bool
	Status(ctx context.Context) Status
	Start(ctx context.Context) error
}

// New creates the configured Gateway Provider.
func New(cfg config.GatewayConfig, baseDir string) (Provider, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Type)) {
	case "", "none":
		return NewNoneProvider(), nil
	case "openlist", "http":
		return NewHTTPProvider(cfg, baseDir), nil
	default:
		return nil, fmt.Errorf("未知网关类型: %q", cfg.Type)
	}
}
