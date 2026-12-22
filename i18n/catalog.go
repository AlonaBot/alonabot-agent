// Package i18n 为显式指定语言的模型选项提供组件文案。
package i18n

import (
	_ "embed"
	"fmt"
	"sync"

	"github.com/AlonaBot/AlonaBot/contracts/i18n"
)

//go:embed en-US.json
var english []byte

//go:embed zh-CN.json
var chinese []byte

// Catalog 仅在首次按查询语言取词时解析组件文案，后续查询共享只读目录。
var Catalog = sync.OnceValues(func() (*i18n.Catalog, error) {
	catalog, problems := i18n.Parse(map[string][]byte{"en-US.json": english, "zh-CN.json": chinese})
	if len(problems) > 0 {
		return nil, fmt.Errorf("parse component translations: %v", problems)
	}
	return catalog, nil
})
