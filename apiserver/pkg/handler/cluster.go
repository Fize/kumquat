package handler

import (
	"github.com/fize/go-ext/log"
	"github.com/fize/kumquat/apiserver/pkg/middleware"
	"github.com/fize/kumquat/apiserver/pkg/service"
	"github.com/fize/kumquat/apiserver/pkg/utils"
	"github.com/fize/kumquat/engine/pkg/apis/cluster/v1alpha1"
	"github.com/gin-gonic/gin"
)

// ClusterController handles cluster management requests
type ClusterController struct {
	svc            *service.ClusterService
	roleSvc        *service.RoleService
	authMiddleware *middleware.AuthMiddleware
}

// NewClusterController creates a new cluster controller
func NewClusterController(svc *service.ClusterService, roleSvc *service.RoleService, authMiddleware *middleware.AuthMiddleware) *ClusterController {
	return &ClusterController{
		svc:            svc,
		roleSvc:        roleSvc,
		authMiddleware: authMiddleware,
	}
}

type UpdateAddonsRequest struct {
	Addons []v1alpha1.ClusterAddon `json:"addons" binding:"required"`
}

func (c *ClusterController) UpdateAddons() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		name := ctx.Param("id")
		if name == "" {
			utils.BadRequest(ctx, "cluster name is required")
			return
		}

		var req UpdateAddonsRequest
		if err := ctx.ShouldBindJSON(&req); err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}

		if err := c.svc.UpdateAddons(ctx.Request.Context(), &service.UpdateClusterAddonsRequest{
			Name:   name,
			Addons: req.Addons,
		}); err != nil {
			log.ErrorContext(ctx.Request.Context(), "failed to update cluster addons", "cluster", name, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}

		utils.SuccessWithMessage(ctx, "cluster addons updated successfully", nil)
	}, nil
}

func (c *ClusterController) GetAddons() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		name := ctx.Param("id")
		if name == "" {
			utils.BadRequest(ctx, "cluster name is required")
			return
		}

		addons, statuses, err := c.svc.GetClusterAddons(ctx.Request.Context(), name)
		if err != nil {
			log.ErrorContext(ctx.Request.Context(), "failed to get cluster addons", "cluster", name, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}

		utils.Success(ctx, gin.H{
			"addons":   addons,
			"statuses": statuses,
		})
	}, nil
}
