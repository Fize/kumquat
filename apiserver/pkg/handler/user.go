package handler

import (
	"github.com/fize/go-ext/log"
	"github.com/fize/kumquat/apiserver/pkg/middleware"
	"github.com/fize/kumquat/apiserver/pkg/service"
	"github.com/fize/kumquat/apiserver/pkg/utils"
	"github.com/gin-gonic/gin"
)

type UserController struct {
	svc            *service.UserService
	rs             *service.RoleService
	authMiddleware *middleware.AuthMiddleware
}

func NewUserController(userSvc *service.UserService, roleSvc *service.RoleService, authMiddleware *middleware.AuthMiddleware) *UserController {
	return &UserController{svc: userSvc, rs: roleSvc, authMiddleware: authMiddleware}
}

func (c *UserController) List() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		page, size := utils.GetPageSize(ctx)
		users, total, err := c.svc.List(ctx.Request.Context(), page, size)
		if err != nil {
			log.ErrorContext(ctx.Request.Context(), "list users failed", "err", err)
			utils.ErrorFromErr(ctx, err)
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
		user, err := c.svc.Get(ctx.Request.Context(), ctx.Param("id"))
		if err != nil {
			utils.ErrorFromErr(ctx, err)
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
			RoleID   string `json:"roleId" binding:"required"`
			ModuleID string `json:"moduleId"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			log.WarnContext(ctx.Request.Context(), "create user request validation failed", "err", err)
			utils.BadRequest(ctx, err.Error())
			return
		}
		user, err := c.svc.Create(ctx.Request.Context(), service.UserCreateInput{
			Username: req.Username, Email: req.Email, Password: req.Password,
			Nickname: req.Nickname, RoleID: req.RoleID, ModuleID: req.ModuleID,
		})
		if err != nil {
			log.WarnContext(ctx.Request.Context(), "create user failed", "username", req.Username, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}
		utils.Success(ctx, user.ToResponse())
	}, nil
}

func (c *UserController) Update() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		id := ctx.Param("id")
		var req struct {
			Nickname *string `json:"nickname"`
			RoleID   *string `json:"roleId"`
			ModuleID *string `json:"moduleId"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			log.WarnContext(ctx.Request.Context(), "update user request validation failed", "user", id, "err", err)
			utils.BadRequest(ctx, err.Error())
			return
		}
		user, err := c.svc.Update(ctx.Request.Context(), id, service.UserUpdateInput{Nickname: req.Nickname, RoleID: req.RoleID, ModuleID: req.ModuleID})
		if err != nil {
			log.WarnContext(ctx.Request.Context(), "update user failed", "user", id, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}
		utils.Success(ctx, user.ToResponse())
	}, nil
}

func (c *UserController) Delete() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		id := ctx.Param("id")
		if err := c.svc.Delete(ctx.Request.Context(), id); err != nil {
			log.WarnContext(ctx.Request.Context(), "delete user failed", "user", id, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}
		utils.SuccessWithMessage(ctx, "deleted", nil)
	}, nil
}

func (c *UserController) ResetPassword() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		var req struct {
			NewPassword string `json:"newPassword" binding:"required,min=6,max=32"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}
		if err := c.svc.ResetPassword(ctx.Request.Context(), ctx.Param("id"), req.NewPassword); err != nil {
			utils.ErrorFromErr(ctx, err)
			return
		}
		utils.SuccessWithMessage(ctx, "password reset", nil)
	}, nil
}

// SetDisabled serves both /disable and /enable.
func (c *UserController) SetDisabled(disabled bool) func() (gin.HandlerFunc, error) {
	return func() (gin.HandlerFunc, error) {
		return func(ctx *gin.Context) {
			user, err := c.svc.SetDisabled(ctx.Request.Context(), ctx.Param("id"), disabled)
			if err != nil {
				utils.ErrorFromErr(ctx, err)
				return
			}
			utils.Success(ctx, user.ToResponse())
		}, nil
	}
}
