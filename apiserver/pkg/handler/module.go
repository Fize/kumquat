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

type ModuleController struct {
	svc            *service.ModuleService
	rs             *service.RoleService
	authMiddleware *middleware.AuthMiddleware
}

func NewModuleController(moduleSvc *service.ModuleService, roleSvc *service.RoleService, authMiddleware *middleware.AuthMiddleware) *ModuleController {
	return &ModuleController{svc: moduleSvc, rs: roleSvc, authMiddleware: authMiddleware}
}

func (c *ModuleController) List() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		principal := businessPrincipal(ctx)
		var modules []model.Module
		var err error
		if principal.Admin {
			modules, err = c.svc.List(ctx.Request.Context())
		} else {
			modules, err = c.svc.ListScoped(ctx.Request.Context(), principal.ModulePublicID)
		}
		if err != nil {
			log.ErrorContext(ctx.Request.Context(), "list modules failed", "err", err)
			utils.InternalError(ctx, err.Error())
			return
		}
		list := make([]dto.ModuleDTO, len(modules))
		for i, m := range modules {
			list[i] = dto.ModuleFromModel(m)
		}
		utils.Success(ctx, list)
	}, nil
}

func (c *ModuleController) Get() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		id := ctx.Param("id")
		principal := businessPrincipal(ctx)
		if !principal.Admin {
			allowed, scopeErr := c.svc.CanAccess(ctx.Request.Context(), principal.ModulePublicID, id)
			if !requireScopedAccess(ctx, allowed, scopeErr) {
				return
			}
		}
		module, err := c.svc.GetByPublicID(ctx.Request.Context(), id)
		if err != nil {
			log.WarnContext(ctx.Request.Context(), "get module failed", "id", id, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}
		utils.Success(ctx, dto.ModuleFromModel(*module))
	}, nil
}

func (c *ModuleController) Create() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		var req struct {
			Name     string  `json:"name" binding:"required"`
			ParentID *string `json:"parentId"`
			Sort     int     `json:"sort"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			log.WarnContext(ctx.Request.Context(), "create module request validation failed", "err", err)
			utils.BadRequest(ctx, err.Error())
			return
		}
		module, err := c.svc.CreateWithParentPublicID(ctx.Request.Context(), req.Name, req.ParentID, req.Sort)
		if err != nil {
			log.WarnContext(ctx.Request.Context(), "create module failed", "name", req.Name, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}
		log.InfoContext(ctx.Request.Context(), "module created", "module_id", module.ID, "name", module.Name)
		utils.Success(ctx, module.ToResponse())
	}, nil
}

func (c *ModuleController) Update() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		id := ctx.Param("id")
		var req struct {
			Name     string  `json:"name"`
			ParentID *string `json:"parentId"`
			Sort     *int    `json:"sort"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			log.WarnContext(ctx.Request.Context(), "update module request validation failed", "id", id, "err", err)
			utils.BadRequest(ctx, err.Error())
			return
		}
		module, err := c.svc.UpdateByPublicID(ctx.Request.Context(), id, req.Name, req.ParentID, req.Sort)
		if err != nil {
			log.WarnContext(ctx.Request.Context(), "update module failed", "id", id, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}
		log.InfoContext(ctx.Request.Context(), "module updated", "module_id", module.ID)
		utils.Success(ctx, module.ToResponse())
	}, nil
}

func (c *ModuleController) Delete() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		id := ctx.Param("id")
		if err := c.svc.DeleteByPublicID(ctx.Request.Context(), id); err != nil {
			log.WarnContext(ctx.Request.Context(), "delete module failed", "id", id, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}
		log.InfoContext(ctx.Request.Context(), "module deleted", "module_id", id)
		utils.SuccessWithMessage(ctx, "deleted", nil)
	}, nil
}
