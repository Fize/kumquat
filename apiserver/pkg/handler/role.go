package handler

import (
	"github.com/fize/go-ext/log"
	"github.com/fize/kumquat/apiserver/pkg/dto"
	"github.com/fize/kumquat/apiserver/pkg/middleware"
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
