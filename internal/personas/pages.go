package personas

import (
	"errors"
	"net/http"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PagePersonas 管理人格及其配置引用。删除前先清除 Core 引用。
// 更名先提交本地记录，再更新 Core 引用。更新失败时尝试恢复旧记录。
func (a *Store) PagePersonas(r *http.Request) (any, int, error) {
	db, err := gormdb.Open(r.Context())
	if err != nil {
		return nil, 0, err
	}
	db = db.WithContext(r.Context())
	if r.Method == http.MethodGet {
		rows := []Persona{}
		if err := db.Order("name").Find(&rows).Error; err != nil {
			return nil, 0, err
		}
		references, err := a.personaReferences(r.Context())
		if err != nil {
			return nil, 0, err
		}
		type listedPersona struct {
			Persona
			References []PersonaReference `json:"references"`
		}
		listed := []listedPersona{}
		for _, row := range rows {
			refs := references[row.Name]
			if refs == nil {
				refs = []PersonaReference{}
			}
			listed = append(listed, listedPersona{row, refs})
		}
		return struct {
			Personas []listedPersona `json:"personas"`
		}{listed}, http.StatusOK, nil
	}
	var request struct {
		OriginalName string  `json:"original_name,omitempty"`
		Name         string  `json:"name"`
		Prompt       *string `json:"prompt"`
	}
	if r.Method == http.MethodDelete {
		request.Name = r.URL.Query().Get("name")
	} else if err := agenthttpapi.DecodePageRequest(r, &request); err != nil {
		return nil, 0, err
	}
	request.Name = strings.TrimSpace(request.Name)
	request.OriginalName = strings.TrimSpace(request.OriginalName)
	if request.Name == "" {
		return nil, 0, errcode.InvalidArgument.New("name is required")
	}
	if r.Method != http.MethodDelete && request.Prompt == nil {
		return nil, 0, errcode.InvalidArgument.New("prompt is required")
	}
	input := Persona{Name: request.Name}
	if request.Prompt != nil {
		input.Prompt = *request.Prompt
	}
	if r.Method == http.MethodPost {
		if err := createPersona(db, &input); err != nil {
			return nil, 0, err
		}
		return input, http.StatusCreated, nil
	}
	lookupName := input.Name
	if r.Method == http.MethodPut && request.OriginalName != "" {
		lookupName = request.OriginalName
	}
	previous, err := a.ReadPersona(r.Context(), lookupName)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = errcode.NotFound.New("unknown persona")
		}
		return nil, 0, err
	}
	if r.Method == http.MethodDelete {
		// 先原子清空所有 Profile 覆盖、当前有效配置与 Pending 草稿中的引用，再删除人格记录，避免悬挂引用导致重启失败。
		cleared, err := a.replacePersonaReferences(r, input.Name, "")
		if err != nil {
			return nil, 0, err
		}
		if err := db.Delete(&input).Error; err != nil {
			return nil, 0, err
		}
		return struct {
			ClearedProfiles int  `json:"cleared_profiles"`
			UpdatedBase     bool `json:"updated_base"`
		}{len(cleared.UpdatedProfiles), cleared.UpdatedBase}, http.StatusOK, nil
	}
	if lookupName == input.Name {
		updated := db.Model(&Persona{}).Where("name = ?", input.Name).Update("prompt", input.Prompt)
		if updated.Error != nil {
			return nil, 0, updated.Error
		}
		if updated.RowsAffected == 0 {
			return nil, 0, errcode.NotFound.New("unknown persona")
		}
		return input, http.StatusOK, nil
	}
	// 先提交本地更名，再让 Core 更新引用。Core 失败时另开事务尝试恢复旧记录。
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := createPersona(tx, &input); err != nil {
			return err
		}
		return tx.Delete(&Persona{Name: lookupName}).Error
	}); err != nil {
		return nil, 0, err
	}
	if _, err := a.replacePersonaReferences(r, lookupName, input.Name); err != nil {
		_ = db.Transaction(func(tx *gorm.DB) error {
			_ = tx.Delete(&Persona{Name: input.Name}).Error
			return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&previous).Error
		})
		return nil, 0, err
	}
	return input, http.StatusOK, nil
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
