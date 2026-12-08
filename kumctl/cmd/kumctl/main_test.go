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
	"time"

	"github.com/fize/kumquat/kumctl/internal/config"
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
			mutation := tt.wantMethod != http.MethodGet && !strings.HasSuffix(tt.wantPath, "/auth/login")
			if mutation {
				if !strings.HasPrefix(lastReq.key, "kumctl-") || len(lastReq.key) != len("kumctl-")+24 {
					t.Errorf("automatic idempotency key = %q", lastReq.key)
				}
			} else if lastReq.key != "" {
				t.Errorf("unexpected idempotency key = %q", lastReq.key)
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

func TestContextChangesPersist(t *testing.T) {
	for _, tt := range []struct {
		name, current string
		contexts      []string
		args          []string
		wantCurrent   string
		wantContexts  []string
		wantError     string
	}{
		{"switch", "a", []string{"a", "b"}, []string{"use-context", "b"}, "b", []string{"a", "b"}, ""},
		{"delete inactive", "a", []string{"a", "b"}, []string{"delete-context", "b"}, "a", []string{"a"}, ""},
		{"delete current", "b", []string{"a", "b"}, []string{"delete-context", "b"}, "a", []string{"a"}, ""},
		{"delete last", "a", []string{"a"}, []string{"delete-context", "a"}, "", nil, ""},
		{"switch missing", "a", []string{"a"}, []string{"use-context", "missing"}, "a", []string{"a"}, `context "missing" does not exist`},
		{"delete missing", "a", []string{"a"}, []string{"delete-context", "missing"}, "a", []string{"a"}, `context "missing" does not exist`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("KUMQUAT_CONFIG", filepath.Join(t.TempDir(), "config.json"))
			s := &config.Settings{CurrentContext: tt.current, Contexts: map[string]config.Endpoint{}}
			for _, name := range tt.contexts {
				s.Contexts[name] = config.Endpoint{Server: "https://" + name + ".test", Token: "token-" + name}
			}
			if err := config.Save(s); err != nil {
				t.Fatal(err)
			}
			var out, errOut strings.Builder
			err := run(append([]string{"config"}, tt.args...), &out, &errOut)
			if tt.wantError == "" && err != nil {
				t.Fatal(err)
			}
			if tt.wantError != "" && (err == nil || !strings.Contains(err.Error(), tt.wantError)) {
				t.Fatalf("error = %v, want %s", err, tt.wantError)
			}
			loaded, err := config.Load()
			if err != nil {
				t.Fatal(err)
			}
			if loaded.CurrentContext != tt.wantCurrent || len(loaded.Contexts) != len(tt.wantContexts) {
				t.Fatalf("unexpected persisted config: %+v", loaded)
			}
			for _, name := range tt.wantContexts {
				if loaded.Contexts[name] != s.Contexts[name] {
					t.Fatalf("context %s changed unexpectedly", name)
				}
			}
		})
	}
}

func TestCommandWaitReturnsFinalResult(t *testing.T) {
	for _, tt := range []struct {
		name, state, wantError string
		wait                   bool
	}{
		{"success", "succeeded", "", true},
		{"failure", "failed", "fixture operation failed", true},
		{"timeout", "pending", "context deadline exceeded", true},
		{"poll error", "http-error", "API error HTTP 503", true},
		{"no wait", "pending", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("KUMQUAT_CONFIG", filepath.Join(t.TempDir(), "config.json"))
			polls, mutations := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/applications/app1":
					mutations++
					if r.Header.Get("Idempotency-Key") != "explicit-fixture-key" {
						t.Error("explicit idempotency key was not forwarded")
					}
					io.WriteString(w, `{"code":0,"data":{"id":"op1","state":"pending"}}`)
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/operations/op1":
					polls++
					if r.Header.Get("Idempotency-Key") != "" {
						t.Error("poll request carries a mutation key")
					}
					if tt.state == "http-error" {
						w.WriteHeader(http.StatusServiceUnavailable)
						io.WriteString(w, `{"code":503,"message":"unavailable"}`)
						return
					}
					// Exercise a transition rather than only an already-completed operation.
					state := tt.state
					if polls == 1 && state == "succeeded" {
						state = "pending"
					}
					json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]string{"id": "op1", "state": state, "error": "fixture operation failed"}})
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			args := []string{"delete", "application", "app1", "--server", srv.URL, "--idempotency-key", "explicit-fixture-key", "-o", "json"}
			if tt.wait {
				timeout := "3s"
				if tt.name == "timeout" {
					timeout = "100ms"
				}
				args = append(args, "--wait", "--timeout", timeout)
			}
			var out, errOut strings.Builder
			start := time.Now()
			err := run(args, &out, &errOut)
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("error = %v, want %q", err, tt.wantError)
				}
				if out.Len() != 0 {
					t.Fatal("failed wait printed a successful result")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				var result struct{ ID, State string }
				if err := json.Unmarshal([]byte(out.String()), &result); err != nil || result.ID != "op1" || result.State != tt.state {
					t.Fatalf("unexpected result: %s (%v)", out.String(), err)
				}
			}
			if mutations != 1 || (tt.wait && polls == 0) || (!tt.wait && polls != 0) {
				t.Fatalf("mutations=%d polls=%d wait=%v", mutations, polls, tt.wait)
			}
			if tt.name == "success" && polls < 2 {
				t.Fatal("did not wait through the pending state")
			}
			if tt.name == "timeout" && time.Since(start) > 2*time.Second {
				t.Fatal("command ignored --timeout")
			}
		})
	}
}
