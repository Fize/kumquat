package model

import (
	"time"

	"gorm.io/gorm"
)

// Base carries the internal numeric primary key. ID is a database key only and
// must never be serialized to API clients; entities expose their PublicID.
type Base struct {
	ID        uint           `json:"-" gorm:"primarykey"`
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`
	DeletedAt gorm.DeletedAt `json:"-" gorm:"index"`
}
