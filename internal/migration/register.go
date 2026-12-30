package migration

import (
	"context"
	"embed"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"gorm.io/gorm"
)

//go:embed sql/*.sql
var scripts embed.FS

var scriptName = regexp.MustCompile(`^([0-9]+)_[a-z][a-z0-9_]*\.sql$`)

// Register 登记配置迁移和数据库升级。脚本命名无效、版本重复或内容为空时 panic。
func Register(p *sdk.Plugin) {
	p.OnConfigLoad(config.MigrateModels)
	gormdb.Migrations(p, migrations())
}

// migrations 按数值排列版本，文件名的补零位数不影响已发布的账本 ID。
func migrations() []gormdb.Migration {
	// 1. 校验内嵌脚本并保留每个版本对应的文件名。
	files, err := scripts.ReadDir("sql")
	if err != nil {
		panic(err)
	}
	names := make(map[uint32]string, len(files))
	for _, file := range files {
		name := file.Name()
		match := scriptName.FindStringSubmatch(name)
		if file.IsDir() || match == nil {
			panic(fmt.Errorf("invalid migration filename %q", name))
		}
		version, err := strconv.ParseUint(match[1], 10, 32)
		if err != nil {
			panic(fmt.Errorf("parse migration ID in %q: %w", name, err))
		}
		if version == 0 {
			panic(fmt.Errorf("invalid migration ID in %q", name))
		}
		id := uint32(version)
		if previous, exists := names[id]; exists {
			panic(fmt.Errorf("duplicate migration ID %d in %q and %q", id, previous, name))
		}
		names[id] = name
	}

	// 2. 每个脚本在 SDK 提供的对应版本事务内整份执行。
	steps := make([]gormdb.Migration, 0, len(names))
	for _, id := range slices.Sorted(maps.Keys(names)) {
		name := names[id]
		content, err := scripts.ReadFile("sql/" + name)
		if err != nil {
			panic(err)
		}
		script := strings.TrimSpace(string(content))
		if script == "" {
			panic(fmt.Errorf("empty migration script %q", name))
		}
		steps = append(steps, gormdb.Migration{ID: id, Up: func(ctx context.Context, tx *gorm.DB) error {
			if err := apply(tx.WithContext(ctx), id, script); err != nil {
				return fmt.Errorf("execute %s: %w", name, err)
			}
			return nil
		}})
	}
	return steps
}
