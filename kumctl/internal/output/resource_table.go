package output

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	"github.com/jedib0t/go-pretty/v6/table"
	"github.com/jedib0t/go-pretty/v6/text"
	"golang.org/x/term"
)

type tableColumn struct {
	header string
	path   string
}

var resourceColumns = map[string][]tableColumn{
	"applications": {
		{"NAME", "name"}, {"ID", "id"}, {"STATUS", "status.phase"}, {"REASON", "status.reason"},
		{"READY", "observed.application.globalReadyReplicas/observed.application.globalReplicas"}, {"REVISION", "revision"},
	},
	"workspaces": {
		{"NAME", "name"}, {"ID", "id"}, {"NAMESPACE", "desired.workspace.namespace"},
		{"STATUS", "status.phase"}, {"REASON", "status.reason"}, {"REVISION", "revision"},
	},
	"clusters": {
		{"NAME", "name"}, {"ID", "id"}, {"MODE", "observed.cluster.connectionMode"}, {"SOURCE", "source"},
		{"STATUS", "status.phase"}, {"REASON", "status.reason"}, {"VERSION", "observed.cluster.kubernetesVersion"},
	},
	"modules":     {{"NAME", "name"}, {"ID", "id"}, {"LEVEL", "level"}, {"PATH", "path"}},
	"projects":    {{"NAME", "name"}, {"ID", "id"}, {"MODULE", "moduleId"}},
	"users":       {{"USERNAME", "username"}, {"ID", "id"}, {"EMAIL", "email"}, {"ROLE", "role.name"}, {"DISABLED", "disabled"}},
	"roles":       {{"NAME", "name"}, {"ID", "id"}, {"BUILTIN", "builtin"}},
	"permissions": {{"RESOURCE", "resource"}, {"ACTION", "action"}, {"EFFECT", "effect"}},
	"operations":  {{"ID", "id"}, {"STATE", "state"}, {"ACTION", "action"}, {"KIND", "resourceKind"}, {"RESOURCE", "resourceName"}, {"ACTOR", "actor"}},
	"revisions":   {{"REVISION", "revision"}, {"ACTION", "action"}, {"ACTOR", "actor"}, {"CREATED", "createdAt"}, {"CURRENT", "current"}},
	"addons":      {{"NAME", "name"}, {"ENABLED", "enabled"}, {"STATE", "state"}},
}

// PrintResource keeps human-readable resource summaries separate from full JSON responses.
func PrintResource(out io.Writer, format, resource string, data []byte) error {
	columns, known := resourceColumns[resource]
	if !known || (format != "" && !strings.EqualFold(format, "table")) || len(data) == 0 {
		return Print(out, format, data)
	}
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw == nil {
		return nil
	}
	var rows []any
	switch value := raw.(type) {
	case []any:
		rows = value
	case map[string]any:
		// Mutations return an operation, including when --wait has completed.
		if id, _ := value["id"].(string); strings.HasPrefix(id, "op_") && value["state"] != nil {
			columns = resourceColumns["operations"]
			resource = "operations"
		}
		rows = []any{value}
		for _, key := range []string{"items", "list", "permissions", "addons"} {
			if list, exists := value[key]; exists {
				rows, _ = list.([]any)
				break
			}
		}
		if resource == "addons" {
			statuses := make(map[string]any)
			list, _ := value["statuses"].([]any)
			for _, status := range list {
				entry, _ := status.(map[string]any)
				name, _ := entry["name"].(string)
				statuses[name] = entry["state"]
			}
			for _, rawRow := range rows {
				row, _ := rawRow.(map[string]any)
				if row == nil {
					continue
				}
				name, _ := row["name"].(string)
				row["state"] = statuses[name]
				// The API omits enabled=false from addon specifications.
				if _, exists := row["enabled"]; !exists {
					row["enabled"] = false
				}
			}
		}
	}

	title := "Kumquat · " + strings.ToUpper(resource[:1]) + resource[1:]
	if len(rows) == 0 {
		_, err := fmt.Fprintf(out, "%s\nNo resources found.\n", title)
		return err
	}
	w := table.NewWriter()
	w.SetStyle(table.StyleRounded)
	headers := make(table.Row, len(columns))
	configs := make([]table.ColumnConfig, len(columns))
	for i, column := range columns {
		headers[i] = column.header
		configs[i] = table.ColumnConfig{Number: i + 1, Align: text.AlignLeft, AlignHeader: text.AlignLeft}
	}
	w.SetColumnConfigs(configs)
	w.AppendHeader(headers)
	color := supportsColor(out)
	for _, rawRow := range rows {
		row, _ := rawRow.(map[string]any)
		cells := make(table.Row, len(columns))
		for i, column := range columns {
			left, right, ratio := strings.Cut(column.path, "/")
			value := scalarCell(lookup(row, left))
			if ratio {
				denominator := scalarCell(lookup(row, right))
				if value != "-" && denominator != "-" {
					value += "/" + denominator
				} else {
					value = "-"
				}
			}
			cells[i] = statusCell(column.header, value, color)
		}
		w.AppendRow(cells)
	}
	_, err := fmt.Fprintf(out, "%s\n%s\n", title, w.Render())
	return err
}

// Decide color for this writer only; never change go-pretty's global color switch.
func supportsColor(out io.Writer) bool {
	f, ok := out.(*os.File)
	terminal := os.Getenv("TERM")
	return ok && os.Getenv("NO_COLOR") == "" && terminal != "" && terminal != "dumb" && term.IsTerminal(int(f.Fd()))
}

func statusCell(header, value string, color bool) string {
	if !color {
		return value
	}
	switch header {
	case "STATE", "STATUS", "READY", "ENABLED":
	default:
		return value
	}
	var fg text.Color
	switch strings.ToLower(value) {
	case "succeeded", "healthy", "ready", "true":
		fg = text.FgGreen
	case "failed", "offline", "rejected", "degraded", "unschedulable", "partiallyfailed", "unsupported":
		fg = text.FgRed
	case "pending", "running", "retrying", "progressing", "connecting", "adopting", "awaitingadoption", "paused", "deleting", "stale":
		fg = text.FgYellow
	default:
		return value
	}
	// EscapeSeq avoids the library's process-wide enable/disable state. Only the
	// foreground is set, preserving the terminal's own background.
	return text.Colors{fg}.EscapeSeq() + value + text.Colors{text.Reset}.EscapeSeq()
}

func lookup(row map[string]any, path string) any {
	var value any = row
	for _, part := range strings.Split(path, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[part]
	}
	return value
}

func scalarCell(value any) string {
	switch value.(type) {
	case nil, map[string]any, []any:
		return "-"
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, formatValue(value))
}
