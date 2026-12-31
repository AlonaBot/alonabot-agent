package provider

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"

	"github.com/AlonaBot/AlonaBot/sdk/ai/decide"
)

// probabilityTolerance 允许供应商按有限精度报告概率。
const probabilityTolerance = 1e-6

// DecisionKeys 将选项按字典序排列，评分等级按从零开始的数值顺序排列。
func DecisionKeys(q decide.Question) []string {
	keys := slices.Sorted(maps.Keys(q.Choices))
	for i := range q.Levels {
		keys = append(keys, strconv.Itoa(i))
	}
	return keys
}

// ValidProbability 要求概率存在且在闭区间 [0, 1] 内。
func ValidProbability(value *float64) bool { return value != nil && *value >= 0 && *value <= 1 }

// NormalizeDecision 按已校验的键序求和，原地归一化概率。评分键按从零开始的等级排列，选择题保留调用方选项。
func NormalizeDecision(answer decide.Answer, keys []string) (decide.Answer, error) {
	// 1. 按固定顺序求和，超出容差时保留原始分布。
	var total float64
	for _, key := range keys {
		total += answer.Probabilities[key]
	}
	if math.Abs(total-1) > probabilityTolerance {
		return decide.Answer{}, fmt.Errorf("invalid probability sum %g", total)
	}

	// 2. 以归一化后的等级概率计算期望分数。
	for i, key := range keys {
		probability := answer.Probabilities[key] / total
		answer.Probabilities[key] = probability
		if answer.Type == decide.QuestionScore {
			answer.Score += float64(i) * probability
		}
	}
	return answer, nil
}

// DecisionInput 优先保留结构化输入的原始 JSON，纯文本沿用正文。
func (m Message) DecisionInput() any {
	if m.State != nil {
		return m.State
	}
	return m.Content
}
