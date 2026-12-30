package config

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// MigrateModels 在填充默认值前迁移旧配置，拒绝会扩大插件权限的自动迁移。
func MigrateModels(_ context.Context, raw json.RawMessage) (json.RawMessage, error) {
	// 1. 检查旧权限与全局开关，拒绝放宽既有限制。
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	changed := root["max_attempts"] != nil
	if string(root["image_caption_prompt"]) == `""` {
		delete(root, "image_caption_prompt")
		changed = true
	}
	for _, key := range []string{"llm_service_allowed_plugins", "hook_allowed_plugins"} {
		old, ok := root[key]
		if !ok {
			continue
		}
		var allowed []string
		if err := json.Unmarshal(old, &allowed); err != nil {
			return nil, fmt.Errorf("$.%s: %w", key, err)
		}
		if allowed == nil || slices.Contains(allowed, "") {
			return nil, fmt.Errorf("$.%s: expected a list of nonempty plugin IDs", key)
		}
		// 对话开关只控制用户聊天，无法保留旧名单对插件的限制。
		if !slices.Contains(allowed, "*") {
			return nil, fmt.Errorf("$.%s: remove the restricted list explicitly to allow all plugins", key)
		}
		delete(root, key)
		changed = true
	}
	for _, key := range []string{"usage_enabled", "advanced_controls"} {
		if old, ok := root[key]; ok {
			if string(old) != "true" && string(old) != "false" {
				return nil, fmt.Errorf("$.%s: expected a boolean", key)
			}
			delete(root, key)
			changed = true
		}
	}

	// 2. 保留各供应商显式配置的密钥与重试预算。
	if root["providers"] != nil {
		var entries []map[string]map[string]json.RawMessage
		if err := json.Unmarshal(root["providers"], &entries); err != nil {
			return nil, fmt.Errorf("decode providers: %w", err)
		}
		for i, entry := range entries {
			for name, p := range entry {
				if old, ok := p["api_key"]; ok {
					var key string
					if err := json.Unmarshal(old, &key); err != nil {
						return nil, fmt.Errorf("$.providers[%d].%s.api_key: %w", i, name, err)
					}
					if key != "" && p["api_keys"] == nil {
						p["api_keys"] = json.RawMessage(`[{"key":` + string(old) + `}]`)
					}
					delete(p, "api_key")
					changed = true
				}
				if p != nil && p["max_attempts"] == nil && root["max_attempts"] != nil {
					p["max_attempts"] = root["max_attempts"]
				}
			}
		}
		if changed {
			encoded, err := json.Marshal(entries)
			if err != nil {
				return nil, err
			}
			root["providers"] = encoded
		}
	}
	delete(root, "max_attempts")

	// 3. 只在有旧字段时重编码，原样保留当前配置。
	if root["models"] != nil {
		updated, err := migrateModelFields(root)
		if err != nil {
			return nil, err
		}
		changed = changed || updated
	}
	if !changed {
		return raw, nil
	}
	return json.Marshal(root)
}

// migrateModelFields 在全部模型迁移成功后才替换原始模型列表。
func migrateModelFields(root map[string]json.RawMessage) (bool, error) {
	var models []map[string]json.RawMessage
	if err := json.Unmarshal(root["models"], &models); err != nil {
		return false, fmt.Errorf("decode models: %w", err)
	}
	changed := false
	for i, m := range models {
		if old, ok := m["max_tokens"]; ok {
			// 只有旧键的 2048 表示缺省，新键显式填写 2048 仍是手工上限。
			if m["max_output_tokens"] == nil && string(old) != "2048" {
				m["max_output_tokens"] = old
			}
			delete(m, "max_tokens")
			changed = true
		}
		old, ok := m["image_input"]
		if !ok {
			continue
		}
		if m["input_modalities"] == nil {
			switch string(old) {
			case "true":
				m["input_modalities"] = json.RawMessage(`["image"]`)
			case "false": // 仅移除旧键，未声明的输入模态仍可由上游或模型目录补齐。
			default:
				return false, fmt.Errorf("$.models[%d].image_input: expected boolean", i)
			}
		}
		delete(m, "image_input")
		changed = true
	}
	if !changed {
		return false, nil
	}
	encoded, err := json.Marshal(models)
	if err != nil {
		return false, err
	}
	root["models"] = encoded
	return true, nil
}
