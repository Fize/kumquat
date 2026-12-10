package handler

import (
	"github.com/fize/go-ext/log"
	"github.com/fize/kumquat/apiserver/pkg/dto"
	"github.com/fize/kumquat/apiserver/pkg/middleware"
	"github.com/fize/kumquat/apiserver/pkg/model"
	"github.com/fize/kumquat/apiserver/pkg/service"
	"github.com/fize/kumquat/apiserver/pkg/utils"
	"github.com/gin-gonic/gin"
)

type RoleController struct {
	svc            *service.RoleService
	authMiddleware *middleware.AuthMiddleware
}

func NewRoleController(roleSvc *service.RoleService, authMiddleware *middleware.AuthMiddleware) *RoleController {
	return &RoleController{svc: roleSvc, authMiddleware: authMiddleware}
}

func (c *RoleController) List() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		roles, err := c.svc.List(ctx.Request.Context())
		if err != nil {
			log.ErrorContext(ctx.Request.Context(), "list roles failed", "err", err)
			utils.InternalError(ctx, err.Error())
			return
		}
		list := make([]map[string]interface{}, len(roles))
		for i, r := range roles {
			list[i] = r.ToResponse()
		}
		utils.Success(ctx, list)
	}, nil
}

func (c *RoleController) Get() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		role, err := c.svc.GetByPublicID(ctx.Request.Context(), ctx.Param("id"))
		if err != nil {
			utils.ErrorFromErr(ctx, err)
			return
		}
		utils.Success(ctx, role.ToResponse())
	}, nil
}

func (c *RoleController) Permissions() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		role, err := c.svc.GetByPublicID(ctx.Request.Context(), ctx.Param("id"))
		if err != nil {
			utils.ErrorFromErr(ctx, err)
			return
		}
		perms, err := c.svc.GetPermissions(ctx.Request.Context(), role.ID)
		if err != nil {
			log.WarnContext(ctx.Request.Context(), "get role permissions failed", "role", role.PublicID, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}
		permissions := make([]dto.PermissionDTO, len(perms))
		for i := range perms {
			permissions[i] = dto.PermissionFromModel(perms[i])
		}
		utils.Success(ctx, gin.H{"permissions": permissions})
	}, nil
}

type roleRequest struct {
	Name        string                    `json:"name" binding:"required"`
	Permissions []service.PermissionInput `json:"permissions" binding:"dive"`
}

func permissionDTOs(perms []model.Permission) []dto.PermissionDTO {
	out := make([]dto.PermissionDTO, len(perms))
	for i := range perms {
		out[i] = dto.PermissionFromModel(perms[i])
	}
	return out
}

func (c *RoleController) Create() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		var req roleRequest
		if err := ctx.ShouldBindJSON(&req); err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}
		role, err := c.svc.Create(ctx.Request.Context(), req.Name, req.Permissions)
		if err != nil {
			utils.ErrorFromErr(ctx, err)
			return
		}
		utils.Success(ctx, role.ToResponse())
	}, nil
}

func (c *RoleController) Update() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		var req struct {
			Name string `json:"name" binding:"required"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}
		role, err := c.svc.Rename(ctx.Request.Context(), ctx.Param("id"), req.Name)
		if err != nil {
			utils.ErrorFromErr(ctx, err)
			return
		}
		utils.Success(ctx, role.ToResponse())
	}, nil
}

func (c *RoleController) Delete() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		if err := c.svc.Delete(ctx.Request.Context(), ctx.Param("id")); err != nil {
			utils.ErrorFromErr(ctx, err)
			return
		}
		utils.SuccessWithMessage(ctx, "deleted", nil)
	}, nil
}

func (c *RoleController) SetPermissions() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		var req struct {
			Permissions []service.PermissionInput `json:"permissions" binding:"required,dive"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}
		perms, err := c.svc.SetPermissions(ctx.Request.Context(), ctx.Param("id"), req.Permissions)
		if err != nil {
			utils.ErrorFromErr(ctx, err)
			return
		}
		utils.Success(ctx, gin.H{"permissions": permissionDTOs(perms)})
	}, nil
}
