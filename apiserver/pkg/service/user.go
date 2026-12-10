package service

import (
	"context"
	"errors"

	"github.com/fize/go-ext/log"
	apperr "github.com/fize/kumquat/apiserver/pkg/errors"
	"github.com/fize/kumquat/apiserver/pkg/model"
	"github.com/fize/kumquat/apiserver/pkg/repository"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

type UserService struct {
	repo     repository.UserRepository
	roleRepo repository.RoleRepository
	db       *gorm.DB
}

func NewUserService(repo repository.UserRepository, roleRepo repository.RoleRepository, db *gorm.DB) *UserService {
	return &UserService{repo: repo, roleRepo: roleRepo, db: db}
}

// UserCreateInput references the role and module by public ID.
type UserCreateInput struct {
	Username string
	Email    string
	Password string
	Nickname string
	RoleID   string
	ModuleID string
}

// UserUpdateInput is a partial update. Nil fields are unchanged; an empty
// ModuleID clears the module assignment.
type UserUpdateInput struct {
	Nickname *string
	RoleID   *string
	ModuleID *string
}

// List returns users visible to the request principal: all users for admins,
// otherwise users assigned to the principal's module subtree.
func (s *UserService) List(ctx context.Context, page, size int) ([]model.User, int64, error) {
	p := principalFrom(ctx)
	if p.Admin {
		users, total, err := s.repo.List(ctx, page, size)
		if err != nil {
			log.ErrorContext(ctx, "list users failed", "err", err)
			return nil, 0, apperr.WrapCode(apperr.CodeInternal, err)
		}
		return users, total, nil
	}
	ids, err := scopedModuleIDs(s.db.WithContext(ctx), p)
	if err != nil {
		return nil, 0, apperr.WrapCode(apperr.CodeInternal, err)
	}
	query := s.db.WithContext(ctx).Model(&model.User{}).Where("module_id IN ?", ids)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, apperr.WrapCode(apperr.CodeInternal, err)
	}
	var users []model.User
	if err := query.Preload("Role").Preload("Module").Order("id").Offset((page - 1) * size).Limit(size).Find(&users).Error; err != nil {
		return nil, 0, apperr.WrapCode(apperr.CodeInternal, err)
	}
	return users, total, nil
}

// Get loads a user by public ID, enforcing the principal's module scope.
func (s *UserService) Get(ctx context.Context, id string) (*model.User, error) {
	user, err := s.repo.GetByPublicID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperr.New(apperr.CodeUserNotFound, "")
		}
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	if err := requireModuleInScope(ctx, s.db, principalFrom(ctx), user.ModuleID); err != nil {
		return nil, err
	}
	return user, nil
}

func (s *UserService) Create(ctx context.Context, in UserCreateInput) (*model.User, error) {
	p := principalFrom(ctx)
	exists, err := s.repo.ExistsByUsername(ctx, in.Username)
	if err != nil {
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	if exists {
		log.WarnContext(ctx, "create user failed: username exists", "username", in.Username)
		return nil, apperr.New(apperr.CodeUsernameExists, "")
	}
	exists, err = s.repo.ExistsByEmail(ctx, in.Email)
	if err != nil {
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	if exists {
		log.WarnContext(ctx, "create user failed: email exists", "email", in.Email)
		return nil, apperr.New(apperr.CodeEmailExists, "")
	}

	role, err := s.roleByPublicID(ctx, in.RoleID)
	if err != nil {
		return nil, err
	}
	moduleID, err := s.moduleByPublicID(ctx, in.ModuleID)
	if err != nil {
		return nil, err
	}
	if err := s.guardAssignment(ctx, p, role, moduleID); err != nil {
		return nil, err
	}

	user := model.User{Username: in.Username, Email: in.Email, Nickname: in.Nickname, RoleID: role.ID, ModuleID: moduleID}
	user.SetPassword(in.Password)
	if err := s.repo.Create(ctx, &user); err != nil {
		log.ErrorContext(ctx, "create user failed: db error", "err", err, "username", in.Username)
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	log.InfoContext(ctx, "user created", "user", user.PublicID, "username", in.Username, "role", role.Name)
	return s.repo.GetByID(ctx, user.ID)
}

func (s *UserService) Update(ctx context.Context, id string, in UserUpdateInput) (*model.User, error) {
	p := principalFrom(ctx)
	user, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !p.Admin && user.Role.Name == model.RoleAdmin {
		return nil, errOutOfScope()
	}

	role := &user.Role
	if in.RoleID != nil {
		if role, err = s.roleByPublicID(ctx, *in.RoleID); err != nil {
			return nil, err
		}
	}
	moduleID := user.ModuleID
	if in.ModuleID != nil {
		if moduleID, err = s.moduleByPublicID(ctx, *in.ModuleID); err != nil {
			return nil, err
		}
	}
	if err := s.guardAssignment(ctx, p, role, moduleID); err != nil {
		return nil, err
	}
	if user.Role.Name == model.RoleAdmin && role.Name != model.RoleAdmin {
		if err := s.ensureAnotherAdmin(ctx, user.ID); err != nil {
			return nil, err
		}
	}

	updates := map[string]interface{}{"role_id": role.ID, "module_id": moduleID}
	if in.Nickname != nil {
		updates["nickname"] = *in.Nickname
	}
	if err := s.db.WithContext(ctx).Model(&model.User{}).Where("id = ?", user.ID).Updates(updates).Error; err != nil {
		log.ErrorContext(ctx, "update user failed: db error", "err", err, "user", id)
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	log.InfoContext(ctx, "user updated", "user", id, "role", role.Name)
	return s.repo.GetByID(ctx, user.ID)
}

func (s *UserService) Delete(ctx context.Context, id string) error {
	p := principalFrom(ctx)
	user, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if user.Role.Name == model.RoleAdmin {
		if !p.Admin {
			return errOutOfScope()
		}
		if err := s.ensureAnotherAdmin(ctx, user.ID); err != nil {
			return err
		}
	}
	if err := s.repo.Delete(ctx, user.ID); err != nil {
		log.ErrorContext(ctx, "delete user failed: db error", "err", err, "user", id)
		return apperr.WrapCode(apperr.CodeInternal, err)
	}
	log.InfoContext(ctx, "user deleted", "user", id, "username", user.Username)
	return nil
}

// guardAssignment keeps scoped principals inside their subtree and prevents
// them from granting the unscoped admin role or any role allowing more than
// their own.
func (s *UserService) guardAssignment(ctx context.Context, p Principal, role *model.Role, moduleID *uint) error {
	if p.Admin {
		return nil
	}
	if role.Name == model.RoleAdmin {
		return errOutOfScope()
	}
	var perms []model.Permission
	if err := s.db.WithContext(ctx).Where("role_id = ?", role.ID).Find(&perms).Error; err != nil {
		return apperr.WrapCode(apperr.CodeInternal, err)
	}
	if err := guardGrant(ctx, s.db, p, perms); err != nil {
		return err
	}
	return requireModuleInScope(ctx, s.db, p, moduleID)
}

// manageable loads a user the principal may manage: in scope, and not an
// admin unless the principal is one.
func (s *UserService) manageable(ctx context.Context, id string) (*model.User, error) {
	user, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !principalFrom(ctx).Admin && user.Role.Name == model.RoleAdmin {
		return nil, errOutOfScope()
	}
	return user, nil
}

// ResetPassword sets a new password for another user, who signs in with it
// from now on.
func (s *UserService) ResetPassword(ctx context.Context, id, password string) error {
	user, err := s.manageable(ctx, id)
	if err != nil {
		return err
	}
	if user.ID == principalFrom(ctx).UserID {
		return apperr.New(apperr.CodeSelfAction, "change your own password from your account settings")
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return apperr.WrapCode(apperr.CodeInternal, err)
	}
	if err := s.db.WithContext(ctx).Model(&model.User{}).Where("id = ?", user.ID).Update("password", string(hashed)).Error; err != nil {
		return apperr.WrapCode(apperr.CodeInternal, err)
	}
	log.InfoContext(ctx, "password reset", "user", id)
	return nil
}

// SetDisabled disables or enables a user. A disabled user cannot sign in and
// every request with a token they already hold is refused.
func (s *UserService) SetDisabled(ctx context.Context, id string, disabled bool) (*model.User, error) {
	user, err := s.manageable(ctx, id)
	if err != nil {
		return nil, err
	}
	if user.ID == principalFrom(ctx).UserID {
		return nil, apperr.New(apperr.CodeSelfAction, "you cannot disable or enable your own account")
	}
	if disabled && user.Role.Name == model.RoleAdmin {
		if err := s.ensureAnotherAdmin(ctx, user.ID); err != nil {
			return nil, err
		}
	}
	if err := s.db.WithContext(ctx).Model(&model.User{}).Where("id = ?", user.ID).Update("disabled", disabled).Error; err != nil {
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	log.InfoContext(ctx, "user disabled state changed", "user", id, "disabled", disabled)
	return s.repo.GetByID(ctx, user.ID)
}

// ensureAnotherAdmin refuses to remove the last remaining active admin.
func (s *UserService) ensureAnotherAdmin(ctx context.Context, excludeUserID uint) error {
	var count int64
	err := s.db.WithContext(ctx).Model(&model.User{}).
		Joins("JOIN roles ON roles.id = users.role_id").
		Where("roles.name = ? AND users.id <> ? AND users.disabled = ?", model.RoleAdmin, excludeUserID, false).
		Count(&count).Error
	if err != nil {
		return apperr.WrapCode(apperr.CodeInternal, err)
	}
	if count == 0 {
		return apperr.New(apperr.CodeLastAdmin, "")
	}
	return nil
}

func (s *UserService) roleByPublicID(ctx context.Context, id string) (*model.Role, error) {
	var role model.Role
	if err := s.db.WithContext(ctx).Where("public_id = ?", id).First(&role).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperr.New(apperr.CodeRoleNotFound, "")
		}
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	return &role, nil
}

// moduleByPublicID resolves an optional module reference; "" means none.
func (s *UserService) moduleByPublicID(ctx context.Context, id string) (*uint, error) {
	if id == "" {
		return nil, nil
	}
	var module model.Module
	if err := s.db.WithContext(ctx).Where("public_id = ?", id).First(&module).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperr.New(apperr.CodeModuleNotFound, "")
		}
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	return &module.ID, nil
}
