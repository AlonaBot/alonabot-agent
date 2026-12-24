package openai

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/AlonaBot/AlonaBot/sdk/ai/decide"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

const (
	predicate = "predicate"
	noul      = "noul"
	refusal   = "refusal"
)

const answerCountMismatch = "provider decision answer count mismatch"

// singleUsage 保留转写、重排和决策响应中的可选计数。
type singleUsage struct {
	Input  *int `json:"input_tokens"`
	Output *int `json:"output_tokens"`
}

type decisionAnswer struct {
	Type        string
	Choice      *string
	Score       *float64
	Confidence  *float64
	Probability *float64
	Noul        *float64
}

type systemAnswer struct {
	decisionAnswer
	Legend        map[string]*string
	Probabilities map[string]*float64
}

type namedAnswer struct {
	decisionAnswer
	Name          string
	Probabilities []struct {
		Value       any
		Label       *string
		Probability *float64
	}
}

// Decide 按连接协议提交整组问题，保留上游已报告的用量。
func (c *singleCalls) Decide(ctx context.Context, model, input string, questions map[string]decide.Question) (map[string]decide.Answer, *provider.Usage, error) {
	var usage singleUsage
	var answers map[string]decide.Answer
	var err error
	if c.official {
		answers, err = c.decisions(ctx, model, input, questions, &usage)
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
func (c *singleCalls) systemOne(ctx context.Context, model, input string, questions map[string]decide.Question, usage *singleUsage) (map[string]decide.Answer, error) {
	// 1. 将问题映射到 System One 的三种 criteria 表示。
	fields := make(map[string]any, len(questions))
	for name, q := range questions {
		field := map[string]any{"instructions": q.Instructions, "type": q.Type}
		switch q.Type {
		case decide.QuestionYesNo:
			field["type"] = noul
		case decide.QuestionChoice:
			choices := make(map[string]*string, len(q.Choices))
			for value, description := range q.Choices {
				if description == "" {
					choices[value] = nil
				} else {
					choices[value] = &description
				}
			}
			field["criteria"] = choices
		case decide.QuestionScore:
			field["criteria"] = q.Levels
		}
		fields[name] = field
	}

	// 2. 按问题名核对答案和分值图例。
	request := map[string]any{"model": model, "state": input, "questions": fields}
	result := struct {
		Answers map[string]systemAnswer
		Usage   *singleUsage
	}{Usage: usage}
	if err := c.connection.SingleJSON(ctx, "systemone", request, &result); err != nil {
		return nil, err
	}
	if len(result.Answers) != len(questions) {
		return nil, errors.New(answerCountMismatch)
	}
	answers := make(map[string]decide.Answer, len(questions))
	for name, q := range questions {
		raw, ok := result.Answers[name]
		if !ok {
			return nil, fmt.Errorf("provider omitted answer for %q", name)
		}
		if raw.Legend != nil && raw.Type != refusal {
			if len(raw.Legend) != len(q.Levels) {
				return nil, errors.New("provider score legend length mismatch")
			}
			for i, label := range q.Levels {
				if v := raw.Legend[strconv.Itoa(i)]; v == nil || *v != label {
					return nil, errors.New("provider score legend mismatch")
				}
			}
		}
		answer, err := raw.answer(q, noul, raw.Noul, raw.Probabilities)
		if err != nil {
			return nil, fmt.Errorf("answer for %q: %w", name, err)
		}
		answers[name] = answer
	}
	return answers, nil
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
		return nil, errors.New(answerCountMismatch)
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
		answer, err := raw.answer(q, predicate, raw.Probability, probabilities)
		if err != nil {
			return nil, fmt.Errorf("answer for %q: %w", name, err)
		}
		answers[name] = answer
	}
	return answers, nil
}

// answer 校验类型、必填值与完整的概率键集合，区分缺失和真实的零概率。
func (raw decisionAnswer) answer(q decide.Question, yesNoType string, probability *float64, probabilities map[string]*float64) (decide.Answer, error) {
	if raw.Type == refusal {
		return decide.Answer{Refused: true}, nil
	}
	expected := string(q.Type)
	if q.Type == decide.QuestionYesNo {
		expected = yesNoType
	}
	if raw.Type != expected {
		return decide.Answer{}, errors.New("decision type mismatch")
	}
	if raw.Confidence != nil && !validProbability(raw.Confidence) {
		return decide.Answer{}, errors.New("invalid decision confidence")
	}
	answer := decide.Answer{Type: q.Type}
	switch q.Type {
	case decide.QuestionYesNo:
		if !validProbability(probability) || len(probabilities) != 0 {
			return decide.Answer{}, errors.New("invalid yes/no probability")
		}
		answer.Probability = *probability
		return answer, nil
	case decide.QuestionChoice:
		if raw.Choice == nil || len(probabilities) != len(q.Choices) {
			return decide.Answer{}, errors.New("invalid choice or probability count")
		}
		answer.Choice = *raw.Choice
		if _, ok := q.Choices[answer.Choice]; !ok || !validProbability(probabilities[answer.Choice]) {
			return decide.Answer{}, errors.New("unknown decision choice")
		}
	case decide.QuestionScore:
		if raw.Score == nil || *raw.Score < 0 || *raw.Score > float64(len(q.Levels)-1) || len(probabilities) != len(q.Levels) {
			return decide.Answer{}, errors.New("invalid score or probability count")
		}
		answer.Score = *raw.Score
	default:
		return decide.Answer{}, errors.New("unknown decision answer type")
	}
	var total float64
	answer.Probabilities = make(map[string]float64, len(probabilities))
	for key := range q.Choices {
		if !validProbability(probabilities[key]) || *probabilities[key] > *probabilities[answer.Choice] {
			return decide.Answer{}, errors.New("invalid choice distribution")
		}
		answer.Probabilities[key] = *probabilities[key]
		total += *probabilities[key]
	}
	for i := range q.Levels {
		key := strconv.Itoa(i)
		if !validProbability(probabilities[key]) {
			return decide.Answer{}, errors.New("invalid score distribution")
		}
		answer.Probabilities[key] = *probabilities[key]
		total += *probabilities[key]
	}
	if total == 0 {
		return decide.Answer{}, errors.New("probabilities sum to zero")
	}
	return answer, nil
}

func validProbability(value *float64) bool { return value != nil && *value >= 0 && *value <= 1 }
