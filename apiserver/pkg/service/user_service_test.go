package service

import (
	"context"
	"testing"

	apperr "github.com/fize/kumquat/apiserver/pkg/errors"
	"github.com/fize/kumquat/apiserver/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func rolePublicID(t *testing.T, db *gorm.DB, name string) string {
	t.Helper()
	var role model.Role
	require.NoError(t, db.Where("name = ?", name).First(&role).Error)
	require.Regexp(t, `^role_[a-f0-9]+$`, role.PublicID)
	return role.PublicID
}

func memberCtx(m *model.Module) context.Context {
	return ContextWithPrincipal(context.Background(), Principal{UserID: 999, RoleName: model.RoleMember, ModulePublicID: m.PublicID})
}

func TestUserService_List_Empty(t *testing.T) {
	db := setupTestDBWithRoles(t)
	users, total, err := newUserServiceFromDB(db).List(context.Background(), 1, 10)
	require.NoError(t, err)
	assert.Empty(t, users)
	assert.Equal(t, int64(0), total)
}

func TestUserService_List_ScopedToModuleSubtree(t *testing.T) {
	db := setupTestDBWithRoles(t)
	root := createTestModule(t, db, "pay", nil, 0)
	child := createTestModule(t, db, "risk", &root.ID, 0)
	other := createTestModule(t, db, "logistics", nil, 0)
	for name, m := range map[string]*model.Module{"a": root, "b": child, "c": other} {
		u := createTestUser(t, db, name+"-user", name+"@test.com", "pass123", 2)
		require.NoError(t, db.Model(u).Update("module_id", m.ID).Error)
	}
	svc := newUserServiceFromDB(db)

	all, total, err := svc.List(context.Background(), 1, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)
	assert.Len(t, all, 3)

	scoped, total, err := svc.List(memberCtx(root), 1, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	assert.Len(t, scoped, 2)
}

func TestUserService_Get(t *testing.T) {
	db := setupTestDBWithRoles(t)
	u := createTestUser(t, db, "testuser", "test@test.com", "pass123", 2)
	svc := newUserServiceFromDB(db)

	result, err := svc.Get(context.Background(), u.PublicID)
	require.NoError(t, err)
	assert.Equal(t, "testuser", result.Username)

	_, err = svc.Get(context.Background(), "user_missing")
	assertAppErrCode(t, err, apperr.CodeUserNotFound)
}

func TestUserService_Create_WithPublicIDs(t *testing.T) {
	db := setupTestDBWithRoles(t)
	m := createTestModule(t, db, "pay", nil, 0)
	svc := newUserServiceFromDB(db)

	result, err := svc.Create(context.Background(), UserCreateInput{
		Username: "newuser", Email: "new@test.com", Password: "password", Nickname: "Nick",
		RoleID: rolePublicID(t, db, model.RoleMember), ModuleID: m.PublicID,
	})
	require.NoError(t, err)
	assert.Equal(t, "newuser", result.Username)
	assert.Regexp(t, `^user_[a-f0-9]+$`, result.PublicID)
	assert.Equal(t, model.RoleMember, result.Role.Name)
	require.NotNil(t, result.Module)
	assert.Equal(t, m.PublicID, result.Module.PublicID)
}

func TestUserService_Create_Conflicts(t *testing.T) {
	db := setupTestDBWithRoles(t)
	createTestUser(t, db, "existing", "e@test.com", "pass", 1)
	svc := newUserServiceFromDB(db)
	guest := rolePublicID(t, db, model.RoleGuest)

	_, err := svc.Create(context.Background(), UserCreateInput{Username: "existing", Email: "other@test.com", Password: "pass", RoleID: guest})
	assertAppErrCode(t, err, apperr.CodeUsernameExists)
	_, err = svc.Create(context.Background(), UserCreateInput{Username: "user2", Email: "e@test.com", Password: "pass", RoleID: guest})
	assertAppErrCode(t, err, apperr.CodeEmailExists)
}

func TestUserService_Create_UnknownReferences(t *testing.T) {
	db := setupTestDBWithRoles(t)
	svc := newUserServiceFromDB(db)

	_, err := svc.Create(context.Background(), UserCreateInput{Username: "user", Email: "u@test.com", Password: "pass", RoleID: "role_missing"})
	assertAppErrCode(t, err, apperr.CodeRoleNotFound)
	_, err = svc.Create(context.Background(), UserCreateInput{Username: "user", Email: "u@test.com", Password: "pass", RoleID: rolePublicID(t, db, model.RoleGuest), ModuleID: "module_missing"})
	assertAppErrCode(t, err, apperr.CodeModuleNotFound)
}

func TestUserService_Update_PartialAndClearModule(t *testing.T) {
	db := setupTestDBWithRoles(t)
	m := createTestModule(t, db, "pay", nil, 0)
	u := createTestUser(t, db, "user1", "u@test.com", "pass", 3)
	require.NoError(t, db.Model(u).Update("module_id", m.ID).Error)
	svc := newUserServiceFromDB(db)

	nick := "NewNick"
	result, err := svc.Update(context.Background(), u.PublicID, UserUpdateInput{Nickname: &nick})
	require.NoError(t, err)
	assert.Equal(t, "NewNick", result.Nickname)
	assert.Equal(t, model.RoleGuest, result.Role.Name, "omitted role is unchanged")
	require.NotNil(t, result.Module, "omitted module is unchanged")

	member, clear := rolePublicID(t, db, model.RoleMember), ""
	result, err = svc.Update(context.Background(), u.PublicID, UserUpdateInput{RoleID: &member, ModuleID: &clear})
	require.NoError(t, err)
	assert.Equal(t, model.RoleMember, result.Role.Name)
	assert.Nil(t, result.Module, "empty moduleId clears the assignment")

	bad := "role_missing"
	_, err = svc.Update(context.Background(), u.PublicID, UserUpdateInput{RoleID: &bad})
	assertAppErrCode(t, err, apperr.CodeRoleNotFound)
	_, err = svc.Update(context.Background(), "user_missing", UserUpdateInput{})
	assertAppErrCode(t, err, apperr.CodeUserNotFound)
}

func TestUserService_Delete(t *testing.T) {
	db := setupTestDBWithRoles(t)
	u := createTestUser(t, db, "user1", "u@test.com", "pass", 3)
	svc := newUserServiceFromDB(db)

	require.NoError(t, svc.Delete(context.Background(), u.PublicID))
	_, err := svc.Get(context.Background(), u.PublicID)
	assertAppErrCode(t, err, apperr.CodeUserNotFound)
	assertAppErrCode(t, svc.Delete(context.Background(), "user_missing"), apperr.CodeUserNotFound)
}

// The last-admin guard must follow the role name, not a numeric role ID.
func TestUserService_LastAdminGuard(t *testing.T) {
	db := setupTestDBWithRoles(t)
	adminRole := rolePublicID(t, db, model.RoleAdmin)
	var role model.Role
	require.NoError(t, db.Where("public_id = ?", adminRole).First(&role).Error)
	admin1 := createTestUser(t, db, "admin1", "a1@test.com", "pass", role.ID)
	svc := newUserServiceFromDB(db)

	assertAppErrCode(t, svc.Delete(context.Background(), admin1.PublicID), apperr.CodeLastAdmin)
	guest := rolePublicID(t, db, model.RoleGuest)
	_, err := svc.Update(context.Background(), admin1.PublicID, UserUpdateInput{RoleID: &guest})
	assertAppErrCode(t, err, apperr.CodeLastAdmin)

	createTestUser(t, db, "admin2", "a2@test.com", "pass", role.ID)
	require.NoError(t, svc.Delete(context.Background(), admin1.PublicID))
}

// A scoped principal holding user:write is confined to its module subtree,
// cannot grant admin, and cannot touch admin accounts.
func TestUserService_ScopedPrincipalBoundaries(t *testing.T) {
	db := setupTestDBWithRoles(t)
	root := createTestModule(t, db, "pay", nil, 0)
	child := createTestModule(t, db, "risk", &root.ID, 0)
	other := createTestModule(t, db, "logistics", nil, 0)
	svc := newUserServiceFromDB(db)
	ctx := memberCtx(root)
	member, admin := rolePublicID(t, db, model.RoleMember), rolePublicID(t, db, model.RoleAdmin)

	created, err := svc.Create(ctx, UserCreateInput{Username: "inside", Email: "in@test.com", Password: "pass123", RoleID: member, ModuleID: child.PublicID})
	require.NoError(t, err)

	for name, in := range map[string]UserCreateInput{
		"outside module": {Username: "out", Email: "out@test.com", Password: "pass123", RoleID: member, ModuleID: other.PublicID},
		"no module":      {Username: "none", Email: "none@test.com", Password: "pass123", RoleID: member},
		"grant admin":    {Username: "boss", Email: "boss@test.com", Password: "pass123", RoleID: admin, ModuleID: child.PublicID},
	} {
		_, err := svc.Create(ctx, in)
		assert.ErrorIs(t, err, ErrForbidden, name)
		assertAppErrCode(t, err, apperr.CodeForbidden)
	}

	_, err = svc.Update(ctx, created.PublicID, UserUpdateInput{ModuleID: &other.PublicID})
	assert.ErrorIs(t, err, ErrForbidden)
	_, err = svc.Update(ctx, created.PublicID, UserUpdateInput{RoleID: &admin})
	assert.ErrorIs(t, err, ErrForbidden)

	outsider := createTestUser(t, db, "outsider", "o@test.com", "pass", 2)
	require.NoError(t, db.Model(outsider).Update("module_id", other.ID).Error)
	_, err = svc.Get(ctx, outsider.PublicID)
	assert.ErrorIs(t, err, ErrForbidden)
	assert.ErrorIs(t, svc.Delete(ctx, outsider.PublicID), ErrForbidden)

	var adminRole model.Role
	require.NoError(t, db.Where("name = ?", model.RoleAdmin).First(&adminRole).Error)
	scopedAdmin := createTestUser(t, db, "scoped-admin", "sa@test.com", "pass", adminRole.ID)
	require.NoError(t, db.Model(scopedAdmin).Update("module_id", child.ID).Error)
	assert.ErrorIs(t, svc.Delete(ctx, scopedAdmin.PublicID), ErrForbidden)
}
