package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"

	"github.com/jedib0t/go-pretty/v6/text"
	"reflect"
	"strings"
	"testing"
)

func TestPrintResourceApplicationSummary(t *testing.T) {
	input := []byte(`{"items":[{"id":"application_123","name":"demo","kind":"application","desired":{"application":{"replicas":2,"template":{"containers":[{"image":"nginx:alpine"}]}}},"observed":{"application":{"globalReplicas":2,"globalReadyReplicas":1,"schedulingPhase":"Scheduled","healthPhase":"Progressing"}},"status":{"phase":"Progressing","reason":"RollingOut","message":"1/2 replicas ready."},"revision":3,"syncState":"synced","moduleId":"module_hidden"}]}`)
	var out bytes.Buffer
	if err := PrintResource(&out, "table", "applications", input); err != nil {
		t.Fatal(err)
	}
	lines := summaryLines(out.String())
	if len(lines) != 2 || strings.Join(strings.Fields(lines[0]), " ") != "NAME ID STATUS REASON READY REVISION" {
		t.Fatalf("want summary header and one row, got %q", out.String())
	}
	if got := strings.Join(strings.Fields(lines[1]), " "); got != "demo application_123 Progressing RollingOut 1/2 3" {
		t.Fatalf("unexpected summary row: %s", got)
	}
	for _, hidden := range []string{"nginx", "module_hidden", "DESIRED", "OBSERVED", "{"} {
		if strings.Contains(out.String(), hidden) {
			t.Fatalf("summary exposes full details %q: %s", hidden, out.String())
		}
	}
}

func TestPrintResourceSchemas(t *testing.T) {
	tests := []struct{ resource, input, want string }{
		{"workspaces", `{"items":[{"name":"team","id":"workspace_1","desired":{"workspace":{"namespace":"team-ns"}},"observed":{"workspace":{"ready":false}},"status":{"phase":"Progressing","reason":"Applying"},"revision":2,"syncState":"pending"}]}`, "NAME ID NAMESPACE STATUS REASON REVISION\nteam workspace_1 team-ns Progressing Applying 2"},
		{"clusters", `{"id":"cluster_1","name":"hub","observed":{"cluster":{"connectionMode":"Hub","state":"Online","kubernetesVersion":"v1.29.2"}},"status":{"phase":"Ready"},"syncState":"synced","source":"api"}`, "NAME ID MODE SOURCE STATUS REASON VERSION\nhub cluster_1 Hub api Ready - v1.29.2"},
		{"clusters", `{"id":"cluster_2","name":"edge","state":"discovered","observed":{"cluster":{"connectionMode":"Edge","state":"Pending"}},"status":{"phase":"AwaitingAdoption","reason":"AgentRegistered"},"syncState":"synced","source":"agent"}`, "NAME ID MODE SOURCE STATUS REASON VERSION\nedge cluster_2 Edge agent AwaitingAdoption AgentRegistered -"},
		{"modules", `[{"id":"module_1","name":"team","level":1,"path":"/team","children":[{"name":"hidden"}]}]`, "NAME ID LEVEL PATH\nteam module_1 1 /team"},
		{"projects", `{"list":[{"id":"project_1","name":"demo","moduleId":"module_1","config":{"secret":"hidden"}}],"total":1}`, "NAME ID MODULE\ndemo project_1 module_1"},
		{"users", `{"list":[{"id":"user_2","username":"alice","email":"a@example.test","roleId":"role_3","role":{"name":"guest"},"disabled":true}]}`, "USERNAME ID EMAIL ROLE DISABLED\nalice user_2 a@example.test guest true"},
		{"roles", `[{"id":"role_1","name":"admin","builtin":true,"createdAt":"hidden"}]`, "NAME ID BUILTIN\nadmin role_1 true"},
		{"permissions", `{"permissions":[{"resource":"application","action":"read","effect":"allow"}]}`, "RESOURCE ACTION EFFECT\napplication read allow"},
		{"operations", `{"id":"op_1","state":"failed","action":"scale","resourceId":"application_1","resourceKind":"application","resourceName":"web","actor":"alice","error":"details in json"}`, "ID STATE ACTION KIND RESOURCE ACTOR\nop_1 failed scale application web alice"},
		{"applications", `{"id":"op_2","state":"succeeded"}`, "ID STATE ACTION KIND RESOURCE ACTOR\nop_2 succeeded - - - -"},
		{"revisions", `{"list":[{"revision":2,"action":"rollback","actor":"alice","createdAt":"2026-01-02T03:04:05Z","current":true,"desired":{"application":{"replicas":1}}}],"total":2}`, "REVISION ACTION ACTOR CREATED CURRENT\n2 rollback alice 2026-01-02T03:04:05Z true"},
		{"addons", `{"addons":[{"name":"mcs-lighthouse","enabled":true,"config":{"key":"hidden"}},{"name":"victoriametrics"}],"statuses":[{"name":"victoriametrics","state":"Disabled"},{"name":"mcs-lighthouse","state":"Running"}]}`, "NAME ENABLED STATE\nmcs-lighthouse true Running\nvictoriametrics false Disabled"},
	}
	for _, tt := range tests {
		t.Run(tt.resource, func(t *testing.T) {
			var out bytes.Buffer
			if err := PrintResource(&out, "table", tt.resource, []byte(tt.input)); err != nil {
				t.Fatal(err)
			}
			lines := summaryLines(out.String())
			for i := range lines {
				lines[i] = strings.Join(strings.Fields(lines[i]), " ")
			}
			if got := strings.Join(lines, "\n"); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
			out.Reset()
			if err := PrintResource(&out, "json", tt.resource, []byte(tt.input)); err != nil {
				t.Fatal(err)
			}
			var before, after any
			if err := json.Unmarshal([]byte(tt.input), &before); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(out.Bytes(), &after); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatal("JSON output lost details")
			}
		})
	}
}

func TestPrintResourceTableBoundaries(t *testing.T) {
	tests := []struct{ name, input, want string }{
		{"empty list", `{"items":[]}`, "Kumquat · Applications\nNo resources found."},
		{"null list", `{"items":null}`, "Kumquat · Applications\nNo resources found."},
		{"null response", `null`, ""},
		{"no observations", `{"id":"application_1","name":"new","desired":{"application":{"replicas":3}}}`, "NAME ID STATUS REASON READY REVISION\nnew application_1 - - - -"},
		{"zero replicas", `{"id":"application_1","name":"scaled-down","observed":{"application":{"globalReplicas":0,"globalReadyReplicas":0}}}`, "NAME ID STATUS REASON READY REVISION\nscaled-down application_1 - - 0/0 -"},
		{"partial counts", `{"id":"application_1","name":"partial","observed":{"application":{"globalReplicas":2}}}`, "NAME ID STATUS REASON READY REVISION\npartial application_1 - - - -"},
		{"control characters", `{"id":"application_1","name":"line\nbreak\t\u001b[31m"}`, "NAME ID STATUS REASON READY REVISION\nline break [31m application_1 - - - -"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := PrintResource(&out, "table", "applications", []byte(tt.input)); err != nil {
				t.Fatal(err)
			}
			lines := summaryLines(out.String())
			for i := range lines {
				lines[i] = strings.Join(strings.Fields(lines[i]), " ")
			}
			if got := strings.Join(lines, "\n"); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPrintResourceRoundedIdentity(t *testing.T) {
	var out bytes.Buffer
	if err := PrintResource(&out, "table", "roles", []byte(`[{"id":"role_1","name":"admin"}]`)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Kumquat · Roles", "╭", "╮", "╰", "╯", "│"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %q", want, out.String())
		}
	}
}

func summaryLines(rendered string) []string {
	if !strings.Contains(rendered, "╭") {
		return strings.Split(strings.TrimSpace(rendered), "\n")
	}
	var lines []string
	for _, line := range strings.Split(rendered, "\n") {
		if strings.HasPrefix(line, "│") {
			lines = append(lines, strings.TrimSpace(strings.ReplaceAll(line, "│", " ")))
		}
	}
	return lines
}

func TestPrintResourceUnicodeAndLongValues(t *testing.T) {
	id := "application_" + strings.Repeat("1234567890", 12)
	input := []byte(`[{"name":"测试服务","id":"` + id + `"},{"name":"demo","id":"short"}]`)
	var out bytes.Buffer
	if err := PrintResource(&out, "table", "applications", input); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), id) || !strings.Contains(out.String(), "测试服务") {
		t.Fatal("truncated name or identifier")
	}
	width := -1
	for _, line := range strings.Split(out.String(), "\n") {
		if !strings.HasPrefix(line, "│") && !strings.HasPrefix(line, "╭") && !strings.HasPrefix(line, "╰") && !strings.HasPrefix(line, "├") {
			continue
		}
		got := text.StringWidthWithoutEscSequences(line)
		if width >= 0 && got != width {
			t.Fatalf("misaligned Unicode row: %d != %d: %q", got, width, line)
		}
		width = got
	}
}

func TestStatusColors(t *testing.T) {
	for _, tt := range []struct{ header, value, prefix string }{
		{"STATE", "succeeded", "\x1b[32m"}, {"STATE", "failed", "\x1b[31m"},
		{"STATUS", "Progressing", "\x1b[33m"}, {"STATUS", "Healthy", "\x1b[32m"}, {"STATUS", "AwaitingAdoption", "\x1b[33m"},
		{"STATUS", "Offline", "\x1b[31m"}, {"HEALTH", "Progressing", ""},
		{"READY", "true", "\x1b[32m"}, {"NAME", "failed", ""}, {"STATE", "Unrecognized", ""},
		{"STATE", "Disabled", ""}, {"READY", "false", ""}, {"READY", "0/0", ""},
	} {
		want := tt.value
		if tt.prefix != "" {
			want = tt.prefix + tt.value + "\x1b[0m"
		}
		if got := statusCell(tt.header, tt.value, true); got != want {
			t.Fatalf("%s %s: got %q, want %q", tt.header, tt.value, got, want)
		}
		if got := statusCell(tt.header, tt.value, false); got != tt.value {
			t.Fatalf("color disabled: %q", got)
		}
	}
}

func TestColorCapability(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	var out bytes.Buffer
	if supportsColor(&out) {
		t.Fatal("buffer is not a terminal")
	}
	f, err := os.CreateTemp(t.TempDir(), "redirected")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if supportsColor(f) {
		t.Fatal("regular file is not a terminal")
	}
	for _, env := range []struct{ term, noColor string }{{"dumb", ""}, {"xterm", "1"}, {"", ""}} {
		t.Setenv("TERM", env.term)
		t.Setenv("NO_COLOR", env.noColor)
		if supportsColor(os.Stdout) {
			t.Fatal("color enabled despite environment restriction")
		}
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }
func TestResourceWriteErrors(t *testing.T) {
	want := errors.New("write failed")
	for _, input := range []string{`[]`, `[{"name":"demo"}]`} {
		if err := PrintResource(failingWriter{want}, "table", "roles", []byte(input)); !errors.Is(err, want) {
			t.Fatalf("write error lost: %v", err)
		}
	}
	if err := PrintResource(&bytes.Buffer{}, "table", "roles", []byte(`{`)); err == nil {
		t.Fatal("invalid JSON accepted")
	}
}
