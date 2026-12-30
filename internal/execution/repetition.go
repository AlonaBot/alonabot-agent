package execution

import (
	"bytes"
	"encoding/json"
	"slices"
)

const (
	warnCycle       = 3
	blockCycle      = 5
	longestCycle    = 4
	failureLimit    = 8
	repeatWarning   = "Do not repeat this call. Change the arguments, try another tool, or answer using the results you already have."
	repeatBlocked   = "Repeated tool call skipped. " + repeatWarning
	summarize       = " Summarize what you completed and what remains. Do not call any more tools."
	limitReached    = "Tool call limit reached." + summarize
	failuresReached = "Too many consecutive failures or skipped repeats." + summarize
)

type invocation struct {
	name, arguments string
	unknown         bool
}
type observation struct {
	invocation
	result, images string
}

// repetition 仅保留足以判定下一次拒绝的完整周期，失败次数按工具独立累计。
type repetition struct {
	recent          []observation
	failures        map[string]int
	unknownFailures int
}

// identify 以展开和钩子改写后的参数比较调用，保留大整数精度和无效参数原文。
func identify(name string, arguments json.RawMessage) invocation {
	decoder := json.NewDecoder(bytes.NewReader(arguments))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return invocation{name: name, arguments: string(arguments)}
	}
	normalized, _ := json.Marshal(value) // 解码得到的 JSON 值均可重新编码。
	return invocation{name: name, arguments: string(normalized)}
}

// cycle 返回连续完整重复指定圈数的最短周期，零表示没有匹配。
func (r *repetition) cycle(rounds int) int {
	for size := 1; size <= longestCycle && size*rounds <= len(r.recent); size++ {
		tail := r.recent[len(r.recent)-size*rounds:]
		if !slices.Equal(tail[size:], tail[:len(tail)-size]) {
			continue
		}
		// 同一个调用的结果交替变化属于轮询。
		if size == 1 || slices.ContainsFunc(tail[1:size], func(o observation) bool { return o.invocation != tail[0].invocation }) {
			return size
		}
	}
	return 0
}

// block 在第五圈开始前判断，拒绝后沿用上圈观察值推进位置，避免拒绝说明打断循环。
func (r *repetition) block(call invocation) bool {
	size := r.cycle(blockCycle - 1)
	if size == 0 {
		return false
	}
	next := r.recent[len(r.recent)-size]
	if next.invocation != call {
		return false
	}
	r.remember(next)
	return true
}

func (r *repetition) remember(entry observation) {
	if len(r.recent) == longestCycle*(blockCycle-1) {
		r.recent = r.recent[1:]
	}
	r.recent = append(r.recent, entry)
}

func (r *repetition) failed(call invocation) bool {
	if call.unknown {
		r.unknownFailures++
		return r.unknownFailures >= failureLimit
	}
	if r.failures == nil {
		r.failures = make(map[string]int)
	}
	r.failures[call.name]++
	return r.failures[call.name] >= failureLimit
}

// observe 只比较模型可见的原始结果，提醒只追加到下一次模型输入。第二个返回值表示需要收尾。
func (r *repetition) observe(call invocation, status, text, images string) (string, bool) {
	switch status {
	case "ok":
		delete(r.failures, call.name)
		r.unknownFailures = 0
	case "repeated":
		if r.failed(call) {
			return failuresReached, true
		}
		return text, false
	case "error":
		if r.failed(call) {
			return text + "\n" + failuresReached, true
		}
	case "skipped":
		return text, false
	}
	r.remember(observation{call, text, images})
	if r.cycle(warnCycle) != 0 {
		return text + "\n" + repeatWarning, false
	}
	return text, false
}
