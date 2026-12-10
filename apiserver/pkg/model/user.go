package model

import (
	"strings"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// User references its role and module by internal numeric keys. The API only
// ever exposes PublicID, Role.PublicID and Module.PublicID.
type User struct {
	Base
	PublicID string  `json:"id" gorm:"size:40;not null;uniqueIndex;<-:create"`
	Username string  `json:"username" gorm:"uniqueIndex;not null;size:64"`
	Email    string  `json:"email" gorm:"uniqueIndex;not null;size:128"`
	Password string  `json:"-" gorm:"not null;size:256"`
	Nickname string  `json:"nickname" gorm:"size:64"`
	RoleID   uint    `json:"-" gorm:"not null"`
	Role     Role    `json:"role" gorm:"foreignKey:RoleID"`
	ModuleID *uint   `json:"-" gorm:"index"`
	Module   *Module `json:"module,omitempty" gorm:"foreignKey:ModuleID"`
	// Disabled users cannot sign in, and the tokens they hold stop working.
	Disabled bool `json:"disabled" gorm:"not null;default:false"`
}

func (User) TableName() string {
	return "users"
}

func (u *User) BeforeCreate(tx *gorm.DB) error {
	if u.PublicID == "" {
		u.PublicID = NewPublicID("user")
	}
	return u.hashPasswordIfNeeded()
}

func (u *User) BeforeUpdate(tx *gorm.DB) error {
	return u.hashPasswordIfNeeded()
}

// hashPasswordIfNeeded encrypts the password if plain text, avoiding re-hashing bcrypt hashes on update
func (u *User) hashPasswordIfNeeded() error {
	if u.Password != "" && !strings.HasPrefix(u.Password, "$2a$") {
		hashed, err := bcrypt.GenerateFromPassword([]byte(u.Password), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		u.Password = string(hashed)
	}
	return nil
}

func (u *User) CheckPassword(password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(u.Password), []byte(password)) == nil
}

func (u *User) SetPassword(password string) {
	u.Password = password
}

func (u *User) ToResponse() map[string]interface{} {
	resp := map[string]interface{}{
		"id":        u.PublicID,
		"username":  u.Username,
		"email":     u.Email,
		"nickname":  u.Nickname,
		"disabled":  u.Disabled,
		"createdAt": u.CreatedAt,
		"updatedAt": u.UpdatedAt,
	}
	if u.Role.PublicID != "" {
		resp["roleId"] = u.Role.PublicID
		resp["role"] = u.Role.ToResponse()
	}
	if u.Module != nil && u.Module.PublicID != "" {
		resp["moduleId"] = u.Module.PublicID
		resp["module"] = u.Module.ToResponse()
	}
	return resp
}
