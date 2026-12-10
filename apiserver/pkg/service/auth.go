package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/fize/go-ext/log"
	"github.com/fize/kumquat/apiserver/pkg/dto"
	apperr "github.com/fize/kumquat/apiserver/pkg/errors"
	"github.com/fize/kumquat/apiserver/pkg/model"
	"github.com/fize/kumquat/apiserver/pkg/repository"
	"gorm.io/gorm"
)

type AuthService struct {
	repo       repository.UserRepository
	roleRepo   repository.RoleRepository
	jwtService *JWTService
	db         *gorm.DB
}

func (s *AuthService) UserResponse(ctx context.Context, user *model.User) (map[string]interface{}, error) {
	permissions, err := s.roleRepo.GetPermissionsByRoleID(ctx, user.RoleID)
	if err != nil {
		return nil, err
	}
	// The permission table is the single source of truth; clients receive it
	// verbatim and evaluate it with the same wildcard and deny-first rules.
	result := make([]dto.PermissionDTO, 0, len(permissions))
	for _, permission := range permissions {
		result = append(result, dto.PermissionFromModel(permission))
	}
	response := user.ToResponse()
	response["permissions"] = result
	return response, nil
}

func NewAuthService(repo repository.UserRepository, roleRepo repository.RoleRepository, jwtService *JWTService, db *gorm.DB) *AuthService {
	return &AuthService{repo: repo, roleRepo: roleRepo, jwtService: jwtService, db: db}
}

func (s *AuthService) Login(ctx context.Context, username, password string) (string, *model.User, error) {
	user, err := s.repo.GetByUsername(ctx, username)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			log.WarnContext(ctx, "login failed: user not found", "username", username)
			return "", nil, apperr.New(apperr.CodeInvalidPassword, "invalid username or password")
		}
		log.ErrorContext(ctx, "login failed: db error", "err", err, "username", username)
		return "", nil, apperr.WrapCode(apperr.CodeInternal, err)
	}

	if !user.CheckPassword(password) {
		log.WarnContext(ctx, "login failed: incorrect password", "username", username)
		return "", nil, apperr.New(apperr.CodeInvalidPassword, "invalid username or password")
	}
	if user.Disabled {
		log.WarnContext(ctx, "login failed: user disabled", "username", username)
		return "", nil, apperr.New(apperr.CodeUserDisabled, "")
	}

	// Reload with role and module so the login response matches /auth/me.
	user, err = s.repo.GetByID(ctx, user.ID)
	if err != nil {
		log.ErrorContext(ctx, "login failed: load user error", "err", err, "username", username)
		return "", nil, apperr.WrapCode(apperr.CodeInternal, err)
	}

	token, err := s.jwtService.GenerateToken(user.PublicID, user.Username)
	if err != nil {
		log.ErrorContext(ctx, "login failed: generate token error", "err", err, "user_id", user.ID)
		return "", nil, apperr.WrapCode(apperr.CodeInternal, err)
	}

	log.InfoContext(ctx, "user login", "user_id", user.ID, "username", user.Username, "role", user.Role.Name)
	return token, user, nil
}

func (s *AuthService) ChangePassword(ctx context.Context, userID string, oldPassword, newPassword string) error {
	user, err := s.GetUserByPublicID(ctx, userID)
	if err != nil {
		log.WarnContext(ctx, "change password failed: user not found", "user_id", userID)
		return apperr.New(apperr.CodeUserNotFound, "")
	}

	if !user.CheckPassword(oldPassword) {
		log.WarnContext(ctx, "change password failed: incorrect old password", "user_id", userID)
		return apperr.New(apperr.CodeInvalidPassword, "incorrect old password")
	}

	user.Password = newPassword
	if err := s.db.Save(user).Error; err != nil {
		log.ErrorContext(ctx, "change password failed: db error", "err", err, "user_id", userID)
		return apperr.WrapCode(apperr.CodeInternal, err)
	}

	log.InfoContext(ctx, "password changed", "user_id", userID, "username", user.Username)
	return nil
}

// GetUserByPublicID loads the signed-in user (with role and module) by
// public ID. A disabled user is refused like a missing one.
func (s *AuthService) GetUserByPublicID(ctx context.Context, userID string) (*model.User, error) {
	user, err := s.repo.GetByPublicID(ctx, userID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperr.New(apperr.CodeUserNotFound, "")
		}
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
	}
	if user.Disabled {
		return nil, apperr.New(apperr.CodeUserDisabled, "")
	}
	return user, nil
}

// InitAdminUser creates or upgrades the explicitly configured bootstrap user.
// The API never supplies a default password.
func (s *AuthService) InitAdminUser(ctx context.Context, username, email, password string) error {
	if username == "" || password == "" {
		return errors.New("bootstrap admin username and password are required")
	}
	var adminRole model.Role
	if err := s.db.WithContext(ctx).Where("name = ?", model.RoleAdmin).First(&adminRole).Error; err != nil {
		return fmt.Errorf("admin role not found: %w", err)
	}

	adminUser, err := s.repo.GetByUsername(ctx, username)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("failed to check admin user: %w", err)
	}

	if adminUser != nil {
		return errors.New("bootstrap admin username already exists; refusing to promote a preclaimed account")
	}

	user := model.User{
		Username: username,
		Email:    email,
		Nickname: "Administrator",
		RoleID:   adminRole.ID,
	}
	user.SetPassword(password)

	if err := s.db.WithContext(ctx).Create(&user).Error; err != nil {
		return fmt.Errorf("failed to create admin user: %w", err)
	}

	log.InfoContext(ctx, "admin user created", "user_id", user.ID, "username", username)
	return nil
}
