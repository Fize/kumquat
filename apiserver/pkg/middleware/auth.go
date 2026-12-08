package middleware

import (
	"strings"

	"github.com/fize/kumquat/apiserver/pkg/service"
	"github.com/fize/kumquat/apiserver/pkg/utils"
	"github.com/gin-gonic/gin"
)

const (
	// ContextKeyUserID holds the authenticated user's public ID ("user_…").
	ContextKeyUserID   = "userId"
	ContextKeyUsername = "username"
)

type AuthMiddleware struct {
	jwtService *service.JWTService
}

func NewAuthMiddleware(jwtService *service.JWTService) *AuthMiddleware {
	return &AuthMiddleware{jwtService: jwtService}
}

// Auth authenticates the bearer token. It establishes identity only; role,
// permissions and module scope are resolved from the database by the
// principal middleware on every request, so changes take effect immediately.
func (m *AuthMiddleware) Auth() gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			utils.Unauthorized(c, "missing authorization header")
			c.Abort()
			return
		}

		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) != 2 || strings.ToLower(parts[0]) != "bearer" {
			utils.Unauthorized(c, "invalid authorization header format")
			c.Abort()
			return
		}

		claims, err := m.jwtService.ParseToken(parts[1])
		if err != nil || claims.UserID == "" {
			utils.Unauthorized(c, "invalid or expired token")
			c.Abort()
			return
		}

		c.Set(ContextKeyUserID, claims.UserID)
		c.Set(ContextKeyUsername, claims.Username)

		c.Next()
	}
}

// GetUserID returns the authenticated user's public ID.
func GetUserID(c *gin.Context) string {
	if v, exists := c.Get(ContextKeyUserID); exists {
		if id, ok := v.(string); ok {
			return id
		}
	}
	return ""
}

// RequirePermission evaluates the role permission table for the request
// principal. It must run after the principal middleware; a missing principal
// is a routing defect and fails closed.
func RequirePermission(roleService *service.RoleService, resource, action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		principal, ok := service.RequestPrincipal(c.Request.Context())
		if !ok {
			utils.InternalError(c, "request principal was not resolved")
			c.Abort()
			return
		}
		allowed, err := roleService.CheckPermission(c.Request.Context(), principal.RoleID, resource, action)
		if err != nil {
			utils.InternalError(c, "permission check failed")
			c.Abort()
			return
		}
		if !allowed {
			utils.Forbidden(c, "insufficient permissions")
			c.Abort()
			return
		}
		c.Next()
	}
}
