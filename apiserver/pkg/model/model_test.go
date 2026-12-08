package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatchPermission(t *testing.T) {
	tests := []struct {
		name       string
		ruleRes    string
		ruleAction string
		reqRes     string
		reqAction  string
		expected   bool
	}{
		{"wildcard both", "*", "*", "module", "read", true},
		{"wildcard resource", "*", "read", "module", "read", true},
		{"wildcard action", "module", "*", "module", "delete", true},
		{"exact match", "module", "read", "module", "read", true},
		{"resource mismatch", "module", "read", "project", "read", false},
		{"action mismatch", "module", "read", "module", "delete", false},
		{"both mismatch", "module", "read", "project", "delete", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := MatchPermission(tt.ruleRes, tt.ruleAction, tt.reqRes, tt.reqAction)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestUser_CheckPassword(t *testing.T) {
	u := &User{}
	u.SetPassword("mypassword")
	// Manually trigger hash since GORM hooks don't run in unit tests
	require.NoError(t, u.hashPasswordIfNeeded())

	assert.True(t, u.CheckPassword("mypassword"))
	assert.False(t, u.CheckPassword("wrongpassword"))
}

func TestUser_ToResponse(t *testing.T) {
	u := &User{
		PublicID: "user_0a1b",
		Username: "testuser",
		Email:    "test@example.com",
		Nickname: "Test",
		RoleID:   2,
	}
	u.ID = 1

	resp := u.ToResponse()
	assert.Equal(t, "user_0a1b", resp["id"])
	assert.Equal(t, "testuser", resp["username"])
	assert.Equal(t, "test@example.com", resp["email"])
	// No role loaded: no role reference, and never the numeric key.
	for _, key := range []string{"role", "roleId", "role_id", "module_id", "created_at"} {
		assert.NotContains(t, resp, key)
	}
}

func TestUser_ToResponse_WithRoleAndModule(t *testing.T) {
	role := Role{PublicID: "role_0c0d", Name: "admin"}
	role.ID = 2
	module := Module{PublicID: "module_0e0f", Name: "pay", Path: "/pay"}
	module.ID = 7

	u := &User{PublicID: "user_0a1b", Username: "testuser", RoleID: 2, Role: role, ModuleID: &module.ID, Module: &module}
	u.ID = 1

	resp := u.ToResponse()
	assert.Equal(t, "role_0c0d", resp["roleId"])
	assert.Equal(t, "module_0e0f", resp["moduleId"])
	assert.Equal(t, "role_0c0d", resp["role"].(map[string]interface{})["id"])
	assert.Equal(t, "module_0e0f", resp["module"].(map[string]interface{})["id"])
}
