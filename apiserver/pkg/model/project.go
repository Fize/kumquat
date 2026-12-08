package model

import (
	"database/sql/driver"
	"encoding/json"

	"gorm.io/gorm"
)

type JSONConfig map[string]interface{}

func (j JSONConfig) Value() (driver.Value, error) {
	if j == nil {
		return nil, nil
	}
	data, err := json.Marshal(j)
	if err != nil {
		return nil, err
	}
	return string(data), nil
}

func (j *JSONConfig) Scan(value interface{}) error {
	if value == nil {
		*j = nil
		return nil
	}
	var data []byte
	switch v := value.(type) {
	case []byte:
		data = v
	case string:
		data = []byte(v)
	default:
		return nil
	}
	return json.Unmarshal(data, j)
}

type Project struct {
	Base
	PublicID string     `json:"id" gorm:"size:40;not null;uniqueIndex;<-:create"`
	Name     string     `json:"name" gorm:"not null;size:128"`
	ModuleID uint       `json:"-" gorm:"not null;index"`
	Module   Module     `json:"module" gorm:"foreignKey:ModuleID"`
	Config   JSONConfig `json:"config,omitempty" gorm:"type:text"`
}

func (p *Project) BeforeCreate(tx *gorm.DB) error {
	if p.PublicID == "" {
		p.PublicID = NewPublicID("project")
	}
	return nil
}

func (Project) TableName() string {
	return "projects"
}

func (p *Project) ToResponse() map[string]interface{} {
	resp := map[string]interface{}{
		"id":        p.PublicID,
		"name":      p.Name,
		"moduleId":  p.Module.PublicID,
		"createdAt": p.CreatedAt,
		"updatedAt": p.UpdatedAt,
	}
	if p.Module.PublicID != "" {
		resp["module"] = p.Module.ToResponse()
	}
	if p.Config != nil {
		resp["config"] = p.Config
	}
	return resp
}
