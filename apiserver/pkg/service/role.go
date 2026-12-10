package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/fize/go-ext/log"
	apperr "github.com/fize/kumquat/apiserver/pkg/errors"
	"github.com/fize/kumquat/apiserver/pkg/model"
	"github.com/fize/kumquat/apiserver/pkg/repository"
	"gorm.io/gorm"
)

type RoleService struct {
	repo repository.RoleRepository
	db   *gorm.DB
}

func NewRoleService(repo repository.RoleRepository, db *gorm.DB) *RoleService {
	return &RoleService{repo: repo, db: db}
}

func (s *RoleService) List(ctx context.Context) ([]model.Role, error) {
	roles, err := s.repo.List(ctx)
	if err != nil {
		log.ErrorContext(ctx, "list roles failed", "err", err)
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	return roles, nil
}

func (s *RoleService) GetByID(ctx context.Context, id uint) (*model.Role, error) {
	role, err := s.repo.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperr.New(apperr.CodeRoleNotFound, "")
		}
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	return role, nil
}

// GetByPublicID resolves a role by its public ID.
func (s *RoleService) GetByPublicID(ctx context.Context, id string) (*model.Role, error) {
	var role model.Role
	if err := s.db.WithContext(ctx).Where("public_id = ?", id).First(&role).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperr.New(apperr.CodeRoleNotFound, "")
		}
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	return &role, nil
}

func (s *RoleService) GetPermissions(ctx context.Context, roleID uint) ([]model.Permission, error) {
	_, err := s.repo.GetByID(ctx, roleID)
	if err != nil {
		log.WarnContext(ctx, "get permissions failed: role not found", "role_id", roleID)
		return nil, err
	}

	perms, err := s.repo.GetPermissionsByRoleID(ctx, roleID)
	if err != nil {
		log.ErrorContext(ctx, "get permissions failed: db error", "err", err, "role_id", roleID)
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	return perms, nil
}

func (s *RoleService) InitRoles() error {
	ctx := context.Background()

	return repository.WithTransaction(s.db, ctx, func(tx *gorm.DB) error {
		for _, roleName := range []string{model.RoleAdmin, model.RoleMember, model.RoleGuest} {
			permissions := model.PredefinedPermissions[roleName]
			var role model.Role
			if err := tx.Where("name = ?", roleName).First(&role).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					role = model.Role{Name: roleName}
					if err := tx.Create(&role).Error; err != nil {
						log.Error("init roles failed: create role error", "err", err, "role", roleName)
						return err
					}
					log.Info("role created", "role_id", role.ID, "role", roleName)
				} else {
					log.Error("init roles failed: query role error", "err", err, "role", roleName)
					return err
				}
			}

			// Only write predefined permissions when role has no permission records
			var count int64
			if err := tx.Model(&model.Permission{}).Where("role_id = ?", role.ID).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				for _, p := range permissions {
					perm := model.Permission{
						RoleID:   role.ID,
						Resource: p.Resource,
						Action:   p.Action,
						Effect:   p.Effect,
					}
					if err := tx.Create(&perm).Error; err != nil {
						log.Error("init permissions failed", "err", err, "role", roleName, "resource", p.Resource, "action", p.Action)
						return err
					}
				}
				log.Info("role permissions initialized", "role", roleName, "count", len(permissions))
			}
		}
		return nil
	})
}

// CheckPermission evaluates role permissions where explicit Deny takes priority over Allow
func (s *RoleService) CheckPermission(ctx context.Context, roleID uint, resource, action string) (bool, error) {
	perms, err := s.repo.GetPermissionsByRoleID(ctx, roleID)
	if err != nil {
		log.ErrorContext(ctx, "check permission failed: db error", "err", err, "role_id", roleID)
		return false, apperr.WrapCode(apperr.CodeInternal, err)
	}

	return permitted(perms, resource, action), nil
}

// PermissionInput is one row of a role's permission table.
type PermissionInput struct {
	Resource string `json:"resource" binding:"required"`
	Action   string `json:"action" binding:"required"`
	Effect   string `json:"effect" binding:"required"`
}

// grantableResources and grantableActions are what a permission row may name
// besides the "*" wildcard.
var (
	grantableResources = []string{model.ResourceModule, model.ResourceProject, model.ResourceUser, model.ResourceRole, model.ResourceCluster, model.ResourceAddon, model.ResourceApplication, model.ResourceWorkspace}
	grantableActions   = []string{model.ActionRead, model.ActionWrite}
	roleNamePattern    = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)
)

// permitted evaluates a permission table: an explicit deny wins over allows.
func permitted(perms []model.Permission, resource, action string) bool {
	allowed := false
	for _, p := range perms {
		if model.MatchPermission(p.Resource, p.Action, resource, action) {
			if p.Effect == model.EffectDeny {
				return false
			}
			allowed = true
		}
	}
	return allowed
}

func validatePermissions(in []PermissionInput) ([]model.Permission, error) {
	out := make([]model.Permission, 0, len(in))
	seen := map[string]bool{}
	for _, p := range in {
		if p.Resource != model.ResourceAll && !slices.Contains(grantableResources, p.Resource) {
			return nil, apperr.New(apperr.CodeBadRequest, fmt.Sprintf("unknown resource %q", p.Resource))
		}
		if p.Action != model.ActionAll && !slices.Contains(grantableActions, p.Action) {
			return nil, apperr.New(apperr.CodeBadRequest, fmt.Sprintf("unknown action %q", p.Action))
		}
		if p.Effect != model.EffectAllow && p.Effect != model.EffectDeny {
			return nil, apperr.New(apperr.CodeBadRequest, fmt.Sprintf("effect must be allow or deny, not %q", p.Effect))
		}
		key := p.Resource + "/" + p.Action + "/" + p.Effect
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, model.Permission{Resource: p.Resource, Action: p.Action, Effect: p.Effect})
	}
	return out, nil
}

// guardGrant refuses to let a non-admin hand out anything they cannot do
// themselves: every resource and action the table allows must be allowed to
// the granter too.
func guardGrant(ctx context.Context, db *gorm.DB, granter Principal, perms []model.Permission) error {
	if granter.Admin {
		return nil
	}
	var own []model.Permission
	if err := db.WithContext(ctx).Where("role_id = ?", granter.RoleID).Find(&own).Error; err != nil {
		return apperr.WrapCode(apperr.CodeInternal, err)
	}
	for _, resource := range grantableResources {
		for _, action := range grantableActions {
			if permitted(perms, resource, action) && !permitted(own, resource, action) {
				return apperr.New(apperr.CodeEscalation, fmt.Sprintf("you cannot grant %s:%s", resource, action))
			}
		}
	}
	return nil
}

func (s *RoleService) uniqueName(ctx context.Context, name string, except uint) error {
	if !roleNamePattern.MatchString(name) {
		return apperr.New(apperr.CodeBadRequest, "role name must be 2-32 lowercase letters, digits or dashes, starting with a letter")
	}
	var count int64
	if err := s.db.WithContext(ctx).Model(&model.Role{}).Where("name = ? AND id <> ?", name, except).Count(&count).Error; err != nil {
		return apperr.WrapCode(apperr.CodeInternal, err)
	}
	if count > 0 {
		return apperr.New(apperr.CodeRoleExists, "")
	}
	return nil
}

// Create adds a custom role with its permission table.
func (s *RoleService) Create(ctx context.Context, name string, in []PermissionInput) (*model.Role, error) {
	perms, err := validatePermissions(in)
	if err != nil {
		return nil, err
	}
	if err := s.uniqueName(ctx, name, 0); err != nil {
		return nil, err
	}
	if err := guardGrant(ctx, s.db, principalFrom(ctx), perms); err != nil {
		return nil, err
	}
	role := model.Role{Name: name}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		return replacePermissions(tx, role.ID, perms)
	})
	if err != nil {
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	log.InfoContext(ctx, "role created", "role", role.PublicID, "name", name)
	return &role, nil
}

// Rename changes a custom role's name.
func (s *RoleService) Rename(ctx context.Context, id, name string) (*model.Role, error) {
	role, err := s.GetByPublicID(ctx, id)
	if err != nil {
		return nil, err
	}
	if role.Builtin() {
		return nil, apperr.New(apperr.CodeRoleBuiltin, "builtin roles cannot be renamed")
	}
	if err := s.uniqueName(ctx, name, role.ID); err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).Model(role).Update("name", name).Error; err != nil {
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	return s.GetByPublicID(ctx, id)
}

// Delete removes a custom role nobody holds.
func (s *RoleService) Delete(ctx context.Context, id string) error {
	role, err := s.GetByPublicID(ctx, id)
	if err != nil {
		return err
	}
	if role.Builtin() {
		return apperr.New(apperr.CodeRoleBuiltin, "builtin roles cannot be deleted")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var holders int64
		if err := tx.Model(&model.User{}).Where("role_id = ?", role.ID).Count(&holders).Error; err != nil {
			return apperr.WrapCode(apperr.CodeInternal, err)
		}
		if holders > 0 {
			return apperr.New(apperr.CodeRoleInUse, fmt.Sprintf("%d users hold this role; assign them another role first", holders))
		}
		// Deleted users are soft-deleted rows that still reference the role;
		// they cannot sign in, so they move to the guest role.
		var guest model.Role
		if err := tx.Where("name = ?", model.RoleGuest).First(&guest).Error; err != nil {
			return apperr.WrapCode(apperr.CodeInternal, err)
		}
		if err := tx.Unscoped().Model(&model.User{}).Where("role_id = ? AND deleted_at IS NOT NULL", role.ID).UpdateColumn("role_id", guest.ID).Error; err != nil {
			return apperr.WrapCode(apperr.CodeInternal, err)
		}
		if err := tx.Unscoped().Where("role_id = ?", role.ID).Delete(&model.Permission{}).Error; err != nil {
			return apperr.WrapCode(apperr.CodeInternal, err)
		}
		if err := tx.Unscoped().Delete(role).Error; err != nil {
			return apperr.WrapCode(apperr.CodeInternal, err)
		}
		return nil
	})
}

// SetPermissions replaces a role's permission table. The admin role's table
// is fixed so that nobody can lock every administrator out.
func (s *RoleService) SetPermissions(ctx context.Context, id string, in []PermissionInput) ([]model.Permission, error) {
	role, err := s.GetByPublicID(ctx, id)
	if err != nil {
		return nil, err
	}
	if role.Name == model.RoleAdmin {
		return nil, apperr.New(apperr.CodeRoleBuiltin, "the admin role's permissions cannot be changed")
	}
	perms, err := validatePermissions(in)
	if err != nil {
		return nil, err
	}
	p := principalFrom(ctx)
	if !p.Admin && p.RoleID == role.ID {
		return nil, apperr.New(apperr.CodeSelfAction, "you cannot change the permissions of your own role")
	}
	if err := guardGrant(ctx, s.db, p, perms); err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return replacePermissions(tx, role.ID, perms)
	}); err != nil {
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	return s.GetPermissions(ctx, role.ID)
}

func replacePermissions(tx *gorm.DB, roleID uint, perms []model.Permission) error {
	if err := tx.Unscoped().Where("role_id = ?", roleID).Delete(&model.Permission{}).Error; err != nil {
		return err
	}
	for i := range perms {
		perms[i].ID = 0
		perms[i].RoleID = roleID
	}
	if len(perms) == 0 {
		return nil
	}
	return tx.Create(&perms).Error
}
