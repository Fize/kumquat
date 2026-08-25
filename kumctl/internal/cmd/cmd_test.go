package cmd

import (
	"bytes"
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
