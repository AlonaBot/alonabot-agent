package compression

import (
	"math"

	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

const (
	estimatedTokenBytes    = 2
	estimatedMessageTokens = 12
	estimatedImageTokens   = 4096
)

// estimateRequest 累计消息、图片与工具定义的基础 token 估算，模型校准由 Estimate 统一应用。
func estimateRequest(request provider.Request) int {
	total := 0
	for _, entry := range request.Messages {
		total += estimateMessage(entry)
	}

	for _, tool := range request.Tools {
		total += estimatedMessageTokens + estimateText(tool.Name) + estimateText(tool.Description) + estimateText(string(tool.InputSchema))
	}
	return total
}

// estimateText 按固定字节比例向上取整估算文本 token。
func estimateText(text string) int {
	return (len(text) + estimatedTokenBytes - 1) / estimatedTokenBytes
}

// estimateMessage 累计单条消息正文、图片、工具调用及结果的基础开销。
func estimateMessage(entry provider.Message) int {
	total := estimatedMessageTokens + estimateText(entry.Content) + len(entry.Images)*estimatedImageTokens
	for _, call := range entry.ToolCalls {
		total += estimatedMessageTokens + estimateText(call.ID) + estimateText(call.Name) + estimateText(string(call.Arguments)) + estimateText(string(call.Replay))
	}
	for _, result := range entry.ToolResults {
		total += estimatedMessageTokens + estimateText(result.ToolCallID) + estimateText(result.Content)
	}
	return total
}

// Estimate 应用当前模型的 EMA 系数估算输入 token，未校准模型使用系数 1。
func (a *Coordinator) Estimate(model *models.Model, request provider.Request) int {
	multiplier := 1.0
	if stored, ok := a.tokenEstimates.Load(model.Name); ok {
		multiplier = stored.(float64)
	}
	return int(math.Ceil(float64(estimateRequest(request)) * multiplier))
}

// Calibrate 将一次实际输入用量并入有界 EMA，后续正常样本可降低异常高估。
func (a *Coordinator) Calibrate(model *models.Model, request provider.Request, usage *provider.Usage) {
	if usage == nil || usage.InputTokens == nil || *usage.InputTokens <= 0 {
		return
	}
	estimate := estimateRequest(request)
	if estimate == 0 {
		return
	}
	ratio := max(minimumCalibration, min(maximumCalibration, float64(*usage.InputTokens)/float64(estimate)))
	// CAS 使并发轮次的每个观测都进入移动平均。
	for {
		previous, _ := a.tokenEstimates.LoadOrStore(model.Name, float64(1))
		multiplier := previous.(float64)*(1-calibrationWeight) + ratio*calibrationWeight
		if a.tokenEstimates.CompareAndSwap(model.Name, previous, multiplier) {
			return
		}
	}
}

const (
	minimumCalibration = 0.5
	maximumCalibration = 4.0
	calibrationWeight  = 0.2
)

// Reset 清空启动代次的运行快照，调用方在组件启动阶段执行。
func (a *Coordinator) Reset() { a.tokenEstimates.Clear() }
