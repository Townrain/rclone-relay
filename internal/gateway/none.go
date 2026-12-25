package gateway

import "context"

// NoneProvider represents direct rclone mode with zero external gateway dependency.
type NoneProvider struct{}

func NewNoneProvider() *NoneProvider { return &NoneProvider{} }

func (n *NoneProvider) Name() string  { return "直连模式" }
func (n *NoneProvider) Type() string  { return "none" }
func (n *NoneProvider) Enabled() bool { return false }

func (n *NoneProvider) Status(_ context.Context) Status {
	return Status{
		Enabled:  false,
		Type:     "none",
		Name:     "直连模式（无网关）",
		Online:   true,
		Detail:   "直接访问 rclone 远端，不依赖 OpenList 或其他本地代理",
		CanStart: false,
	}
}

func (n *NoneProvider) Start(_ context.Context) error {
	return nil
}
