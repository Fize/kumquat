package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/fize/kumquat/apiserver/pkg/middleware"
	"github.com/fize/kumquat/apiserver/pkg/model"
	"github.com/fize/kumquat/apiserver/pkg/service"
	"github.com/fize/kumquat/apiserver/pkg/utils"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ResourceGatewayController exposes API-owned business DTOs. Engine API types
// intentionally do not cross this HTTP boundary.
type ResourceGatewayController struct{ svc *service.ResourceGateway }

func NewResourceGatewayController(svc *service.ResourceGateway) *ResourceGatewayController {
	return &ResourceGatewayController{svc: svc}
}

func (c *ResourceGatewayController) Register(api *gin.RouterGroup, auth gin.HandlerFunc, authorize func(string, string) gin.HandlerFunc) {
	for _, resource := range []struct{ path, kind, permission string }{{"workspaces", model.ResourceWorkspace, model.ResourceWorkspace}, {"applications", model.ResourceApplication, model.ResourceApplication}} {
		group := api.Group("/"+resource.path, auth, c.Principal())
		group.GET("", authorize(resource.permission, model.ActionRead), c.list(resource.kind))
		group.POST("", authorize(resource.permission, model.ActionWrite), c.create(resource.kind))
		group.GET("/:id", authorize(resource.permission, model.ActionRead), c.get(resource.kind))
		group.PUT("/:id", authorize(resource.permission, model.ActionWrite), c.update(resource.kind))
		group.DELETE("/:id", authorize(resource.permission, model.ActionWrite), c.delete(resource.kind))
		group.POST("/:id/adopt-existing", authorize(resource.permission, model.ActionWrite), c.adoptExisting(resource.kind))
		group.GET("/:id/revisions", authorize(resource.permission, model.ActionRead), c.revisions(resource.kind))
		group.POST("/:id/rollback", authorize(resource.permission, model.ActionWrite), c.rollback(resource.kind))
		group.GET("/:id/pods", authorize(resource.permission, model.ActionRead), c.pods(resource.kind))
		group.GET("/:id/pods/:pod/log", authorize(resource.permission, model.ActionRead), c.podLog(resource.kind))
		group.GET("/:id/pods/:pod/events", authorize(resource.permission, model.ActionRead), c.podEvents(resource.kind))
	}
	apps := api.Group("/applications", auth, c.Principal(), authorize(model.ResourceApplication, model.ActionWrite))
	apps.POST("/:id/scale", c.scale)
	apps.POST("/:id/restart", c.action(c.svc.RestartApplication))
	apps.POST("/:id/rollout/pause", c.action(c.svc.PauseRollout))
	apps.POST("/:id/rollout/resume", c.action(c.svc.ResumeRollout))
	apps.POST("/:id/rollout/promote", c.action(c.svc.PromoteRollout))
	// Clusters are shared infrastructure outside the module tree: the cluster
	// permission alone decides access.
	clusters := api.Group("/clusters", auth, c.Principal())
	clusters.GET("", authorize(model.ResourceCluster, model.ActionRead), c.list(model.ResourceCluster))
	clusters.POST("", authorize(model.ResourceCluster, model.ActionWrite), c.registerCluster)
	clusters.GET("/:id", authorize(model.ResourceCluster, model.ActionRead), c.get(model.ResourceCluster))
	clusters.PUT("/:id", authorize(model.ResourceCluster, model.ActionWrite), c.updateCluster)
	clusters.DELETE("/:id", authorize(model.ResourceCluster, model.ActionWrite), c.delete(model.ResourceCluster))
	clusters.POST("/:id/adopt", authorize(model.ResourceCluster, model.ActionWrite), c.adopt)
	clusters.GET("/:id/pods", authorize(model.ResourceCluster, model.ActionRead), c.pods(model.ResourceCluster))
	clusters.GET("/:id/pods/:pod/log", authorize(model.ResourceCluster, model.ActionRead), c.podLog(model.ResourceCluster))
	clusters.GET("/:id/pods/:pod/events", authorize(model.ResourceCluster, model.ActionRead), c.podEvents(model.ResourceCluster))
	// Pods across every cluster, for finding what a node or namespace runs.
	api.GET("/pods", auth, c.Principal(), authorize(model.ResourceCluster, model.ActionRead), c.fleetPods)
	operations := api.Group("/operations", auth, c.Principal())
	operations.GET("", c.listOperations)
	operations.GET("/:id", c.operation)
	operations.POST("/:id/retry", c.retry(authorize))
}

func accepted(ctx *gin.Context, op any) {
	ctx.JSON(http.StatusAccepted, utils.Response{Code: 0, Message: "accepted", Data: op})
}

// action serves an application action that takes no request body.
func (c *ResourceGatewayController) action(fn func(context.Context, string, string) (*model.Operation, error)) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		op, err := fn(ctx.Request.Context(), ctx.Param("id"), ctx.GetHeader("Idempotency-Key"))
		if err != nil {
			c.writeError(ctx, err)
			return
		}
		accepted(ctx, op)
	}
}

func (c *ResourceGatewayController) scale(ctx *gin.Context) {
	var req struct {
		Replicas *int32 `json:"replicas" binding:"required"`
	}
	if err := ctx.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(ctx, err.Error())
		return
	}
	op, err := c.svc.ScaleApplication(ctx.Request.Context(), ctx.Param("id"), *req.Replicas, ctx.GetHeader("Idempotency-Key"))
	if err != nil {
		c.writeError(ctx, err)
		return
	}
	accepted(ctx, op)
}

func (c *ResourceGatewayController) revisions(kind string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		page, size := utils.GetPageSize(ctx)
		items, total, err := c.svc.Revisions(ctx.Request.Context(), ctx.Param("id"), kind, page, size)
		if err != nil {
			c.writeError(ctx, err)
			return
		}
		utils.PageSuccess(ctx, total, page, size, items)
	}
}

func podQuery(ctx *gin.Context) service.PodQuery {
	page, size := utils.GetPageSize(ctx)
	return service.PodQuery{
		Cluster:   ctx.Query("cluster"),
		Namespace: ctx.Query("namespace"),
		Node:      ctx.Query("node"),
		Phase:     ctx.Query("phase"),
		Name:      ctx.Query("name"),
		Page:      page,
		Size:      size,
	}
}

// pods lists the pods of an application, workspace or cluster.
func (c *ResourceGatewayController) pods(kind string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		out, err := c.svc.Pods(ctx.Request.Context(), kind, ctx.Param("id"), podQuery(ctx))
		if err != nil {
			c.writeError(ctx, err)
			return
		}
		utils.Success(ctx, out)
	}
}

// fleetPods lists pods across every cluster.
func (c *ResourceGatewayController) fleetPods(ctx *gin.Context) {
	out, err := c.svc.FleetPods(ctx.Request.Context(), podQuery(ctx))
	if err != nil {
		c.writeError(ctx, err)
		return
	}
	utils.Success(ctx, out)
}

func podRef(ctx *gin.Context) service.PodRef {
	return service.PodRef{Cluster: ctx.Query("cluster"), Namespace: ctx.Query("namespace"), Name: ctx.Param("pod")}
}

func (c *ResourceGatewayController) podLog(kind string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		tail, err := service.ParseTailLines(ctx.Query("tailLines"))
		if err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}
		out, err := c.svc.PodLog(ctx.Request.Context(), kind, ctx.Param("id"), podRef(ctx), service.PodLogQuery{
			Container: ctx.Query("container"),
			Previous:  ctx.Query("previous") == "true",
			TailLines: tail,
		})
		if err != nil {
			c.writeError(ctx, err)
			return
		}
		utils.Success(ctx, out)
	}
}

func (c *ResourceGatewayController) podEvents(kind string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		out, err := c.svc.PodEvents(ctx.Request.Context(), kind, ctx.Param("id"), podRef(ctx))
		if err != nil {
			c.writeError(ctx, err)
			return
		}
		utils.Success(ctx, out)
	}
}

func (c *ResourceGatewayController) rollback(kind string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		var req struct {
			Revision uint64 `json:"revision" binding:"required,min=1"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}
		op, err := c.svc.Rollback(ctx.Request.Context(), ctx.Param("id"), kind, req.Revision, ctx.GetHeader("Idempotency-Key"))
		if err != nil {
			c.writeError(ctx, err)
			return
		}
		accepted(ctx, op)
	}
}

// retry requires write permission on the kind of resource the operation
// changed, which is only known once the operation is loaded.
func (c *ResourceGatewayController) retry(authorize func(string, string) gin.HandlerFunc) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		op, err := c.svc.Operation(ctx.Request.Context(), ctx.Param("id"))
		if err != nil {
			c.writeError(ctx, err)
			return
		}
		if authorize(op.ResourceKind, model.ActionWrite)(ctx); ctx.IsAborted() {
			return
		}
		retried, err := c.svc.RetryOperation(ctx.Request.Context(), op.ID)
		if err != nil {
			c.writeError(ctx, err)
			return
		}
		accepted(ctx, retried)
	}
}

func (c *ResourceGatewayController) adoptExisting(kind string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		var req struct {
			ProjectID   string `json:"projectId"`
			WorkspaceID string `json:"workspaceId"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}
		in := service.ResourceInput{ProjectID: req.ProjectID, WorkspaceID: req.WorkspaceID}
		op, err := c.svc.AdoptExisting(ctx.Request.Context(), ctx.Param("id"), kind, in, ctx.GetHeader("Idempotency-Key"))
		if err != nil {
			c.writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusAccepted, utils.Response{Code: 0, Message: "accepted", Data: op})
	}
}

// Principal derives the durable business scope exactly once per request.
func (c *ResourceGatewayController) Principal() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		p, err := c.svc.PrincipalForUser(ctx.Request.Context(), middleware.GetUserID(ctx))
		if err != nil {
			if errors.Is(err, service.ErrUnknownUser) || errors.Is(err, service.ErrUserDisabled) {
				utils.Unauthorized(ctx, err.Error())
			} else if errors.Is(err, service.ErrForbidden) {
				utils.Forbidden(ctx, err.Error())
			} else {
				utils.InternalError(ctx, "failed to resolve actor scope")
			}
			ctx.Abort()
			return
		}
		ctx.Request = ctx.Request.WithContext(service.ContextWithPrincipal(ctx.Request.Context(), p))
		ctx.Next()
	}
}

func (c *ResourceGatewayController) list(kind string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		items, err := c.svc.List(ctx.Request.Context(), kind)
		if err != nil {
			utils.InternalError(ctx, err.Error())
			return
		}
		utils.Success(ctx, gin.H{"items": items})
	}
}
func (c *ResourceGatewayController) get(kind string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		item, err := c.svc.Get(ctx.Request.Context(), ctx.Param("id"), kind)
		if err != nil {
			c.writeError(ctx, err)
			return
		}
		utils.Success(ctx, item)
	}
}
func (c *ResourceGatewayController) create(kind string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		var in service.ResourceInput
		if err := ctx.ShouldBindJSON(&in); err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}
		op, err := c.svc.Create(ctx.Request.Context(), kind, in, ctx.GetHeader("Idempotency-Key"))
		if err != nil {
			c.writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusAccepted, utils.Response{Code: 0, Message: "accepted", Data: op})
	}
}
func (c *ResourceGatewayController) update(kind string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		var in service.ResourceInput
		if err := ctx.ShouldBindJSON(&in); err != nil {
			utils.BadRequest(ctx, err.Error())
			return
		}
		op, err := c.svc.Update(ctx.Request.Context(), ctx.Param("id"), kind, in, ctx.GetHeader("Idempotency-Key"))
		if err != nil {
			c.writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusAccepted, utils.Response{Code: 0, Message: "accepted", Data: op})
	}
}
func (c *ResourceGatewayController) delete(kind string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		op, err := c.svc.Delete(ctx.Request.Context(), ctx.Param("id"), kind, ctx.GetHeader("Idempotency-Key"))
		if err != nil {
			c.writeError(ctx, err)
			return
		}
		ctx.JSON(http.StatusAccepted, utils.Response{Code: 0, Message: "accepted", Data: op})
	}
}

func (c *ResourceGatewayController) adopt(ctx *gin.Context) {
	op, err := c.svc.AdoptCluster(ctx.Request.Context(), ctx.Param("id"), ctx.GetHeader("Idempotency-Key"))
	if err != nil {
		c.writeError(ctx, err)
		return
	}
	ctx.JSON(http.StatusAccepted, utils.Response{Code: 0, Message: "accepted", Data: op})
}

// registerCluster registers a remote cluster that Engine dials (Hub mode).
// Agent-registered Edge clusters are discovered instead and adopted.
func (c *ResourceGatewayController) registerCluster(ctx *gin.Context) {
	var in service.ClusterRegistration
	if err := ctx.ShouldBindJSON(&in); err != nil {
		utils.BadRequest(ctx, err.Error())
		return
	}
	op, err := c.svc.RegisterCluster(ctx.Request.Context(), in, ctx.GetHeader("Idempotency-Key"))
	if err != nil {
		c.writeError(ctx, err)
		return
	}
	ctx.JSON(http.StatusAccepted, utils.Response{Code: 0, Message: "accepted", Data: op})
}
func (c *ResourceGatewayController) updateCluster(ctx *gin.Context) {
	var in service.ClusterUpdate
	if err := ctx.ShouldBindJSON(&in); err != nil {
		utils.BadRequest(ctx, err.Error())
		return
	}
	op, err := c.svc.UpdateCluster(ctx.Request.Context(), ctx.Param("id"), in, ctx.GetHeader("Idempotency-Key"))
	if err != nil {
		c.writeError(ctx, err)
		return
	}
	ctx.JSON(http.StatusAccepted, utils.Response{Code: 0, Message: "accepted", Data: op})
}
func (c *ResourceGatewayController) operation(ctx *gin.Context) {
	op, err := c.svc.Operation(ctx.Request.Context(), ctx.Param("id"))
	if err != nil {
		c.writeError(ctx, err)
		return
	}
	utils.Success(ctx, op)
}
func (c *ResourceGatewayController) listOperations(ctx *gin.Context) {
	page, size := utils.GetPageSize(ctx)
	if actor := ctx.Query("actor"); actor != "" && actor != "me" {
		utils.BadRequest(ctx, "actor must be me")
		return
	}
	filter := service.OperationFilter{ResourceID: ctx.Query("resourceId"), State: ctx.Query("state"), Kind: ctx.Query("kind"), Action: ctx.Query("action"), Mine: ctx.Query("actor") == "me"}
	ops, total, err := c.svc.ListOperations(ctx.Request.Context(), filter, page, size)
	if err != nil {
		c.writeError(ctx, err)
		return
	}
	utils.PageSuccess(ctx, total, page, size, ops)
}
func (c *ResourceGatewayController) writeError(ctx *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrForbidden):
		utils.Forbidden(ctx, err.Error())
	case errors.Is(err, service.ErrIdempotencyConflict):
		utils.Conflict(ctx, err.Error())
	case errors.Is(err, service.ErrClusterExists), errors.Is(err, service.ErrClusterNotRegistered), errors.Is(err, service.ErrClusterNotAwaitingAdoption),
		errors.Is(err, service.ErrClusterInUse), errors.Is(err, service.ErrClusterAgentRunning), errors.Is(err, service.ErrClusterCredentialsNotOwned):
		utils.Conflict(ctx, err.Error())
	case errors.Is(err, service.ErrParentImmutable), errors.Is(err, service.ErrWorkspaceNamespaceInUse), errors.Is(err, service.ErrConcurrentModification), errors.Is(err, service.ErrParentUnavailable):
		utils.Conflict(ctx, err.Error())
	case errors.Is(err, service.ErrNotAPIManaged), errors.Is(err, service.ErrScaleUnsupported), errors.Is(err, service.ErrNoRolloutStrategy),
		errors.Is(err, service.ErrRolloutPaused), errors.Is(err, service.ErrRolloutNotPaused), errors.Is(err, service.ErrNothingToPromote),
		errors.Is(err, service.ErrRevisionIsCurrent), errors.Is(err, service.ErrOperationNotRetryable), errors.Is(err, service.ErrOperationSuperseded),
		errors.Is(err, service.ErrOperationInProgress):
		utils.Conflict(ctx, err.Error())
	case errors.Is(err, service.ErrPodsUnavailable):
		utils.Error(ctx, http.StatusServiceUnavailable, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, service.ErrRevisionNotFound), errors.Is(err, service.ErrPodNotFound):
		utils.NotFound(ctx, err.Error())
	case errors.Is(err, gorm.ErrRecordNotFound):
		utils.NotFound(ctx, "resource not found")
	case contains(err.Error(), "immutable"), contains(err.Error(), "cannot delete"), contains(err.Error(), "awaiting adoption"), contains(err.Error(), "unsupported Engine"):
		utils.Conflict(ctx, err.Error())
	default:
		utils.BadRequest(ctx, err.Error())
	}
}
func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
