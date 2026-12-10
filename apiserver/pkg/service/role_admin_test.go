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

type roleFixture struct {
	db     *gorm.DB
	roles  *RoleService
	users  *UserService
	admin  context.Context
	member context.Context
	byName map[string]model.Role
	module *model.Module
}

func newRoleFixture(t *testing.T) roleFixture {
	t.Helper()
	db := setupTestDB(t)
	roles := newRoleServiceFromDB(db)
	require.NoError(t, roles.InitRoles())
	byName := map[string]model.Role{}
	var all []model.Role
	require.NoError(t, db.Find(&all).Error)
	for _, r := range all {
		byName[r.Name] = r
	}
	module := createTestModule(t, db, "team", nil, 0)
	admin := createTestUser(t, db, "root", "root@example.com", "secret1", byName[model.RoleAdmin].ID)
	member := createTestUser(t, db, "dev", "dev@example.com", "secret1", byName[model.RoleMember].ID)
	require.NoError(t, db.Model(member).Update("module_id", module.ID).Error)
	return roleFixture{
		db: db, roles: roles, users: newUserServiceFromDB(db), byName: byName, module: module,
		admin:  ContextWithPrincipal(context.Background(), Principal{UserID: admin.ID, RoleID: admin.RoleID, RoleName: model.RoleAdmin, Admin: true}),
		member: ContextWithPrincipal(context.Background(), Principal{UserID: member.ID, RoleID: member.RoleID, RoleName: model.RoleMember, ModulePublicID: module.PublicID}),
	}
}

func TestCustomRoleLifecycle(t *testing.T) {
	f := newRoleFixture(t)
	role, err := f.roles.Create(f.admin, "release-manager", []PermissionInput{
		{Resource: model.ResourceApplication, Action: model.ActionAll, Effect: model.EffectAllow},
		{Resource: model.ResourceCluster, Action: model.ActionRead, Effect: model.EffectAllow},
	})
	require.NoError(t, err)
	assert.False(t, role.Builtin())

	_, err = f.roles.Create(f.admin, "release-manager", nil)
	assertAppErrCode(t, err, apperr.CodeRoleExists)
	_, err = f.roles.Create(f.admin, "Bad Name", nil)
	assertAppErrCode(t, err, apperr.CodeBadRequest)
	_, err = f.roles.Create(f.admin, "x-role", []PermissionInput{{Resource: "secrets", Action: model.ActionRead, Effect: model.EffectAllow}})
	assertAppErrCode(t, err, apperr.CodeBadRequest)

	renamed, err := f.roles.Rename(f.admin, role.PublicID, "releaser")
	require.NoError(t, err)
	assert.Equal(t, "releaser", renamed.Name)

	perms, err := f.roles.SetPermissions(f.admin, role.PublicID, []PermissionInput{{Resource: model.ResourceWorkspace, Action: model.ActionRead, Effect: model.EffectAllow}})
	require.NoError(t, err)
	require.Len(t, perms, 1)
	allowed, err := f.roles.CheckPermission(f.admin, role.ID, model.ResourceApplication, model.ActionWrite)
	require.NoError(t, err)
	assert.False(t, allowed, "replaced permissions must not keep old rows")

	holder := createTestUser(t, f.db, "rel", "rel@example.com", "secret1", role.ID)
	assertAppErrCode(t, f.roles.Delete(f.admin, role.PublicID), apperr.CodeRoleInUse)
	// Deleting a user is a soft delete; the deleted row must not keep the
	// role from being deleted.
	require.NoError(t, f.db.Delete(holder).Error)
	require.NoError(t, f.roles.Delete(f.admin, role.PublicID))
	var orphan model.User
	require.NoError(t, f.db.Unscoped().First(&orphan, holder.ID).Error)
	assert.Equal(t, f.byName[model.RoleGuest].ID, orphan.RoleID)
	_, err = f.roles.GetByPublicID(f.admin, role.PublicID)
	assertAppErrCode(t, err, apperr.CodeRoleNotFound)
}

func TestBuiltinRolesAreProtected(t *testing.T) {
	f := newRoleFixture(t)
	admin, member := f.byName[model.RoleAdmin], f.byName[model.RoleMember]
	_, err := f.roles.Rename(f.admin, member.PublicID, "dev")
	assertAppErrCode(t, err, apperr.CodeRoleBuiltin)
	assertAppErrCode(t, f.roles.Delete(f.admin, member.PublicID), apperr.CodeRoleBuiltin)
	_, err = f.roles.SetPermissions(f.admin, admin.PublicID, nil)
	assertAppErrCode(t, err, apperr.CodeRoleBuiltin)
	// Other builtin roles' permissions can be tuned.
	_, err = f.roles.SetPermissions(f.admin, f.byName[model.RoleGuest].PublicID, []PermissionInput{{Resource: model.ResourceApplication, Action: model.ActionRead, Effect: model.EffectAllow}})
	require.NoError(t, err)
}

func TestNonAdminsCannotGrantMoreThanTheyHave(t *testing.T) {
	f := newRoleFixture(t)
	require.NoError(t, f.db.Create(&model.Permission{RoleID: f.byName[model.RoleMember].ID, Resource: model.ResourceRole, Action: model.ActionWrite, Effect: model.EffectAllow}).Error)

	_, err := f.roles.Create(f.member, "ops", []PermissionInput{{Resource: model.ResourceCluster, Action: model.ActionWrite, Effect: model.EffectAllow}})
	assertAppErrCode(t, err, apperr.CodeEscalation)
	_, err = f.roles.Create(f.member, "everything", []PermissionInput{{Resource: model.ResourceAll, Action: model.ActionAll, Effect: model.EffectAllow}})
	assertAppErrCode(t, err, apperr.CodeEscalation)
	limited, err := f.roles.Create(f.member, "app-reader", []PermissionInput{{Resource: model.ResourceApplication, Action: model.ActionRead, Effect: model.EffectAllow}})
	require.NoError(t, err)
	_, err = f.roles.SetPermissions(f.member, f.byName[model.RoleMember].PublicID, nil)
	assertAppErrCode(t, err, apperr.CodeSelfAction)

	// Assigning a role follows the same rule.
	ops, err := f.roles.Create(f.admin, "ops", []PermissionInput{{Resource: model.ResourceCluster, Action: model.ActionWrite, Effect: model.EffectAllow}})
	require.NoError(t, err)
	_, err = f.users.Create(f.member, UserCreateInput{Username: "op1", Email: "op1@example.com", Password: "secret1", RoleID: ops.PublicID, ModuleID: f.module.PublicID})
	assertAppErrCode(t, err, apperr.CodeEscalation)
	_, err = f.users.Create(f.member, UserCreateInput{Username: "reader", Email: "reader@example.com", Password: "secret1", RoleID: limited.PublicID, ModuleID: f.module.PublicID})
	require.NoError(t, err)
}

func TestResetPasswordAndDisableUsers(t *testing.T) {
	f := newRoleFixture(t)
	auth := newAuthServiceFromDB(f.db)
	gateway := NewResourceGateway(f.db, nil)
	var dev model.User
	require.NoError(t, f.db.Where("username = ?", "dev").First(&dev).Error)

	require.NoError(t, f.users.ResetPassword(f.admin, dev.PublicID, "changed1"))
	_, _, err := auth.Login(context.Background(), "dev", "changed1")
	require.NoError(t, err)

	disabled, err := f.users.SetDisabled(f.admin, dev.PublicID, true)
	require.NoError(t, err)
	assert.True(t, disabled.Disabled)
	_, _, err = auth.Login(context.Background(), "dev", "changed1")
	assertAppErrCode(t, err, apperr.CodeUserDisabled)
	_, err = auth.GetUserByPublicID(context.Background(), dev.PublicID)
	assertAppErrCode(t, err, apperr.CodeUserDisabled)
	_, err = gateway.PrincipalForUser(context.Background(), dev.PublicID)
	assert.ErrorIs(t, err, ErrUserDisabled)

	_, err = f.users.SetDisabled(f.admin, dev.PublicID, false)
	require.NoError(t, err)
	_, err = gateway.PrincipalForUser(context.Background(), dev.PublicID)
	require.NoError(t, err)

	// Nobody acts on their own account here, and the last active admin stays.
	var root model.User
	require.NoError(t, f.db.Where("username = ?", "root").First(&root).Error)
	_, err = f.users.SetDisabled(f.admin, root.PublicID, true)
	assertAppErrCode(t, err, apperr.CodeSelfAction)
	assertAppErrCode(t, f.users.ResetPassword(f.admin, root.PublicID, "whatever"), apperr.CodeSelfAction)
	other := createTestUser(t, f.db, "root2", "root2@example.com", "secret1", f.byName[model.RoleAdmin].ID)
	otherCtx := ContextWithPrincipal(context.Background(), Principal{UserID: other.ID, RoleID: other.RoleID, Admin: true})
	require.NoError(t, f.db.Model(other).Update("disabled", true).Error)
	_, err = f.users.SetDisabled(f.admin, other.PublicID, false)
	require.NoError(t, err)
	_, err = f.users.SetDisabled(otherCtx, root.PublicID, true)
	require.NoError(t, err)
	_, err = f.users.SetDisabled(f.admin, other.PublicID, true)
	assertAppErrCode(t, err, apperr.CodeLastAdmin)

	// A member cannot manage an admin.
	assertAppErrCode(t, f.users.ResetPassword(f.member, other.PublicID, "whatever"), apperr.CodeForbidden)
}
