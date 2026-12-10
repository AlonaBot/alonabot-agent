package config

import (
	"context"
	"errors"
	"net"
)

// ProviderErrorCategory 按错误链分类独立模型服务的失败，保持分类值稳定。
func ProviderErrorCategory(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	var network net.Error
	if errors.As(err, &network) {
		if network.Timeout() {
			return "timeout"
		}
		return "network_error"
	}
	return "provider_error"
}
