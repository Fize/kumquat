package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestNewRootCmdHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	opts := NewRootOptions(&out, &errOut)
	cmd := NewRootCmd(opts)
	cmd.SetArgs([]string{"--help"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("unexpected error executing help: %v", err)
	}

	helpText := out.String()
	if !strings.Contains(helpText, "kumctl") || !strings.Contains(helpText, "get") || !strings.Contains(helpText, "create") {
		t.Errorf("help output incomplete: %s", helpText)
	}
}

func TestResourceTableCommands(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		data   string
		header string
	}{
		{"application list", []string{"get", "applications"}, `{"items":[{"id":"application_1","name":"demo","desired":{"application":{"template":{"containers":[{"image":"full-image"}]}}}}]}`, "NAME ID STATUS REASON READY REVISION"},
		{"application detail", []string{"get", "app", "application_1"}, `{"id":"application_1","name":"demo"}`, "NAME ID STATUS REASON READY REVISION"},
		{"project pagination", []string{"get", "proj", "--page", "1"}, `{"list":[{"id":"project_1","name":"demo","moduleId":"module_1"}]}`, "NAME ID MODULE"},
		{"permissions", []string{"get", "role", "role_1", "permissions"}, `{"permissions":[{"resource":"application","action":"read","effect":"allow"}]}`, "RESOURCE ACTION EFFECT"},
		{"addons", []string{"get", "cluster", "hub", "addons"}, `{"addons":[{"name":"mcs-lighthouse","enabled":true}]}`, "NAME ENABLED STATE"},
		{"addon alias", []string{"get", "cluster-addons", "hub"}, `{"addons":[{"name":"mcs-lighthouse"}]}`, "NAME ENABLED STATE"},
		{"operation list", []string{"get", "operations", "--resource-id", "workspace_1"}, `{"list":[{"id":"op_1","state":"running","action":"create","resourceId":"workspace_1"}],"total":1}`, "ID STATE ACTION KIND RESOURCE ACTOR"},
		{"operation", []string{"get", "op", "op_1"}, `{"id":"op_1","state":"succeeded"}`, "ID STATE ACTION KIND RESOURCE ACTOR"},
		{"cluster named addons", []string{"get", "cluster", "addons"}, `{"id":"cluster_1","name":"addons","observed":{"cluster":{"state":"Online"}}}`, "NAME ID MODE SOURCE STATUS REASON VERSION"},
		{"revisions", []string{"get", "app", "application_1", "revisions"}, `{"list":[{"revision":2,"action":"scale","actor":"alice","current":true}],"total":2}`, "REVISION ACTION ACTOR CREATED CURRENT"},
		{"roles", []string{"get", "roles"}, `[{"id":"role_1","name":"admin","builtin":true}]`, "NAME ID BUILTIN"},
		{"cluster named permissions", []string{"get", "cluster", "permissions"}, `{"id":"cluster_1","name":"permissions","observed":{"cluster":{"state":"Online"}}}`, "NAME ID MODE SOURCE STATUS REASON VERSION"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("KUMQUAT_CONFIG", filepath.Join(t.TempDir(), "config.json"))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"code":0,"data":%s}`, tt.data)
			}))
			defer srv.Close()
			var out bytes.Buffer
			opts := NewRootOptions(&out, &out)
			cmd := NewRootCmd(opts)
			cmd.SetArgs(append([]string{"--server", srv.URL, "-o", "table"}, tt.args...))
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			header := strings.ReplaceAll(strings.Split(out.String(), "\n")[2], "│", " ")
			if strings.Join(strings.Fields(header), " ") != tt.header {
				t.Fatalf("unexpected command output: %s", out.String())
			}
			if strings.Contains(out.String(), "full-image") {
				t.Fatal("table contains full nested configuration")
			}
		})
	}
}

func TestAddPagination(t *testing.T) {
	p := AddPagination("/modules", 2, 20)
	if !strings.Contains(p, "page=2") || !strings.Contains(p, "size=20") {
		t.Errorf("pagination query wrong: %s", p)
	}

	p = AddPagination("/modules", 0, 0)
	if p != "/modules" {
		t.Errorf("expected no query string, got %s", p)
	}
}

func TestRedirectedResourceOutput(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	data := []byte(`{"id":"application_1","name":"demo","syncState":"synced","desired":{"application":{"replicas":0}},"enabled":false}`)
	for _, format := range []string{"", "json", "table"} {
		t.Run("format="+format, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "output")
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			opts := NewRootOptions(f, &bytes.Buffer{})
			opts.Output = format
			if err := opts.print(data, "applications"); err != nil {
				f.Close()
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			rendered, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(rendered, []byte("\x1b")) {
				t.Fatal("redirected output contains ANSI")
			}
			if format == "table" {
				if !bytes.Contains(rendered, []byte("Kumquat · Applications\n╭")) {
					t.Fatalf("missing rounded table: %s", rendered)
				}
			} else {
				var before, after any
				if err := json.Unmarshal(data, &before); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(rendered, &after); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(before, after) {
					t.Fatal("JSON lost fields")
				}
			}
		})
	}
}

func TestActionCommandsCallTheirEndpoints(t *testing.T) {
	tests := []struct {
		args   []string
		stdin  string
		method string
		path   string
		body   string
		key    bool
	}{
		{[]string{"scale", "app", "application_1", "--replicas", "0"}, "", "POST", "/applications/application_1/scale", `{"replicas":0}`, true},
		{[]string{"restart", "application_1"}, "", "POST", "/applications/application_1/restart", "", true},
		{[]string{"rollout", "pause", "app", "application_1"}, "", "POST", "/applications/application_1/rollout/pause", "", true},
		{[]string{"rollout", "resume", "application_1"}, "", "POST", "/applications/application_1/rollout/resume", "", true},
		{[]string{"rollout", "promote", "application_1"}, "", "POST", "/applications/application_1/rollout/promote", "", true},
		{[]string{"rollback", "ws", "workspace_1", "--to-revision", "3"}, "", "POST", "/workspaces/workspace_1/rollback", `{"revision":3}`, true},
		{[]string{"retry", "op", "op_1"}, "", "POST", "/operations/op_1/retry", "", true},
		{[]string{"user", "disable", "user_1"}, "", "POST", "/users/user_1/disable", "", false},
		{[]string{"user", "enable", "user_1"}, "", "POST", "/users/user_1/enable", "", false},
		{[]string{"user", "reset-password", "user_1", "--password-stdin"}, "s3cret-pw\n", "POST", "/users/user_1/reset-password", `{"newPassword":"s3cret-pw"}`, false},
		{[]string{"get", "operations", "--state", "failed", "--kind", "application"}, "", "GET", "/operations?kind=application&state=failed", "", false},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			t.Setenv("KUMQUAT_CONFIG", filepath.Join(t.TempDir(), "config.json"))
			var method, path, body, key string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				method, path, key = r.Method, r.URL.RequestURI(), r.Header.Get("Idempotency-Key")
				raw, _ := io.ReadAll(r.Body)
				body = string(raw)
				fmt.Fprint(w, `{"code":0,"data":{"id":"op_1","state":"pending","action":"scale"}}`)
			}))
			defer srv.Close()
			var out bytes.Buffer
			cmd := NewRootCmd(NewRootOptions(&out, &out))
			cmd.SetIn(strings.NewReader(tt.stdin))
			cmd.SetArgs(append([]string{"--server", srv.URL, "-o", "json"}, tt.args...))
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if method != tt.method || path != "/api/v1"+tt.path || body != tt.body || (key != "") != tt.key {
				t.Fatalf("request = %s %s %q key=%q", method, path, body, key)
			}
		})
	}
	for _, args := range [][]string{
		{"scale", "app", "application_1"},
		{"scale", "ws", "workspace_1", "--replicas", "2"},
		{"rollback", "cluster", "cluster_1", "--to-revision", "1"},
		{"rollback", "app", "application_1"},
		{"user", "reset-password", "user_1"},
	} {
		t.Run("rejects "+strings.Join(args, " "), func(t *testing.T) {
			t.Setenv("KUMQUAT_CONFIG", filepath.Join(t.TempDir(), "config.json"))
			cmd := NewRootCmd(NewRootOptions(&bytes.Buffer{}, &bytes.Buffer{}))
			cmd.SetArgs(append([]string{"--server", "http://127.0.0.1:1"}, args...))
			if err := cmd.Execute(); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}
