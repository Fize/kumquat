package model

const (
	RoleAdmin  = "admin"
	RoleMember = "member"
	RoleGuest  = "guest"
)

type Role struct {
	Base
	Name string `json:"name" gorm:"uniqueIndex;not null;size:32"`
}

func (Role) TableName() string {
	return "roles"
}

func (r *Role) ToResponse() map[string]interface{} {
	return map[string]interface{}{
		"id":         r.ID,
		"name":       r.Name,
		"created_at": r.CreatedAt,
		"updated_at": r.UpdatedAt,
	}
}
