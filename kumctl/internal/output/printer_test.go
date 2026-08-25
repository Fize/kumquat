package output

import (
	"bytes"
	"strings"
	"testing"
)

func TestPrintJSON(t *testing.T) {
	input := []byte(`{"name":"test","age":20}`)
	var buf bytes.Buffer
	if err := Print(&buf, "json", input); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, `"name": "test"`) || !strings.Contains(out, `"age": 20`) {
		t.Errorf("output not formatted json: %s", out)
	}
}

func TestPrintTableSlice(t *testing.T) {
	input := []byte(`[{"id":"1","name":"alice","email":"alice@example.com"},{"id":"2","name":"bob","email":"bob@example.com"}]`)
	var buf bytes.Buffer
	if err := Print(&buf, "table", input); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "ID") || !strings.Contains(out, "NAME") || !strings.Contains(out, "alice") || !strings.Contains(out, "bob") {
		t.Errorf("table output missing headers or rows: %s", out)
	}
}

func TestPrintTableWrappedList(t *testing.T) {
	input := []byte(`{"items":[{"id":"mod_1","name":"root"},{"id":"mod_2","name":"child"}]}`)
	var buf bytes.Buffer
	if err := Print(&buf, "table", input); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "ID") || !strings.Contains(out, "mod_1") || !strings.Contains(out, "mod_2") {
		t.Errorf("wrapped list output missing items: %s", out)
	}
}

func TestPrintTableSingleObject(t *testing.T) {
	input := []byte(`{"id":"mod_1","name":"root","status":"active"}`)
	var buf bytes.Buffer
	if err := Print(&buf, "table", input); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "ID:") || !strings.Contains(out, "NAME:") || !strings.Contains(out, "root") {
		t.Errorf("single object output missing keys: %s", out)
	}
}
