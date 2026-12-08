package middleware

import (
	"testing"
	"time"

	"github.com/fize/kumquat/apiserver/pkg/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"net/http"
	"net/http/httptest"
)

func TestAuthMiddleware_Auth_MissingHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	jwtSvc := service.NewJWTService("test-secret", time.Hour, 10*time.Minute)
	m := NewAuthMiddleware(jwtSvc)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	handler := m.Auth()
	handler(c)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.True(t, c.IsAborted())
}

func TestAuthMiddleware_Auth_InvalidFormat(t *testing.T) {
	gin.SetMode(gin.TestMode)
	jwtSvc := service.NewJWTService("test-secret", time.Hour, 10*time.Minute)
	m := NewAuthMiddleware(jwtSvc)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	c.Request.Header.Set("Authorization", "InvalidFormat")

	handler := m.Auth()
	handler(c)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.True(t, c.IsAborted())
}

func TestAuthMiddleware_Auth_InvalidToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	jwtSvc := service.NewJWTService("test-secret", time.Hour, 10*time.Minute)
	m := NewAuthMiddleware(jwtSvc)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	c.Request.Header.Set("Authorization", "Bearer invalid-token")

	handler := m.Auth()
	handler(c)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.True(t, c.IsAborted())
}

func TestAuthMiddleware_Auth_ValidToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	jwtSvc := service.NewJWTService("test-secret", time.Hour, 10*time.Minute)
	m := NewAuthMiddleware(jwtSvc)

	token, err := jwtSvc.GenerateToken("user_0a1b2c", "testuser")
	if err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	c.Request.Header.Set("Authorization", "Bearer "+token)

	handler := m.Auth()
	handler(c)

	assert.False(t, c.IsAborted())
	assert.Equal(t, "user_0a1b2c", GetUserID(c))
	assert.Equal(t, "testuser", c.GetString(ContextKeyUsername))
}

// RequirePermission must never fall back to the trusted internal principal
// when a route forgot to resolve the request principal.
func TestRequirePermissionFailsClosedWithoutPrincipal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	RequirePermission(nil, "user", "read")(c)

	assert.True(t, c.IsAborted())
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}
