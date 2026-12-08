package handler

import (
	"testing"

	"github.com/fize/kumquat/apiserver/pkg/model"
	"github.com/fize/kumquat/apiserver/pkg/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// testPrincipal is the production principal middleware backed by db. Route
// tests mount it exactly as main.go does instead of faking role checks.
func testPrincipal(db *gorm.DB) gin.HandlerFunc {
	return NewResourceGatewayController(service.NewResourceGateway(db, nil)).Principal()
}

func adminRolePublicID(t *testing.T, db *gorm.DB) string {
	t.Helper()
	var role model.Role
	require.NoError(t, db.Where("name = ?", model.RoleAdmin).First(&role).Error)
	return role.PublicID
}
