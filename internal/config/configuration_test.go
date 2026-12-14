package config

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestMigrateProviderKeys 验证旧密钥和全局预算迁移时保留供应商已有设置。
func TestMigrateProviderKeys(t *testing.T) {
	raw := json.RawMessage(`{"max_attempts":5,"providers":[{"custom":{"api_key":"first"}},{"ollama":{"api_key":"","max_attempts":2}},{"openai":{"api_key":"old","api_keys":[{"key":"new"}]}}]}`)
	migrated, err := MigrateModels(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(migrated, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"providers":[{"custom":{"api_keys":[{"key":"first"}],"max_attempts":5}},{"ollama":{"max_attempts":2}},{"openai":{"api_keys":[{"key":"new"}],"max_attempts":5}}]}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("migrated configuration = %s", migrated)
	}
}
