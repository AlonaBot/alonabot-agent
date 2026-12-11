package config

import (
	"context"
	"errors"
	"net"
)

// 独立模型服务的错误分类值由 Agent 返回。
const (
	providerCanceled     = "canceled"
	providerTimeout      = "timeout"
	providerNetworkError = "network_error"
)

// ProviderErrorCategory 按错误链分类独立模型服务的失败，保持分类值稳定。
func ProviderErrorCategory(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return providerCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return providerTimeout
	}
	var network net.Error
	if errors.As(err, &network) {
		if network.Timeout() {
			return providerTimeout
		}
		return providerNetworkError
	}
	return "provider_error"
}
