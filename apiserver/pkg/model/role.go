package model

import "gorm.io/gorm"

const (
	RoleAdmin  = "admin"
	RoleMember = "member"
	RoleGuest  = "guest"
)

type Role struct {
	Base
	PublicID string `json:"id" gorm:"size:40;not null;uniqueIndex;<-:create"`
	Name     string `json:"name" gorm:"uniqueIndex;not null;size:32"`
}

// Builtin roles are created by Kumquat: they cannot be renamed or deleted,
// and the admin role's permissions cannot change.
func (r *Role) Builtin() bool {
	return r.Name == RoleAdmin || r.Name == RoleMember || r.Name == RoleGuest
}

func (Role) TableName() string {
	return "roles"
}

func (r *Role) BeforeCreate(tx *gorm.DB) error {
	if r.PublicID == "" {
		r.PublicID = NewPublicID("role")
	}
	return nil
}

func (r *Role) ToResponse() map[string]interface{} {
	return map[string]interface{}{
		"id":        r.PublicID,
		"name":      r.Name,
		"builtin":   r.Builtin(),
		"createdAt": r.CreatedAt,
		"updatedAt": r.UpdatedAt,
	}
}
