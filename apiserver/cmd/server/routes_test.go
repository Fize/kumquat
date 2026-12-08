package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/fize/kumquat/apiserver/internal/testdb"
	"github.com/fize/kumquat/apiserver/pkg/handler"
	"github.com/fize/kumquat/apiserver/pkg/middleware"
	"github.com/fize/kumquat/apiserver/pkg/migration"
	"github.com/fize/kumquat/apiserver/pkg/model"
	"github.com/fize/kumquat/apiserver/pkg/repository"
	"github.com/fize/kumquat/apiserver/pkg/service"
	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"
)

func TestRegisteredBusinessRoutesMatchStableAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	if err := migration.Migrate(db); err != nil {
		t.Fatal(err)
	}
	users := repository.NewUserRepository(db)
	roles := repository.NewRoleRepository(db)
	modules := repository.NewModuleRepository(db)
	projects := repository.NewProjectRepository(db)
	roleSvc := service.NewRoleService(roles, db)
	if err := roleSvc.InitRoles(); err != nil {
		t.Fatal(err)
	}
	jwt := service.NewJWTService("test-only-secret", time.Hour, time.Minute)
	auth := service.NewAuthService(users, roles, jwt, db)
	authMw := middleware.NewAuthMiddleware(jwt)
	clusterSvc := service.NewClusterService(nil, db)
	clusterCtrl := handler.NewClusterController(clusterSvc, roleSvc, authMw)
	engine := gin.New()
	registerRoutes(engine, db, auth, service.NewUserService(users, roles, db), service.NewModuleService(modules, db), service.NewProjectService(projects, db), roleSvc, authMw, service.NewResourceGateway(db, nil), clusterCtrl)
	want := map[string]bool{
		"POST /api/v1/applications": false, "GET /api/v1/applications/:id": false,
		"POST /api/v1/workspaces": false, "POST /api/v1/clusters/:id/adopt": false,
		"GET /api/v1/clusters/:id/addons": false, "PUT /api/v1/clusters/:id/addons": false,
		"GET /api/v1/operations/:id": false, "GET /api/v1/operations": false,
	}
	for _, route := range engine.Routes() {
		key := route.Method + " " + route.Path
		if _, ok := want[key]; ok {
			want[key] = true
		}
		if route.Path == "/api/v1/applications/:namespace/:name" {
			t.Fatal("legacy Engine-shaped application route must not be registered")
		}
	}
	for route, found := range want {
		if !found {
			t.Errorf("missing route %s", route)
		}
	}
}

func TestLoadConfigAppliesSQLSecretEnvironmentOverrides(t *testing.T) {
	t.Setenv("KUMQUAT_API_JWT_SECRET", "test-jwt")
	t.Setenv("KUMQUAT_API_SQL_TYPE", "mysql")
	t.Setenv("KUMQUAT_API_SQL_HOST", "mysql.api.svc:3306")
	t.Setenv("KUMQUAT_API_SQL_USER", "kumquat")
	t.Setenv("KUMQUAT_API_SQL_PASSWORD", "secret")
	t.Setenv("KUMQUAT_API_SQL_DB", "kumquat")
	t.Setenv("KUMQUAT_API_SQL_MAX_IDLE_CONNS", "7")
	t.Setenv("KUMQUAT_API_SQL_MAX_OPEN_CONNS", "13")

	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SQL.Type != "mysql" || cfg.SQL.Host != "mysql.api.svc:3306" || cfg.SQL.User != "kumquat" || cfg.SQL.Password != "secret" || cfg.SQL.DB != "kumquat" {
		t.Fatalf("SQL environment overrides not applied: %#v", cfg.SQL)
	}
	if cfg.SQL.MaxIdleConns != 7 || cfg.SQL.MaxOpenConns != 13 {
		t.Fatalf("SQL pool overrides not applied: %#v", cfg.SQL)
	}
}

func TestNonAdminAdministrativeReadsAreDurablyModuleScoped(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	if err := migration.Migrate(db); err != nil {
		t.Fatal(err)
	}
	roles := repository.NewRoleRepository(db)
	roleSvc := service.NewRoleService(roles, db)
	if err := roleSvc.InitRoles(); err != nil {
		t.Fatal(err)
	}
	var guestRole model.Role
	if err := db.Where("name = ?", model.RoleGuest).First(&guestRole).Error; err != nil {
		t.Fatal(err)
	}
	rootA := model.Module{Name: "team-a"}
	rootB := model.Module{Name: "team-b"}
	if err := db.Create(&rootA).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&rootB).Error; err != nil {
		t.Fatal(err)
	}
	childA := model.Module{Name: "child-a", ParentID: &rootA.ID}
	if err := db.Create(&childA).Error; err != nil {
		t.Fatal(err)
	}
	projectA := model.Project{Name: "project-a", ModuleID: rootA.ID}
	projectB := model.Project{Name: "project-b", ModuleID: rootB.ID}
	if err := db.Omit("config").Create(&projectA).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Omit("config").Create(&projectB).Error; err != nil {
		t.Fatal(err)
	}
	userA := model.User{Username: "guest-a", Email: "a@example.test", Password: "password", RoleID: guestRole.ID, ModuleID: &rootA.ID}
	userB := model.User{Username: "guest-b", Email: "b@example.test", Password: "password", RoleID: guestRole.ID, ModuleID: &rootB.ID}
	if err := db.Create(&userA).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&userB).Error; err != nil {
		t.Fatal(err)
	}
	users := repository.NewUserRepository(db)
	modules := repository.NewModuleRepository(db)
	projects := repository.NewProjectRepository(db)
	jwt := service.NewJWTService("scope-secret", time.Hour, time.Minute)
	token, err := jwt.GenerateToken(userA.PublicID, userA.Username)
	if err != nil {
		t.Fatal(err)
	}
	authMw := middleware.NewAuthMiddleware(jwt)
	clusterSvc := service.NewClusterService(nil, db)
	clusterCtrl := handler.NewClusterController(clusterSvc, roleSvc, authMw)
	engine := gin.New()
	registerRoutes(engine, db, service.NewAuthService(users, roles, jwt, db), service.NewUserService(users, roles, db), service.NewModuleService(modules, db), service.NewProjectService(projects, db), roleSvc, authMw, service.NewResourceGateway(db, nil), clusterCtrl)

	request := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, req)
		return res
	}
	for _, path := range []string{"/api/v1/modules/" + rootB.PublicID, "/api/v1/modules/" + rootB.PublicID + "/children", "/api/v1/projects/" + projectB.PublicID, "/api/v1/projects/module/" + rootB.PublicID, "/api/v1/users/" + userB.PublicID} {
		if got := request(path); got.Code != http.StatusForbidden {
			t.Errorf("%s status=%d body=%s", path, got.Code, got.Body.String())
		}
	}
	for _, path := range []string{"/api/v1/modules", "/api/v1/projects", "/api/v1/users"} {
		got := request(path)
		if got.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, got.Code, got.Body.String())
		}
		var payload map[string]interface{}
		if err := json.Unmarshal(got.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		encoded := got.Body.String()
		if strings.Contains(encoded, rootB.PublicID) || strings.Contains(encoded, projectB.PublicID) || strings.Contains(encoded, userB.Username) {
			t.Errorf("%s leaked cross-module data: %s", path, encoded)
		}
	}
	// The permission table is the only gate: the guest preset grants *:read,
	// so roles and the (module-less, shared) cluster inventory are readable.
	for path, want := range map[string]int{"/api/v1/roles": http.StatusOK, "/api/v1/clusters": http.StatusOK, "/api/v1/clusters/cluster_missing": http.StatusNotFound} {
		if got := request(path); got.Code != want {
			t.Errorf("guest route %s status=%d want=%d body=%s", path, got.Code, want, got.Body.String())
		}
	}
	for _, op := range []model.Operation{
		{ID: "op_own", ActorID: userA.ID, ModulePublicID: rootA.PublicID, ResourceID: "application_own", Action: "apply", State: "pending"},
		{ID: "op_other", ActorID: userB.ID, ModulePublicID: rootA.PublicID, ResourceID: "application_other", Action: "apply", State: "pending"},
		{ID: "op_outside", ActorID: userA.ID, ModulePublicID: rootB.PublicID, ResourceID: "application_outside", Action: "apply", State: "pending"},
	} {
		op.IdempotencyKey = op.ID
		op.Route = "/test"
		op.Fingerprint = op.ID
		if err := db.Create(&op).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Operations are visible by module scope regardless of who submitted them.
	for path, want := range map[string]int{"/api/v1/operations/op_own": http.StatusOK, "/api/v1/operations/op_other": http.StatusOK, "/api/v1/operations/op_outside": http.StatusNotFound} {
		if got := request(path); got.Code != want {
			t.Errorf("operation route %s status=%d want=%d", path, got.Code, want)
		}
	}
	listed := request("/api/v1/operations?page=1&size=10")
	var opPage struct {
		Data struct {
			Total int64                    `json:"total"`
			List  []map[string]interface{} `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &opPage); err != nil || listed.Code != http.StatusOK {
		t.Fatalf("operation list status=%d body=%s", listed.Code, listed.Body.String())
	}
	if opPage.Data.Total != 2 || strings.Contains(listed.Body.String(), "op_outside") {
		t.Fatalf("operation list leaked or omitted data: %s", listed.Body.String())
	}
	if filtered := request("/api/v1/operations?resourceId=application_other"); !strings.Contains(filtered.Body.String(), "op_other") || strings.Contains(filtered.Body.String(), "op_own") {
		t.Fatalf("operation resource filter: %s", filtered.Body.String())
	}
	for _, resource := range []model.ResourceRecord{
		{ID: "application_own", Name: "own-application", Kind: model.ResourceApplication, ModulePublicID: rootA.PublicID, DesiredJSON: "{}", ObservedJSON: "{}"},
		{ID: "application_outside", Name: "outside-application", Kind: model.ResourceApplication, ModulePublicID: rootB.PublicID, DesiredJSON: "{}", ObservedJSON: "{}"},
	} {
		if err := db.Create(&resource).Error; err != nil {
			t.Fatal(err)
		}
	}
	if got := request("/api/v1/applications"); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "application_own") || strings.Contains(got.Body.String(), "application_outside") {
		t.Fatalf("application scope leaked or omitted data: status=%d body=%s", got.Code, got.Body.String())
	}
	if got := request("/api/v1/applications/application_outside"); got.Code != http.StatusNotFound {
		t.Errorf("cross-module application status=%d", got.Code)
	}
	me := request("/api/v1/auth/me")
	if me.Code != http.StatusOK || !strings.Contains(me.Body.String(), `"resource":"*","action":"read","effect":"allow"`) || !strings.Contains(me.Body.String(), `"id":"`+userA.PublicID+`"`) {
		t.Fatalf("effective permissions are missing: %s", me.Body.String())
	}
	var memberRole model.Role
	if err := db.Where("name = ?", model.RoleMember).First(&memberRole).Error; err != nil {
		t.Fatal(err)
	}
	member := model.User{Username: "member-a", Email: "member-a@example.test", Password: "password", RoleID: memberRole.ID, ModuleID: &rootA.ID}
	if err := db.Create(&member).Error; err != nil {
		t.Fatal(err)
	}
	memberToken, err := jwt.GenerateToken(member.PublicID, member.Username)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/clusters"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+memberToken)
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, req)
		if res.Code != http.StatusForbidden {
			t.Errorf("member restricted route %s status=%d", path, res.Code)
		}
	}
	crossBody := `{"name":"outside-workspace","projectId":"` + projectB.PublicID + `","desired":{"workspace":{"namespace":"outside-workspace"}}}`
	crossReq := httptest.NewRequest(http.MethodPost, "/api/v1/workspaces", strings.NewReader(crossBody))
	crossReq.Header.Set("Authorization", "Bearer "+memberToken)
	crossReq.Header.Set("Content-Type", "application/json")
	crossRes := httptest.NewRecorder()
	engine.ServeHTTP(crossRes, crossReq)
	if crossRes.Code == http.StatusAccepted {
		t.Fatal("member created a workspace in a sibling module")
	}
	// member holds project:* — now effective — but only inside its subtree.
	memberDo := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+memberToken)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, req)
		return res
	}
	if got := memberDo(http.MethodPost, "/api/v1/projects", `{"name":"member-project","moduleId":"`+childA.PublicID+`"}`); got.Code != http.StatusOK {
		t.Errorf("member project create in scope status=%d body=%s", got.Code, got.Body.String())
	}
	if got := memberDo(http.MethodPost, "/api/v1/projects", `{"name":"rogue","moduleId":"`+rootB.PublicID+`"}`); got.Code != http.StatusForbidden {
		t.Errorf("member project create outside scope status=%d", got.Code)
	}
	if got := memberDo(http.MethodDelete, "/api/v1/projects/"+projectB.PublicID, ""); got.Code != http.StatusForbidden {
		t.Errorf("member project delete outside scope status=%d", got.Code)
	}
	if got := memberDo(http.MethodPost, "/api/v1/modules", `{"name":"rogue","parentId":"`+rootA.PublicID+`"}`); got.Code != http.StatusForbidden {
		t.Errorf("member lacks module:write, status=%d", got.Code)
	}

	var adminRole model.Role
	if err := db.Where("name = ?", model.RoleAdmin).First(&adminRole).Error; err != nil {
		t.Fatal(err)
	}
	admin := model.User{Username: "admin", Email: "admin@example.test", Password: "password", RoleID: adminRole.ID}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	adminToken, err := jwt.GenerateToken(admin.PublicID, admin.Username)
	if err != nil {
		t.Fatal(err)
	}
	adminRequest := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+adminToken)
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, req)
		return res
	}
	// Roles are resolved per request, never from the token: demotion is
	// immediate even though the token is unchanged.
	if err := db.Model(&admin).Update("role_id", guestRole.ID).Error; err != nil {
		t.Fatal(err)
	}
	demoted := httptest.NewRequest(http.MethodPost, "/api/v1/modules", strings.NewReader(`{"name":"after-demotion"}`))
	demoted.Header.Set("Authorization", "Bearer "+adminToken)
	demoted.Header.Set("Content-Type", "application/json")
	demotedRes := httptest.NewRecorder()
	engine.ServeHTTP(demotedRes, demoted)
	if demotedRes.Code != http.StatusForbidden {
		t.Errorf("demoted admin's token on module create status=%d", demotedRes.Code)
	}
	if err := db.Model(&admin).Update("role_id", adminRole.ID).Error; err != nil {
		t.Fatal(err)
	}
	children := adminRequest("/api/v1/modules/" + rootA.PublicID + "/children")
	if children.Code != http.StatusOK {
		t.Fatalf("children status=%d body=%s", children.Code, children.Body.String())
	}
	var childEnvelope struct {
		Data []map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(children.Body.Bytes(), &childEnvelope); err != nil {
		t.Fatal(err)
	}
	if len(childEnvelope.Data) < 1 || childEnvelope.Data[0]["parentId"] != rootA.PublicID {
		t.Fatalf("children producer=%s", children.Body.String())
	}
	if _, snake := childEnvelope.Data[0]["parent_id"]; snake {
		t.Fatalf("snake_case parent_id leaked: %s", children.Body.String())
	}
	permissions := adminRequest("/api/v1/roles/" + guestRole.PublicID + "/permissions")
	if permissions.Code != http.StatusOK {
		t.Fatalf("permissions status=%d body=%s", permissions.Code, permissions.Body.String())
	}
	var permissionEnvelope struct {
		Data struct {
			Permissions []map[string]interface{} `json:"permissions"`
		} `json:"data"`
	}
	if err := json.Unmarshal(permissions.Body.Bytes(), &permissionEnvelope); err != nil {
		t.Fatal(err)
	}
	for _, permission := range permissionEnvelope.Data.Permissions {
		if len(permission) != 3 || permission["resource"] == nil || permission["action"] == nil || permission["effect"] == nil {
			t.Fatalf("permission producer violates PermissionDTO: %s", permissions.Body.String())
		}
		for _, forbidden := range []string{"id", "role_id", "created_at", "updated_at", "role"} {
			if _, ok := permission[forbidden]; ok {
				t.Fatalf("forbidden permission field %q: %s", forbidden, permissions.Body.String())
			}
		}
	}
}

func TestRegisteredAPIV1RoutesMatchOpenAPIContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	if err := migration.Migrate(db); err != nil {
		t.Fatal(err)
	}
	users := repository.NewUserRepository(db)
	roles := repository.NewRoleRepository(db)
	modules := repository.NewModuleRepository(db)
	projects := repository.NewProjectRepository(db)
	roleSvc := service.NewRoleService(roles, db)
	if err := roleSvc.InitRoles(); err != nil {
		t.Fatal(err)
	}
	jwt := service.NewJWTService("test-only-secret", time.Hour, time.Minute)
	auth := service.NewAuthService(users, roles, jwt, db)
	authMw := middleware.NewAuthMiddleware(jwt)
	clusterSvc := service.NewClusterService(nil, db)
	clusterCtrl := handler.NewClusterController(clusterSvc, roleSvc, authMw)
	engine := gin.New()
	registerRoutes(engine, db, auth, service.NewUserService(users, roles, db), service.NewModuleService(modules, db), service.NewProjectService(projects, db), roleSvc, authMw, service.NewResourceGateway(db, nil), clusterCtrl)

	runtimeRoutes := make(map[string]struct{})
	for _, route := range engine.Routes() {
		if !strings.HasPrefix(route.Path, "/api/v1/") {
			continue
		}
		path := strings.TrimPrefix(route.Path, "/api/v1")
		parts := strings.Split(path, "/")
		for i, part := range parts {
			if strings.HasPrefix(part, ":") {
				parts[i] = "{" + strings.TrimPrefix(part, ":") + "}"
			}
		}
		runtimeRoutes[route.Method+" "+strings.Join(parts, "/")] = struct{}{}
	}

	contractData, err := os.ReadFile("../../openapi/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		OpenAPI string                            `yaml:"openapi"`
		Paths   map[string]map[string]interface{} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(contractData, &contract); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(contract.OpenAPI, "3.") {
		t.Fatalf("OpenAPI version = %q", contract.OpenAPI)
	}
	contractRoutes := make(map[string]struct{})
	for path, item := range contract.Paths {
		for method := range item {
			upper := strings.ToUpper(method)
			switch upper {
			case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
				contractRoutes[upper+" "+path] = struct{}{}
			}
		}
	}
	if missing, extra := routeDifference(contractRoutes, runtimeRoutes), routeDifference(runtimeRoutes, contractRoutes); len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("runtime/OpenAPI route mismatch\nmissing at runtime: %v\nundeclared at runtime: %v", missing, extra)
	}
}

func routeDifference(left, right map[string]struct{}) []string {
	var difference []string
	for route := range left {
		if _, ok := right[route]; !ok {
			difference = append(difference, route)
		}
	}
	sort.Strings(difference)
	return difference
}
func TestAPIProductionConfigDisablesStdoutTracing(t *testing.T) {
	plain, err := os.ReadFile("../../config/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../deployments/configmap.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var cm struct {
		Data map[string]string `yaml:"data"`
	}
	if err := yaml.Unmarshal(raw, &cm); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"default": plain, "deployment": []byte(cm.Data["config.yaml"])} {
		t.Run(name, func(t *testing.T) {
			var cfg struct {
				Server struct {
					Trace struct {
						Enabled bool `yaml:"enabled"`
						Stdout  bool `yaml:"stdout"`
					} `yaml:"trace"`
				} `yaml:"server"`
			}
			if err := yaml.Unmarshal(data, &cfg); err != nil {
				t.Fatal(err)
			}
			if cfg.Server.Trace.Enabled || cfg.Server.Trace.Stdout {
				t.Fatal("production requests/probes must not initialize stdout tracing")
			}
		})
	}
}
func TestAPIProbeTimeoutsTolerateMeasuredLatencyAndRemainBounded(t *testing.T) {
	data, err := os.ReadFile("../../deployments/deployment.yaml")
	if err != nil {
		t.Fatal(err)
	}
	type probe struct {
		TimeoutSeconds   int `yaml:"timeoutSeconds"`
		FailureThreshold int `yaml:"failureThreshold"`
		HTTPGet          struct {
			Path string `yaml:"path"`
			Port int    `yaml:"port"`
		} `yaml:"httpGet"`
	}
	var deployment struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct {
						Name      string `yaml:"name"`
						Readiness probe  `yaml:"readinessProbe"`
						Liveness  probe  `yaml:"livenessProbe"`
					} `yaml:"containers"`
				} `yaml:"spec"`
			} `yaml:"template"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal(data, &deployment); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, container := range deployment.Spec.Template.Spec.Containers {
		if container.Name != "api" {
			continue
		}
		found = true
		for _, tc := range []struct {
			name, path    string
			p             probe
			measured, max int
		}{{"readiness", "/readyz", container.Readiness, 13, 15}, {"liveness", "/healthz", container.Liveness, 5, 10}} {
			if tc.p.TimeoutSeconds < tc.measured || tc.p.TimeoutSeconds > tc.max {
				t.Errorf("%s timeout=%ds cannot tolerate measured latency or exceeds dependency-failure bound [%d,%d]", tc.name, tc.p.TimeoutSeconds, tc.measured, tc.max)
			}
			threshold := tc.p.FailureThreshold
			if threshold == 0 {
				threshold = 3
			}
			if threshold < 1 || threshold > 3 {
				t.Errorf("%s failure threshold must remain bounded: %d", tc.name, threshold)
			}
			if tc.p.HTTPGet.Path != tc.path || tc.p.HTTPGet.Port != 8080 {
				t.Errorf("%s must retain dependency-aware endpoint: %#v", tc.name, tc.p.HTTPGet)
			}
		}
	}
	if !found {
		t.Fatal("API container absent")
	}
}
