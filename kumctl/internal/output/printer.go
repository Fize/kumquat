package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
)

type Printer interface {
	Print(out io.Writer, data []byte) error
}

func Print(out io.Writer, format string, data []byte) error {
	switch strings.ToLower(format) {
	case "table", "":
		return printTable(out, data)
	case "json":
		return printJSON(out, data)
	default:
		return fmt.Errorf("unsupported output format %q (supported: table, json)", format)
	}
}

func printJSON(out io.Writer, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, data, "", "  "); err != nil {
		_, err = out.Write(data)
		return err
	}
	_, err := fmt.Fprintln(out, pretty.String())
	return err
}

func printTable(out io.Writer, data []byte) error {
	if len(data) == 0 {
		return nil
	}

	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		// Non-JSON output, print verbatim
		_, err := fmt.Fprintln(out, string(data))
		return err
	}

	w := tabwriter.NewWriter(out, 0, 8, 2, ' ', 0)
	defer w.Flush()

	switch v := raw.(type) {
	case []any:
		return renderSlice(w, v)
	case map[string]any:
		// Check for common wrapped list keys
		if items, ok := v["items"].([]any); ok {
			return renderSlice(w, items)
		}
		if list, ok := v["list"].([]any); ok {
			return renderSlice(w, list)
		}
		if perms, ok := v["permissions"].([]any); ok {
			return renderSlice(w, perms)
		}
		if addons, ok := v["addons"].([]any); ok {
			return renderSlice(w, addons)
		}
		return renderMap(w, v)
	default:
		fmt.Fprintln(w, v)
		return nil
	}
}

func renderSlice(w *tabwriter.Writer, list []any) error {
	if len(list) == 0 {
		fmt.Fprintln(w, "No resources found.")
		return nil
	}

	// Determine headers from all items
	headerSet := make(map[string]struct{})
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			for k := range m {
				headerSet[k] = struct{}{}
			}
		}
	}

	if len(headerSet) == 0 {
		for _, item := range list {
			fmt.Fprintln(w, item)
		}
		return nil
	}

	// Priority headers for standard cloud-native readability
	priority := []string{
		"id", "public_id", "name", "username", "email", "role_id", "role",
		"resource", "action", "effect",
		"workspace_id", "project_id", "module_id", "cluster",
		"state", "status", "phase", "kind", "created_at", "updated_at",
	}

	var headers []string
	seen := make(map[string]bool)

	for _, p := range priority {
		if _, ok := headerSet[p]; ok {
			headers = append(headers, p)
			seen[p] = true
		}
	}

	var remaining []string
	for h := range headerSet {
		if !seen[h] {
			remaining = append(remaining, h)
		}
	}
	sort.Strings(remaining)
	headers = append(headers, remaining...)

	// Print header row
	var headerTitles []string
	for _, h := range headers {
		headerTitles = append(headerTitles, strings.ToUpper(h))
	}
	fmt.Fprintln(w, strings.Join(headerTitles, "\t"))

	// Print each row
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			fmt.Fprintln(w, item)
			continue
		}
		var row []string
		for _, h := range headers {
			val := m[h]
			if val == nil {
				row = append(row, "-")
			} else {
				row = append(row, formatValue(val))
			}
		}
		fmt.Fprintln(w, strings.Join(row, "\t"))
	}
	return nil
}

func renderMap(w *tabwriter.Writer, m map[string]any) error {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		fmt.Fprintf(w, "%s:\t%s\n", strings.ToUpper(k), formatValue(m[k]))
	}
	return nil
}

func formatValue(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case float64:
		if val == float64(int64(val)) {
			return fmt.Sprintf("%d", int64(val))
		}
		return fmt.Sprintf("%v", val)
	case bool:
		return fmt.Sprintf("%t", val)
	case map[string]any, []any:
		b, _ := json.Marshal(val)
		return string(b)
	default:
		return fmt.Sprintf("%v", val)
	}
}
