package service

import (
	"context"
	"testing"

	"github.com/fize/kumquat/apiserver/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthService_Login_Success(t *testing.T) {
	db := setupTestDBWithRoles(t)
	createTestUser(t, db, "testuser", "test@test.com", "password123", 1)

	svc := newAuthServiceFromDB(db)
	token, user, err := svc.Login(context.Background(), "testuser", "password123")
	require.NoError(t, err)
	assert.NotEmpty(t, token)
	assert.Equal(t, "testuser", user.Username)
}

func TestInitAdminUserRefusesPreclaimedUsername(t *testing.T) {
	db := setupTestDBWithRoles(t)
	createTestUser(t, db, "bootstrap", "attacker@example.test", "attacker-password", 3)
	err := newAuthServiceFromDB(db).InitAdminUser(context.Background(), "bootstrap", "admin@example.test", "trusted-password")
	require.ErrorContains(t, err, "refusing to promote")
	var user model.User
	require.NoError(t, db.Where("username = ?", "bootstrap").First(&user).Error)
	assert.Equal(t, uint(3), user.RoleID)
	assert.True(t, user.CheckPassword("attacker-password"))
}

func TestAuthService_Login_UserNotFound(t *testing.T) {
	db := setupTestDBWithRoles(t)
	svc := newAuthServiceFromDB(db)

	_, _, err := svc.Login(context.Background(), "nonexistent", "password")
	assertAppErrCode(t, err, 1003) // CodeInvalidPassword
}

func TestAuthService_Login_WrongPassword(t *testing.T) {
	db := setupTestDBWithRoles(t)
	createTestUser(t, db, "testuser", "test@test.com", "password123", 1)

	svc := newAuthServiceFromDB(db)
	_, _, err := svc.Login(context.Background(), "testuser", "wrongpassword")
	assertAppErrCode(t, err, 1003) // CodeInvalidPassword
}

func TestAuthService_ChangePassword_Success(t *testing.T) {
	db := setupTestDBWithRoles(t)
	u := createTestUser(t, db, "testuser", "test@test.com", "oldpass", 1)

	svc := newAuthServiceFromDB(db)
	err := svc.ChangePassword(context.Background(), u.PublicID, "oldpass", "newpass")
	require.NoError(t, err)

	// Verify can login with new password
	_, _, err = svc.Login(context.Background(), "testuser", "newpass")
	require.NoError(t, err)
}

func TestAuthService_ChangePassword_UserNotFound(t *testing.T) {
	db := setupTestDBWithRoles(t)
	svc := newAuthServiceFromDB(db)

	err := svc.ChangePassword(context.Background(), "user_missing", "old", "new")
	assertAppErrCode(t, err, 1001) // CodeUserNotFound
}

func TestAuthService_ChangePassword_WrongOldPassword(t *testing.T) {
	db := setupTestDBWithRoles(t)
	u := createTestUser(t, db, "testuser", "test@test.com", "correctpass", 1)

	svc := newAuthServiceFromDB(db)
	err := svc.ChangePassword(context.Background(), u.PublicID, "wrongpass", "newpass")
	assertAppErrCode(t, err, 1003) // CodeInvalidPassword
}

func TestAuthService_GetUserByPublicID_Success(t *testing.T) {
	db := setupTestDBWithRoles(t)
	u := createTestUser(t, db, "testuser", "test@test.com", "pass", 1)
	require.Regexp(t, `^user_[a-f0-9]+$`, u.PublicID)

	svc := newAuthServiceFromDB(db)
	result, err := svc.GetUserByPublicID(context.Background(), u.PublicID)
	require.NoError(t, err)
	assert.Equal(t, "testuser", result.Username)
}

func TestAuthService_GetUserByPublicID_NotFound(t *testing.T) {
	db := setupTestDBWithRoles(t)
	svc := newAuthServiceFromDB(db)

	_, err := svc.GetUserByPublicID(context.Background(), "user_missing")
	assertAppErrCode(t, err, 1001)
}

// Login responses must expose only public identifiers.
func TestAuthService_UserResponseHasNoNumericIDs(t *testing.T) {
	db := setupTestDBWithRoles(t)
	createTestUser(t, db, "testuser", "test@test.com", "pass", 2)
	svc := newAuthServiceFromDB(db)
	_, user, err := svc.Login(context.Background(), "testuser", "pass")
	require.NoError(t, err)
	resp, err := svc.UserResponse(context.Background(), user)
	require.NoError(t, err)
	assert.Equal(t, user.PublicID, resp["id"])
	assert.Equal(t, user.Role.PublicID, resp["roleId"])
	assert.Regexp(t, `^role_[a-f0-9]+$`, resp["roleId"])
	for _, key := range []string{"role_id", "module_id", "created_at"} {
		assert.NotContains(t, resp, key)
	}
}
