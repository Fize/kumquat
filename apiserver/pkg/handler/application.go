package handler

import (
	"github.com/fize/go-ext/ginserver"
	"github.com/fize/go-ext/log"
	"github.com/fize/kumquat/apiserver/pkg/middleware"
	"github.com/fize/kumquat/apiserver/pkg/model"
	"github.com/fize/kumquat/apiserver/pkg/service"
	"github.com/fize/kumquat/apiserver/pkg/utils"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/gin-gonic/gin"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type ApplicationController struct {
	svc            *service.ApplicationService
	roleSvc        *service.RoleService
	authMiddleware *middleware.AuthMiddleware
}

func NewApplicationController(svc *service.ApplicationService, roleSvc *service.RoleService, authMiddleware *middleware.AuthMiddleware) *ApplicationController {
	return &ApplicationController{
		svc:            svc,
		roleSvc:        roleSvc,
		authMiddleware: authMiddleware,
	}
}

func (c *ApplicationController) Name() string {
	return "applications"
}

func (c *ApplicationController) Version() string {
	return "v1"
}

func (c *ApplicationController) Middlewares() []ginserver.MiddlewaresObject {
	return []ginserver.MiddlewaresObject{
		{
			Methods: []string{"get", "list"},
			Middlewares: []gin.HandlerFunc{
				c.authMiddleware.Auth(),
				middleware.RequirePermission(c.roleSvc, model.ResourceApplication, model.ActionRead),
			},
		},
		{
			Methods: []string{"create", "update", "delete", "patch"},
			Middlewares: []gin.HandlerFunc{
				c.authMiddleware.Auth(),
				middleware.RequirePermission(c.roleSvc, model.ResourceApplication, model.ActionWrite),
			},
		},
	}
}

type ListApplicationsRequest struct {
	Namespace       string `form:"namespace"`
	SchedulingPhase string `form:"schedulingPhase"`
	HealthPhase     string `form:"healthPhase"`
	Limit           int64  `form:"limit"`
	Continue        string `form:"continue"`
}

func (c *ApplicationController) List() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		var req ListApplicationsRequest
		if err := ctx.ShouldBindQuery(&req); err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}

		result, err := c.svc.List(ctx.Request.Context(), &service.ListApplicationsRequest{
			Namespace:       req.Namespace,
			SchedulingPhase: req.SchedulingPhase,
			HealthPhase:     req.HealthPhase,
			Limit:           req.Limit,
			Continue:        req.Continue,
		})
		if err != nil {
			log.ErrorContext(ctx.Request.Context(), "failed to list applications", "err", err)
			utils.InternalError(ctx, err.Error())
			return
		}

		utils.Success(ctx, result)
	}, nil
}

func (c *ApplicationController) Get() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		namespace := ctx.Param("namespace")
		name := ctx.Param("name")
		if namespace == "" || name == "" {
			utils.BadRequest(ctx, "namespace and name are required")
			return
		}

		app, err := c.svc.Get(ctx.Request.Context(), name, namespace)
		if err != nil {
			log.ErrorContext(ctx.Request.Context(), "failed to get application", "namespace", namespace, "name", name, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}

		utils.Success(ctx, app)
	}, nil
}

func (c *ApplicationController) Create() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		var app appsv1alpha1.Application
		if err := ctx.ShouldBindJSON(&app); err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}

		if err := c.svc.Create(ctx.Request.Context(), &service.CreateApplicationRequest{
			Application: &app,
		}); err != nil {
			log.ErrorContext(ctx.Request.Context(), "failed to create application", "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}

		utils.SuccessWithMessage(ctx, "application created successfully", nil)
	}, nil
}

func (c *ApplicationController) Update() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		namespace := ctx.Param("namespace")
		name := ctx.Param("name")
		if namespace == "" || name == "" {
			utils.BadRequest(ctx, "namespace and name are required")
			return
		}

		var app appsv1alpha1.Application
		if err := ctx.ShouldBindJSON(&app); err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}

		app.Name = name
		app.Namespace = namespace

		if app.ResourceVersion == "" {
			utils.BadRequest(ctx, "resourceVersion is required for update operations")
			return
		}

		if err := c.svc.Update(ctx.Request.Context(), &service.UpdateApplicationRequest{
			Application: &app,
		}); err != nil {
			log.ErrorContext(ctx.Request.Context(), "failed to update application", "namespace", namespace, "name", name, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}

		utils.SuccessWithMessage(ctx, "application updated successfully", nil)
	}, nil
}

func (c *ApplicationController) Delete() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		namespace := ctx.Param("namespace")
		name := ctx.Param("name")
		if namespace == "" || name == "" {
			utils.BadRequest(ctx, "namespace and name are required")
			return
		}

		if err := c.svc.Delete(ctx.Request.Context(), name, namespace); err != nil {
			log.ErrorContext(ctx.Request.Context(), "failed to delete application", "namespace", namespace, "name", name, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}

		utils.SuccessWithMessage(ctx, "application deleted successfully", nil)
	}, nil
}

type SuspendRequest struct {
	Suspend bool `json:"suspend"`
}

func (c *ApplicationController) Suspend() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		namespace := ctx.Param("namespace")
		name := ctx.Param("name")
		if namespace == "" || name == "" {
			utils.BadRequest(ctx, "namespace and name are required")
			return
		}

		var req SuspendRequest
		if err := ctx.ShouldBindJSON(&req); err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}

		if err := c.svc.Suspend(ctx.Request.Context(), &service.SuspendApplicationRequest{
			Name:      name,
			Namespace: namespace,
			Suspend:   req.Suspend,
		}); err != nil {
			log.ErrorContext(ctx.Request.Context(), "failed to suspend/resume application", "namespace", namespace, "name", name, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}

		action := "resumed"
		if req.Suspend {
			action = "suspended"
		}
		utils.SuccessWithMessage(ctx, "application "+action+" successfully", nil)
	}, nil
}

type ScaleRequest struct {
	Replicas int32 `json:"replicas" binding:"required,min=0"`
}

func (c *ApplicationController) Scale() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		namespace := ctx.Param("namespace")
		name := ctx.Param("name")
		if namespace == "" || name == "" {
			utils.BadRequest(ctx, "namespace and name are required")
			return
		}

		var req ScaleRequest
		if err := ctx.ShouldBindJSON(&req); err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}

		if err := c.svc.Scale(ctx.Request.Context(), &service.ScaleApplicationRequest{
			Name:      name,
			Namespace: namespace,
			Replicas:  req.Replicas,
		}); err != nil {
			log.ErrorContext(ctx.Request.Context(), "failed to scale application", "namespace", namespace, "name", name, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}

		utils.SuccessWithMessage(ctx, "application scaled successfully", nil)
	}, nil
}

var _ client.Object = &appsv1alpha1.Application{}

func (c *ApplicationController) Patch() (gin.HandlerFunc, error) {
	return func(ctx *gin.Context) {
		namespace := ctx.Param("namespace")
		name := ctx.Param("name")
		if namespace == "" || name == "" {
			utils.BadRequest(ctx, "namespace and name are required")
			return
		}

		// Get patch data
		patchData, err := ctx.GetRawData()
		if err != nil {
			utils.BadRequest(ctx, "invalid patch data")
			return
		}

		// Execute patch
		if err := c.svc.Patch(ctx.Request.Context(), &service.PatchApplicationRequest{
			Name:      name,
			Namespace: namespace,
			Patch:     client.RawPatch(types.MergePatchType, patchData),
		}); err != nil {
			log.ErrorContext(ctx.Request.Context(), "failed to patch application", "namespace", namespace, "name", name, "err", err)
			utils.ErrorFromErr(ctx, err)
			return
		}

		utils.SuccessWithMessage(ctx, "application patched successfully", nil)
	}, nil
}
