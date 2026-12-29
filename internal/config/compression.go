package config

import (
	"fmt"

	"github.com/AlonaBot/AlonaBot/sdk/config"
)

// CompressionPolicy 规定本轮历史压缩模式、触发阈值、裁剪条数及可选摘要模型。
type CompressionPolicy struct {
	Mode           string // compressionTruncate 或 compressionSummary
	ModelName      string // 空值沿用本次实际请求的模型（含回退模型）。
	Threshold      int    // 估算输入达到输入预算的该百分比时触发压缩，取值 51～99
	Prompt         string // 追加在默认摘要指令后的保留重点；/compact 的 focus 也追加在这里
	HistoryEntries int    // 裁剪模式或未配置上下文容量时的最近历史条数上限。
}

// Compression 解析当前 Profile 的压缩模式、阈值、历史条数及摘要模型，拒绝无效引用。
func (s *Configuration) Compression(values config.Config) (CompressionPolicy, error) {
	policy := CompressionPolicy{
		Mode:           values.String("compression_mode"),
		Threshold:      int(values.Int("compression_threshold")),
		Prompt:         values.String("compression_prompt"),
		HistoryEntries: int(values.Int("history_entries")),
	}
	if policy.Mode != CompressionTruncate && policy.Mode != CompressionSummary {
		return policy, fmt.Errorf("$.compression_mode: must be truncate or summary")
	}
	if policy.HistoryEntries < 0 {
		return policy, fmt.Errorf("$.history_entries: must be non-negative")
	}
	if policy.Threshold <= CompressionTargetPercent || policy.Threshold >= PercentWhole {
		return policy, fmt.Errorf("$.compression_threshold: must be between %d and %d", CompressionTargetPercent+1, PercentWhole-1)
	}
	if name := values.String("compression_model"); name != "" {
		policy.ModelName = name
		if model := s.model(name); model == nil || model.ModelType != ModelChat {
			return policy, fmt.Errorf("$.compression_model: must name a configured chat model")
		}
	}
	return policy, nil
}

const (
	// CompressionTruncate 选择按完整轮次裁剪历史。
	CompressionTruncate = "truncate"
	// CompressionSummary 选择滚动摘要保留历史要点。
	CompressionSummary = "summary"
	// CompressionTargetPercent 规定压缩后输入预算的目标百分比。
	CompressionTargetPercent = 50
	// PercentWhole 表示完整百分比的分母。
	PercentWhole = 100
)
