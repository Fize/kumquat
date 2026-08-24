package handler

import (
	"errors"
	"strconv"

	"github.com/fize/go-ext/ginserver"
	"github.com/fize/go-ext/log"
	"github.com/fize/kumquat/apiserver/pkg/middleware"
	"github.com/fize/kumquat/apiserver/pkg/model"
	"github.com/fize/kumquat/apiserver/pkg/service"
	"github.com/fize/kumquat/apiserver/pkg/utils"
	"github.com/gin-gonic/gin"
)

type CreateUserRequest struct {
	Username string `json:"username" binding:"required,min=3,max=32" example:"john_doe"`
	Email    string `json:"email" binding:"required,email" example:"john@example.com"`
	Password string `json:"password" binding:"required,min=6,max=32" example:"password123"`
	Nickname string `json:"nickname" example:"John"`
	RoleID   uint   `json:"role_id" binding:"required" example:"2"`
	ModuleID *uint  `json:"module_id" example:"1"`
}

type UpdateUserRequest struct {
	Nickname string `json:"nickname" example:"John Updated"`
	RoleID   uint   `json:"role_id" example:"2"`
	ModuleID *uint  `json:"module_id" example:"1"`
}

type UserController struct {
	svc            *service.UserService
	rs             *service.RoleService
	authMiddleware *middleware.AuthMiddleware
}

func NewUserController(userSvc *service.UserService, roleSvc *service.RoleService, authMiddleware *middleware.AuthMiddleware) *UserController {
	return &UserController{svc: userSvc, rs: roleSvc, authMiddleware: authMiddleware}
}

func (c *UserController) Name() string    { return "users" }
func (c *UserController) Version() string { return "v1" }

func (c *UserController) Middlewares() []ginserver.MiddlewaresObject {
	return []ginserver.MiddlewaresObject{
		{
			Methods:     []string{"get", "list"},
			Middlewares: []gin.HandlerFunc{c.authMiddleware.Auth(), middleware.RequirePermission(c.rs, "user", "read")},
		},
		{
			Methods:     []string{"create", "delete", "update"},
			Middlewares: []gin.HandlerFunc{c.authMiddleware.Auth(), middleware.RequireRole("admin")},
		},
	}
}

func (c *UserController) List() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		page, size := utils.GetPageSize(ctx)
		principal := businessPrincipal(ctx)
		var users []model.User
		var total int64
		var err error
		if principal.Admin {
			users, total, err = c.svc.List(ctx.Request.Context(), page, size)
		} else {
			users, total, err = c.svc.ListScoped(ctx.Request.Context(), principal.ModulePublicID, page, size)
		}
		if err != nil {
			log.ErrorContext(ctx.Request.Context(), "list users failed", "err", err)
			utils.InternalError(ctx, err.Error())
			return
		}
		list := make([]map[string]interface{}, len(users))
		for i, u := range users {
			list[i] = u.ToResponse()
		}
		utils.PageSuccess(ctx, total, page, size, list)
	}, nil
}

func (c *UserController) Get() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		id, err := strconv.ParseUint(ctx.Param("id"), 10, 32)
		if err != nil {
			utils.BadRequest(ctx, "invalid id")
			return
		}
		principal := businessPrincipal(ctx)
		if !principal.Admin {
			allowed, scopeErr := c.svc.CanAccess(ctx.Request.Context(), principal.ModulePublicID, uint(id))
			if !requireScopedAccess(ctx, allowed, scopeErr) {
				return
			}
		}
		user, err := c.svc.GetByID(ctx.Request.Context(), uint(id))
		if err != nil {
			log.WarnContext(ctx.Request.Context(), "get user failed", "id", id, "err", err)
			utils.NotFound(ctx, "user not found")
			return
		}
		utils.Success(ctx, user.ToResponse())
	}, nil
}

func (c *UserController) Create() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		var req struct {
			Username string `json:"username" binding:"required,min=3,max=32"`
			Email    string `json:"email" binding:"required,email"`
			Password string `json:"password" binding:"required,min=6,max=32"`
			Nickname string `json:"nickname"`
			RoleID   uint   `json:"role_id" binding:"required"`
			ModuleID *uint  `json:"module_id"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			log.WarnContext(ctx.Request.Context(), "create user request validation failed", "err", err)
			utils.BadRequest(ctx, err.Error())
			return
		}
		user, err := c.svc.Create(ctx.Request.Context(), req.Username, req.Email, req.Password, req.Nickname, req.RoleID, req.ModuleID)
		if err != nil {
			log.WarnContext(ctx.Request.Context(), "create user failed", "username", req.Username, "err", err)
			utils.Conflict(ctx, err.Error())
			return
		}
		log.InfoContext(ctx, "user created", "user_id", user.ID, "username", user.Username)
		utils.Success(ctx, user.ToResponse())
	}, nil
}

func (c *UserController) Update() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		id, err := strconv.ParseUint(ctx.Param("id"), 10, 32)
		if err != nil {
			utils.BadRequest(ctx, "invalid id")
			return
		}
		var req struct {
			Nickname string `json:"nickname"`
			RoleID   uint   `json:"role_id"`
			ModuleID *uint  `json:"module_id"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			log.WarnContext(ctx.Request.Context(), "update user request validation failed", "id", id, "err", err)
			utils.BadRequest(ctx, err.Error())
			return
		}
		user, err := c.svc.Update(ctx.Request.Context(), uint(id), req.Nickname, req.RoleID, req.ModuleID)
		if err != nil {
			log.WarnContext(ctx.Request.Context(), "update user failed", "id", id, "err", err)
			utils.NotFound(ctx, err.Error())
			return
		}
		log.InfoContext(ctx, "user updated", "user_id", user.ID)
		utils.Success(ctx, user.ToResponse())
	}, nil
}

func (c *UserController) Delete() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		id, err := strconv.ParseUint(ctx.Param("id"), 10, 32)
		if err != nil {
			utils.BadRequest(ctx, "invalid id")
			return
		}
		if err := c.svc.Delete(ctx.Request.Context(), uint(id)); err != nil {
			log.WarnContext(ctx.Request.Context(), "delete user failed", "id", id, "err", err)
			if errors.Is(err, errors.New("cannot delete last admin")) {
				utils.Forbidden(ctx, err.Error())
			} else {
				utils.NotFound(ctx, err.Error())
			}
			return
		}
		log.InfoContext(ctx.Request.Context(), "user deleted", "user_id", id)
		utils.SuccessWithMessage(ctx, "deleted", nil)
	}, nil
}

func (c *UserController) Patch() (gin.HandlerFunc, error) {
	return nil, errors.New("patch not implemented")
}
