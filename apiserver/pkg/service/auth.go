package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/fize/go-ext/log"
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

	if err := s.db.Model(user).Association("Role").Find(&user.Role); err != nil {
		log.ErrorContext(ctx, "login failed: load role error", "err", err, "user_id", user.ID)
		return "", nil, apperr.WrapCode(apperr.CodeInternal, err)
	}

	token, err := s.jwtService.GenerateToken(user.ID, user.Username, user.RoleID, user.Role.Name)
	if err != nil {
		log.ErrorContext(ctx, "login failed: generate token error", "err", err, "user_id", user.ID)
		return "", nil, apperr.WrapCode(apperr.CodeInternal, err)
	}

	log.InfoContext(ctx, "user login", "user_id", user.ID, "username", user.Username, "role", user.Role.Name)
	return token, user, nil
}

func (s *AuthService) ChangePassword(ctx context.Context, userID uint, oldPassword, newPassword string) error {
	user, err := s.repo.GetByID(ctx, userID)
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

func (s *AuthService) GetUserByID(ctx context.Context, userID uint) (*model.User, error) {
	user, err := s.repo.GetByID(ctx, userID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperr.New(apperr.CodeUserNotFound, "")
		}
		return nil, apperr.WrapCode(apperr.CodeInternal, err)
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
