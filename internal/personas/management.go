package personas

import (
	"context"
	"errors"
	"fmt"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ListedPersona 附带所有有效的配置引用，未被引用时返回空数组。
type ListedPersona struct {
	Persona
	References []PersonaReference `json:"references"`
}

func listPersonas(ctx context.Context) ([]Persona, error) {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return nil, err
	}
	var rows []Persona
	err = db.WithContext(ctx).Order("name").Find(&rows).Error
	return rows, err
}

// List 按名称返回人格及其在 Core 中的有效引用。
func (a *Store) List(ctx context.Context) ([]ListedPersona, error) {
	rows, err := listPersonas(ctx)
	if err != nil {
		return nil, err
	}
	references, err := a.personaReferences(ctx)
	if err != nil {
		return nil, err
	}
	listed := make([]ListedPersona, 0, len(rows))
	for _, row := range rows {
		refs := references[row.Name]
		if refs == nil {
			refs = []PersonaReference{}
		}
		listed = append(listed, ListedPersona{row, refs})
	}
	return listed, nil
}

// Create 仅新建，重名时保留原提示词。
func (*Store) Create(ctx context.Context, input Persona) error {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return err
	}
	return createPersona(db.WithContext(ctx), &input)
}

// UpdatePrompt 允许将提示词更新为空字符串。
func (*Store) UpdatePrompt(ctx context.Context, input Persona) error {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return err
	}
	return checkMutation(db.WithContext(ctx).Model(&input).Update("prompt", input.Prompt))
}

// Delete 只移除人格记录，保留配置引用。
func (*Store) Delete(ctx context.Context, name string) error {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return err
	}
	return checkMutation(db.WithContext(ctx).Delete(&Persona{Name: name}))
}

// checkMutation 将未匹配任何记录的管理操作映射为人格不存在。
func checkMutation(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errcode.NotFound.New("unknown persona")
	}
	return nil
}

// Rename 先提交本地更名，再用当前请求的授权更新 Core 引用。
func (a *Store) Rename(ctx context.Context, oldName string, input Persona, grant string) error {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return err
	}
	return renamePersona(db.WithContext(ctx), oldName, input, func() error {
		return a.replacePersonaReferences(ctx, grant, oldName, input.Name)
	})
}

// renamePersona 在本地提交后调用一次引用更新，避免在数据库事务内等待 Core。
func renamePersona(db *gorm.DB, oldName string, input Persona, updateReferences func() error) error {
	// 1. 在同一事务内读取原记录并更名，目标重名时保持原记录。
	previous := Persona{Name: oldName}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Take(&previous).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errcode.NotFound.New("unknown persona")
			}
			return err
		}
		if err := createPersona(tx, &input); err != nil {
			return err
		}
		return tx.Delete(&previous).Error
	}); err != nil {
		return err
	}

	// 2. 引用更新失败时恢复原始提示词，回滚失败保留两个原因。
	if err := updateReferences(); err != nil {
		rollbackErr := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Delete(&input).Error; err != nil {
				return err
			}
			return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&previous).Error
		})
		if rollbackErr != nil {
			return errors.Join(err, fmt.Errorf("restore persona %q: %w", oldName, rollbackErr))
		}
		return err
	}
	return nil
}

// createPersona 新建和重命名共用唯一键冲突语义，重名时保留已有提示词。
func createPersona(db *gorm.DB, persona *Persona) error {
	created := db.Clauses(clause.OnConflict{DoNothing: true}).Create(persona)
	if created.Error != nil {
		return created.Error
	}
	if created.RowsAffected == 0 {
		return errcode.AlreadyExists.New("duplicate persona name")
	}
	return nil
}
