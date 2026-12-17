package transport

import (
	"encoding/json"
	"slices"
)

// Capabilities 保留显式 false 和空模态列表，缺失字段交给下一来源补充。
type Capabilities struct {
	ContextWindow    int      `json:"context_window"`
	MaxTokens        int      `json:"max_tokens"`
	InputModalities  []string `json:"input_modalities"`
	ReasoningLevels  []string `json:"reasoning_levels"`  // 可选思考等级，nil 表示该来源未声明。
	ReasoningDefault string   `json:"reasoning_default"` // 默认思考等级，空值表示未声明。
	ToolCall         *bool    `json:"tool_call"`
	StructuredOutput *bool    `json:"structured_output"`
}

// ListedModel 携带已过滤凭据的远端模型标识及其声明的能力。
type ListedModel struct {
	ID string
	Capabilities
}

// ModelEntry 解码各协议模型页中明确给出的容量与能力。
type ModelEntry struct {
	ID, Name, Model string
	Capabilities
	ContextLength int `json:"context_length"`
	InputLimit    int `json:"inputTokenLimit"`
	OutputLimit   int `json:"outputTokenLimit"`
	MaxInput      int `json:"max_input_tokens"`
	MaxOutput     int `json:"max_output_tokens"`
	Architecture  struct {
		Input []string `json:"input_modalities"`
	}
	Top struct {
		Output  int `json:"max_completion_tokens"`
		Context int `json:"context_length"`
	} `json:"top_provider"`
	Parameters []string      `json:"supported_parameters"`
	Features   modelFeatures `json:"capabilities"`
}

type modelFeatures struct {
	Structured struct{ Supported *bool } `json:"structured_outputs"`
	Tools      *bool                     `json:"function_calling"`
}

// UnmarshalJSON 区分能力名称列表与 Anthropic、Mistral 的对象声明。
func (f *modelFeatures) UnmarshalJSON(raw []byte) error {
	if raw[0] == '[' {
		var names []string
		if err := json.Unmarshal(raw, &names); err != nil {
			return err
		}
		if slices.Contains(names, "tools") {
			f.Tools = new(true)
		}
		return nil
	}
	type features modelFeatures
	return json.Unmarshal(raw, (*features)(f))
}

// Listed 将协议字段归一到模型列表；纯 ID 响应保留未知值。
func (e ModelEntry) Listed(id string) ListedModel {
	c := e.Capabilities
	c.ContextWindow = firstLimit(c.ContextWindow, e.InputLimit, e.MaxInput, e.ContextLength, e.Top.Context)
	c.MaxTokens = firstLimit(c.MaxTokens, e.OutputLimit, e.MaxOutput, e.Top.Output)
	if c.InputModalities == nil {
		c.InputModalities = e.Architecture.Input
	}
	if c.StructuredOutput == nil {
		c.StructuredOutput = e.Features.Structured.Supported
	}
	if c.ToolCall == nil {
		c.ToolCall = e.Features.Tools
	}
	if e.Parameters != nil {
		if c.ToolCall == nil {
			c.ToolCall = new(slices.Contains(e.Parameters, "tools"))
		}
		if c.StructuredOutput == nil {
			c.StructuredOutput = new(slices.Contains(e.Parameters, "structured_outputs"))
		}
	}
	return ListedModel{ID: id, Capabilities: c}
}

// firstLimit 取响应中首个有效的令牌上限。
func firstLimit(values ...int) int {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}
