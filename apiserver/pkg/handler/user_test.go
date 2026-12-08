package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fize/kumquat/apiserver/internal/testdb"
	"github.com/fize/kumquat/apiserver/pkg/middleware"
	"github.com/fize/kumquat/apiserver/pkg/model"
	"github.com/fize/kumquat/apiserver/pkg/repository"
	"github.com/fize/kumquat/apiserver/pkg/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type userTestEnv struct {
	router     *gin.Engine
	db         *gorm.DB
	adminToken string
	roles      map[string]model.Role
}

// setupUserTest mounts the user routes exactly as production does: auth,
// database-backed principal, permission table, handler.
func setupUserTest(t *testing.T) *userTestEnv {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Role{}, &model.Permission{}, &model.Module{}, &model.Project{}))

	roleRepo := repository.NewRoleRepository(db)
	roleSvc := service.NewRoleService(roleRepo, db)
	require.NoError(t, roleSvc.InitRoles())
	roles := map[string]model.Role{}
	var all []model.Role
	require.NoError(t, db.Find(&all).Error)
	for _, r := range all {
		roles[r.Name] = r
	}

	jwtSvc := service.NewJWTService("test-secret", time.Hour, 10*time.Minute)
	auth := middleware.NewAuthMiddleware(jwtSvc)
	admin := &model.User{Username: "admin", Email: "admin@example.com", RoleID: roles[model.RoleAdmin].ID}
	admin.SetPassword("admin123")
	require.NoError(t, db.Create(admin).Error)
	token, err := jwtSvc.GenerateToken(admin.PublicID, admin.Username)
	require.NoError(t, err)

	ctrl := NewUserController(service.NewUserService(repository.NewUserRepository(db), roleRepo, db), roleSvc, auth)
	router := gin.New()
	mount := func(action string, h func() (gin.HandlerFunc, error)) []gin.HandlerFunc {
		handler, err := h()
		require.NoError(t, err)
		return []gin.HandlerFunc{auth.Auth(), testPrincipal(db), middleware.RequirePermission(roleSvc, model.ResourceUser, action), handler}
	}
	router.GET("/api/v1/users", mount(model.ActionRead, ctrl.List)...)
	router.POST("/api/v1/users", mount(model.ActionWrite, ctrl.Create)...)
	router.GET("/api/v1/users/:id", mount(model.ActionRead, ctrl.Get)...)
	router.PUT("/api/v1/users/:id", mount(model.ActionWrite, ctrl.Update)...)
	router.DELETE("/api/v1/users/:id", mount(model.ActionWrite, ctrl.Delete)...)
	return &userTestEnv{router: router, db: db, adminToken: token, roles: roles}
}

func (e *userTestEnv) do(t *testing.T, method, path, token string, body interface{}) (int, map[string]interface{}) {
	t.Helper()
	var payload *bytes.Buffer
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		payload = bytes.NewBuffer(raw)
	} else {
		payload = &bytes.Buffer{}
	}
	req := httptest.NewRequest(method, path, payload)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	return w.Code, resp
}

func (e *userTestEnv) createUser(t *testing.T, username string, role string) *model.User {
	u := &model.User{Username: username, Email: username + "@example.com", RoleID: e.roles[role].ID}
	u.SetPassword("password123")
	require.NoError(t, e.db.Create(u).Error)
	return u
}

func TestUserRoutes_RequireAuthentication(t *testing.T) {
	env := setupUserTest(t)
	code, _ := env.do(t, http.MethodGet, "/api/v1/users", "", nil)
	assert.Equal(t, http.StatusUnauthorized, code)
}

func TestUserRoutes_ListAndGetExposeOnlyPublicIDs(t *testing.T) {
	env := setupUserTest(t)
	user := env.createUser(t, "testuser", model.RoleMember)

	code, resp := env.do(t, http.MethodGet, "/api/v1/users?page=1&size=10", env.adminToken, nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, float64(2), resp["data"].(map[string]interface{})["total"])

	code, resp = env.do(t, http.MethodGet, "/api/v1/users/"+user.PublicID, env.adminToken, nil)
	require.Equal(t, http.StatusOK, code)
	data := resp["data"].(map[string]interface{})
	assert.Equal(t, user.PublicID, data["id"])
	assert.Equal(t, env.roles[model.RoleMember].PublicID, data["roleId"])
	for _, key := range []string{"role_id", "module_id", "created_at"} {
		assert.NotContains(t, data, key)
	}

	code, _ = env.do(t, http.MethodGet, "/api/v1/users/user_missing", env.adminToken, nil)
	assert.Equal(t, http.StatusNotFound, code)
}

func TestUserRoutes_CreateWithPublicReferences(t *testing.T) {
	env := setupUserTest(t)
	module := model.Module{Name: "pay"}
	require.NoError(t, env.db.Create(&module).Error)

	code, resp := env.do(t, http.MethodPost, "/api/v1/users", env.adminToken, map[string]interface{}{
		"username": "newuser", "email": "new@example.com", "password": "password123", "nickname": "New User",
		"roleId": env.roles[model.RoleMember].PublicID, "moduleId": module.PublicID,
	})
	require.Equal(t, http.StatusOK, code, resp)
	data := resp["data"].(map[string]interface{})
	assert.Regexp(t, `^user_[a-f0-9]+$`, data["id"])
	assert.Equal(t, module.PublicID, data["moduleId"])

	code, _ = env.do(t, http.MethodPost, "/api/v1/users", env.adminToken, map[string]string{"username": "partial"})
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = env.do(t, http.MethodPost, "/api/v1/users", env.adminToken, map[string]interface{}{
		"username": "newuser", "email": "other@example.com", "password": "password123", "roleId": env.roles[model.RoleGuest].PublicID,
	})
	assert.Equal(t, http.StatusConflict, code)
	code, _ = env.do(t, http.MethodPost, "/api/v1/users", env.adminToken, map[string]interface{}{
		"username": "ghost", "email": "ghost@example.com", "password": "password123", "roleId": "role_missing",
	})
	assert.Equal(t, http.StatusNotFound, code)
}

func TestUserRoutes_UpdateAndDelete(t *testing.T) {
	env := setupUserTest(t)
	user := env.createUser(t, "testuser", model.RoleMember)

	code, resp := env.do(t, http.MethodPut, "/api/v1/users/"+user.PublicID, env.adminToken, map[string]interface{}{
		"nickname": "Updated Name", "roleId": env.roles[model.RoleGuest].PublicID,
	})
	require.Equal(t, http.StatusOK, code, resp)
	assert.Equal(t, env.roles[model.RoleGuest].PublicID, resp["data"].(map[string]interface{})["roleId"])

	code, _ = env.do(t, http.MethodPut, "/api/v1/users/user_missing", env.adminToken, map[string]string{"nickname": "x"})
	assert.Equal(t, http.StatusNotFound, code)

	code, _ = env.do(t, http.MethodDelete, "/api/v1/users/"+user.PublicID, env.adminToken, nil)
	assert.Equal(t, http.StatusOK, code)
	code, _ = env.do(t, http.MethodDelete, "/api/v1/users/user_missing", env.adminToken, nil)
	assert.Equal(t, http.StatusNotFound, code)
}

// The guest role only holds read permissions, so writes are refused by the
// permission table rather than by a hard-coded role name.
func TestUserRoutes_PermissionTableGatesWrites(t *testing.T) {
	env := setupUserTest(t)
	module := model.Module{Name: "pay"}
	require.NoError(t, env.db.Create(&module).Error)
	guest := env.createUser(t, "guest", model.RoleGuest)
	require.NoError(t, env.db.Model(guest).Update("module_id", module.ID).Error)
	token, err := service.NewJWTService("test-secret", time.Hour, time.Minute).GenerateToken(guest.PublicID, guest.Username)
	require.NoError(t, err)

	code, _ := env.do(t, http.MethodGet, "/api/v1/users", token, nil)
	assert.Equal(t, http.StatusOK, code)
	code, _ = env.do(t, http.MethodDelete, "/api/v1/users/"+guest.PublicID, token, nil)
	assert.Equal(t, http.StatusForbidden, code)
}
