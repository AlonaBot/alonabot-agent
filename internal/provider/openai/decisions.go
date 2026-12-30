package openai

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/AlonaBot/AlonaBot/sdk/ai/decide"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/decision"
)

const predicate = "predicate"

// singleUsage 保留转写、重排和决策响应中的可选计数。
type singleUsage struct {
	Input  *int `json:"input_tokens"`
	Output *int `json:"output_tokens"`
}

type namedAnswer struct {
	decision.Answer
	Name          string
	Probabilities []struct {
		Value       any
		Label       *string
		Probability *float64
	}
}

// Decide 按连接协议提交整组问题，保留上游已报告的用量。
func (c *singleCalls) Decide(ctx context.Context, model string, input provider.Message, questions map[string]decide.Question) (map[string]decide.Answer, *provider.Usage, error) {
	var usage singleUsage
	var answers map[string]decide.Answer
	var err error
	if c.official {
		if len(input.Images) > 0 {
			return nil, nil, errors.New("image decisions require System One, Gemini or a vision chat model")
		}
		answers, err = c.decisions(ctx, model, input.Content, questions, &usage)
	} else {
		answers, err = c.systemOne(ctx, model, input, questions, &usage)
	}
	return answers, usage.tokens(), err
}

func (usage singleUsage) tokens() *provider.Usage {
	if usage.Input == nil && usage.Output == nil {
		return nil
	}
	return &provider.Usage{InputTokens: usage.Input, OutputTokens: usage.Output}
}

// systemOne 保留问题名，缺少说明的选项在 criteria 里编码为 null。
func (c *singleCalls) systemOne(ctx context.Context, model string, input provider.Message, questions map[string]decide.Question, usage *singleUsage) (map[string]decide.Answer, error) {
	var state any = input.Content
	if input.State != nil {
		state = input.State
	}
	if len(input.Images) > 0 {
		var parts []map[string]any
		for _, b := range input.Blocks() {
			if part := b.Media; part != nil {
				parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": "data:" + part.MediaType + ";base64," + base64.StdEncoding.EncodeToString(part.Bytes)}})
			} else {
				parts = append(parts, map[string]any{"type": "text", "text": b.Text})
			}
		}
		state = parts
	}
	request := map[string]any{"model": model, "state": state, "questions": decision.Questions(questions, true)}
	result := struct {
		Answers decision.Answers
		Usage   *singleUsage
	}{Usage: usage}
	if err := c.connection.SingleJSON(ctx, "systemone", request, &result); err != nil {
		return nil, err
	}
	return result.Answers.Parse(questions)
}

// decisions 固定问题与选项顺序，用发送时的顺序校验响应中的名称。
func (c *singleCalls) decisions(ctx context.Context, model, input string, questions map[string]decide.Question, usage *singleUsage) (map[string]decide.Answer, error) {
	// 1. 按名称生成有序问题数组。
	names := slices.Sorted(maps.Keys(questions))
	fields := make([]map[string]any, 0, len(names))
	for _, name := range names {
		q := questions[name]
		field := map[string]any{"name": name, "instructions": q.Instructions, "type": q.Type}
		switch q.Type {
		case decide.QuestionYesNo:
			field["type"] = predicate
		case decide.QuestionChoice:
			choices := make([]map[string]string, 0, len(q.Choices))
			for _, value := range slices.Sorted(maps.Keys(q.Choices)) {
				choice := map[string]string{"value": value}
				if description := q.Choices[value]; description != "" {
					choice["description"] = description
				}
				choices = append(choices, choice)
			}
			field["choices"] = choices
		case decide.QuestionScore:
			levels := make([]map[string]string, len(q.Levels))
			for i, label := range q.Levels {
				levels[i] = map[string]string{"label": label}
			}
			field["levels"] = levels
		}
		fields = append(fields, field)
	}

	// 2. 先核对问题顺序，再将每个概率数组还原为按键索引的分布。
	request := map[string]any{"model": model, "input": input, "questions": fields}
	result := struct {
		Answers []namedAnswer
		Usage   *singleUsage
	}{Usage: usage}
	if err := c.connection.SingleJSON(ctx, "decisions", request, &result); err != nil {
		return nil, err
	}
	if len(result.Answers) != len(names) {
		return nil, errors.New(decision.AnswerCountMismatch)
	}
	answers := make(map[string]decide.Answer, len(names))
	for i, raw := range result.Answers {
		name := names[i]
		if raw.Name != name {
			return nil, fmt.Errorf("provider decision answer out of order at index %d", i)
		}
		q := questions[name]
		probabilities := make(map[string]*float64, len(raw.Probabilities))
		for _, entry := range raw.Probabilities {
			var key string
			switch value := entry.Value.(type) {
			case string:
				if q.Type != decide.QuestionChoice {
					return nil, errors.New("unexpected choice probability")
				}
				key = value
			case float64:
				index := int(value)
				if q.Type != decide.QuestionScore || float64(index) != value || index < 0 || index >= len(q.Levels) || entry.Label != nil && *entry.Label != q.Levels[index] {
					return nil, errors.New("invalid score level")
				}
				key = strconv.Itoa(index)
			default:
				return nil, errors.New("invalid decision probability key")
			}
			if _, exists := probabilities[key]; exists {
				return nil, errors.New("duplicate decision probability key")
			}
			probabilities[key] = entry.Probability
		}
		answer, err := raw.Validate(q, predicate, raw.Probability, probabilities)
		if err != nil {
			return nil, fmt.Errorf("answer for %q: %w", name, err)
		}
		answers[name] = answer
	}
	return answers, nil
}
