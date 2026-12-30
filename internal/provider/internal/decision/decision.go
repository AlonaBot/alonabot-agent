// Package decision 编解码 System One 和 Gemini 的具名问题，并校验三种决策协议的答案。
package decision

import (
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/AlonaBot/AlonaBot/sdk/ai/decide"
)

const (
	noul    = "noul"
	refusal = "refusal"
)

// AnswerCountMismatch 表示上游返回的答案数量与问题数量不符。
const AnswerCountMismatch = "provider decision answer count mismatch"

// Answer 保留上游原始字段，区分缺失值与零值。
type Answer struct {
	Type        string
	Choice      *string
	Score       *float64
	Confidence  *float64
	Probability *float64
	Noul        *float64
}

type objectAnswer struct {
	Answer
	Legend        map[string]*string
	Probabilities map[string]*float64
}

// Questions 按原名编码问题，System One 要求将空选项说明写成 null。
func Questions(questions map[string]decide.Question, nullDescriptions bool) map[string]any {
	fields := make(map[string]any, len(questions))
	for name, q := range questions {
		field := map[string]any{"instructions": q.Instructions, "type": q.Type}
		switch q.Type {
		case decide.QuestionYesNo:
			field["type"] = noul
		case decide.QuestionChoice:
			choices := make(map[string]*string, len(q.Choices))
			for value, description := range q.Choices {
				if nullDescriptions && description == "" {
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

	return fields
}

// Answers 按问题名索引 System One 和 Gemini 返回的答案。
type Answers map[string]objectAnswer

// Parse 核对每个问题的答案和评分图例。
func (rawAnswers Answers) Parse(questions map[string]decide.Question) (map[string]decide.Answer, error) {
	if len(rawAnswers) != len(questions) {
		return nil, errors.New(AnswerCountMismatch)
	}
	answers := make(map[string]decide.Answer, len(questions))
	for name, q := range questions {
		raw, ok := rawAnswers[name]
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
		answer, err := raw.Validate(q, noul, raw.Noul, raw.Probabilities)
		if err != nil {
			return nil, fmt.Errorf("answer for %q: %w", name, err)
		}
		answers[name] = answer
	}
	return answers, nil
}

// Validate 校验类型、必填值与完整的概率键集合，区分缺失和真实的零概率。
func (raw Answer) Validate(q decide.Question, yesNoType string, probability *float64, probabilities map[string]*float64) (decide.Answer, error) {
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
	if math.Abs(total-1) > 1e-6 {
		return decide.Answer{}, fmt.Errorf("invalid probability sum %g", total)
	}

	for key, value := range answer.Probabilities {
		answer.Probabilities[key] = value / total
	}
	for i := range q.Levels {
		answer.Score += float64(i) * answer.Probabilities[strconv.Itoa(i)]
	}
	return answer, nil
}

func validProbability(value *float64) bool { return value != nil && *value >= 0 && *value <= 1 }
