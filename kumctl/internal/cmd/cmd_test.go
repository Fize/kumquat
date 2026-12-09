package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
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
		{"application list", []string{"get", "applications"}, `{"items":[{"id":"application_1","name":"demo","desired":{"application":{"template":{"containers":[{"image":"full-image"}]}}}}]}`, "NAME ID READY SCHED HEALTH SYNC"},
		{"application detail", []string{"get", "app", "application_1"}, `{"id":"application_1","name":"demo"}`, "NAME ID READY SCHED HEALTH SYNC"},
		{"project pagination", []string{"get", "proj", "--page", "1"}, `{"list":[{"id":"project_1","name":"demo","moduleId":"module_1"}]}`, "NAME ID MODULE"},
		{"permissions", []string{"get", "role", "role_1", "permissions"}, `{"permissions":[{"resource":"application","action":"read","effect":"allow"}]}`, "RESOURCE ACTION EFFECT"},
		{"addons", []string{"get", "cluster", "hub", "addons"}, `{"addons":[{"name":"mcs-lighthouse","enabled":true}]}`, "NAME ENABLED STATE"},
		{"addon alias", []string{"get", "cluster-addons", "hub"}, `{"addons":[{"name":"mcs-lighthouse"}]}`, "NAME ENABLED STATE"},
		{"operation list", []string{"get", "operations", "--resource-id", "workspace_1"}, `{"list":[{"id":"op_1","state":"running","action":"create","resourceId":"workspace_1"}],"total":1}`, "ID STATE ACTION RESOURCE"},
		{"operation", []string{"get", "op", "op_1"}, `{"id":"op_1","state":"succeeded"}`, "ID STATE ACTION RESOURCE"},
		{"cluster named addons", []string{"get", "cluster", "addons"}, `{"id":"cluster_1","name":"addons","observed":{"cluster":{"state":"Online"}}}`, "NAME ID MODE SOURCE STATE LIFECYCLE VERSION SYNC"},
		{"cluster named permissions", []string{"get", "cluster", "permissions"}, `{"id":"cluster_1","name":"permissions","observed":{"cluster":{"state":"Online"}}}`, "NAME ID MODE SOURCE STATE LIFECYCLE VERSION SYNC"},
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
