package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKumctlCommands(t *testing.T) {
	var lastReq struct {
		method string
		path   string
		body   map[string]any
		token  string
		key    string
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastReq.method = r.Method
		lastReq.path = r.URL.RequestURI()
		lastReq.token = r.Header.Get("Authorization")
		lastReq.key = r.Header.Get("Idempotency-Key")
		lastReq.body = nil

		if r.Body != nil {
			defer r.Body.Close()
			_ = json.NewDecoder(r.Body).Decode(&lastReq.body)
		}

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/auth/login":
			_, _ = io.WriteString(w, `{"code":0,"message":"ok","data":{"token":"test-jwt-token"}}`)
		case r.URL.Path == "/api/v1/modules" && r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"code":0,"message":"ok","data":[{"id":"mod_1","name":"root"}]}`)
		default:
			_, _ = io.WriteString(w, `{"code":0,"message":"accepted","data":{"id":"op1","state":"pending"}}`)
		}
	}))
	defer srv.Close()

	tempDir := t.TempDir()
	confPath := filepath.Join(tempDir, "config.json")
	t.Setenv("KUMQUAT_CONFIG", confPath)

	testFile := filepath.Join(tempDir, "demo.json")
	if err := os.WriteFile(testFile, []byte(`{"name":"demo"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name       string
		args       []string
		wantMethod string
		wantPath   string
		wantToken  string
		wantOut    string
		wantErr    string
	}{
		{
			name:       "get modules (list)",
			args:       []string{"get", "modules", "--server", srv.URL, "--token", "tok", "-o", "json"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/v1/modules",
			wantToken:  "Bearer tok",
			wantOut:    "mod_1",
		},
		{
			name:       "list alias for get",
			args:       []string{"list", "modules", "--server", srv.URL, "--token", "tok", "-o", "json"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/v1/modules",
			wantToken:  "Bearer tok",
			wantOut:    "mod_1",
		},
		{
			name:       "get module single item",
			args:       []string{"get", "module", "mod_1", "--server", srv.URL, "--token", "tok", "-o", "json"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/v1/modules/mod_1",
			wantToken:  "Bearer tok",
		},
		{
			name:       "get module children natural path",
			args:       []string{"get", "module", "mod_root", "children", "--server", srv.URL, "--token", "tok", "-o", "json"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/v1/modules/mod_root/children",
			wantToken:  "Bearer tok",
		},
		{
			name:       "get projects by module",
			args:       []string{"get", "projects", "--module", "mod_root", "--server", srv.URL, "--token", "tok", "-o", "json"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/v1/projects/module/mod_root",
			wantToken:  "Bearer tok",
		},
		{
			name:       "get role permissions",
			args:       []string{"get", "role", "1", "permissions", "--server", srv.URL, "--token", "tok", "-o", "json"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/v1/roles/1/permissions",
			wantToken:  "Bearer tok",
		},
		{
			name:       "get cluster addons",
			args:       []string{"get", "cluster", "c1", "addons", "--server", srv.URL, "--token", "tok", "-o", "json"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/v1/clusters/c1/addons",
			wantToken:  "Bearer tok",
		},
		{
			name:       "create module",
			args:       []string{"create", "modules", "-f", testFile, "--server", srv.URL, "--token", "tok", "-o", "json"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/modules",
			wantToken:  "Bearer tok",
		},
		{
			name:       "update module",
			args:       []string{"update", "module", "mod_1", "-f", testFile, "--server", srv.URL, "--token", "tok", "-o", "json"},
			wantMethod: http.MethodPut,
			wantPath:   "/api/v1/modules/mod_1",
			wantToken:  "Bearer tok",
		},
		{
			name:       "update cluster addons",
			args:       []string{"update", "cluster", "c1", "addons", "-f", testFile, "--server", srv.URL, "--token", "tok", "-o", "json"},
			wantMethod: http.MethodPut,
			wantPath:   "/api/v1/clusters/c1/addons",
			wantToken:  "Bearer tok",
		},
		{
			name:       "delete workspace",
			args:       []string{"delete", "workspace", "ws_1", "--server", srv.URL, "--token", "tok", "-o", "json"},
			wantMethod: http.MethodDelete,
			wantPath:   "/api/v1/workspaces/ws_1",
			wantToken:  "Bearer tok",
		},
		{
			name:       "adopt cluster",
			args:       []string{"adopt", "cluster", "c1", "--server", srv.URL, "--token", "tok", "-o", "json"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/clusters/c1/adopt",
			wantToken:  "Bearer tok",
		},
		{
			name:       "adopt workspace",
			args:       []string{"adopt", "workspace", "ws_1", "-f", testFile, "--server", srv.URL, "--token", "tok", "-o", "json"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/workspaces/ws_1/adopt-existing",
			wantToken:  "Bearer tok",
		},
		{
			name:       "login command",
			args:       []string{"login", "--username", "alice", "--password", "secret", "--server", srv.URL, "-o", "json"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/v1/auth/login",
			wantOut:    "test-jwt-token",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var outBuf, errBuf strings.Builder
			err := run(tt.args, &outBuf, &errBuf)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want substring %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected run error: %v (stderr: %s)", err, errBuf.String())
			}
			if tt.wantMethod != "" && lastReq.method != tt.wantMethod {
				t.Errorf("method = %q, want %q", lastReq.method, tt.wantMethod)
			}
			if tt.wantPath != "" && lastReq.path != tt.wantPath {
				t.Errorf("path = %q, want %q", lastReq.path, tt.wantPath)
			}
			if tt.wantToken != "" && lastReq.token != tt.wantToken {
				t.Errorf("token = %q, want %q", lastReq.token, tt.wantToken)
			}
			if tt.wantOut != "" && !strings.Contains(outBuf.String(), tt.wantOut) {
				t.Errorf("output = %q, want substring %q", outBuf.String(), tt.wantOut)
			}
		})
	}
}

func TestKumctlConfigAndVersion(t *testing.T) {
	tempDir := t.TempDir()
	confPath := filepath.Join(tempDir, "config.json")
	t.Setenv("KUMQUAT_CONFIG", confPath)

	var outBuf, errBuf strings.Builder

	// 1. set-context
	if err := run([]string{"config", "set-context", "prod", "--server", "https://prod.api", "--token", "secret-tok"}, &outBuf, &errBuf); err != nil {
		t.Fatalf("failed set-context: %v", err)
	}

	// 2. view
	outBuf.Reset()
	if err := run([]string{"config", "view", "-o", "json"}, &outBuf, &errBuf); err != nil {
		t.Fatalf("failed config view: %v", err)
	}
	if !strings.Contains(outBuf.String(), "https://prod.api") || !strings.Contains(outBuf.String(), "prod") {
		t.Errorf("config view output missing context: %s", outBuf.String())
	}

	// 3. version
	outBuf.Reset()
	if err := run([]string{"version"}, &outBuf, &errBuf); err != nil {
		t.Fatalf("failed version: %v", err)
	}
	if !strings.Contains(outBuf.String(), "kumctl version:") {
		t.Errorf("version output invalid: %s", outBuf.String())
	}
}
