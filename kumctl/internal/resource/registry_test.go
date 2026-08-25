package resource

import "testing"

func TestCanonicalMapping(t *testing.T) {
	cases := map[string]string{
		"mod":            "modules",
		"module":         "modules",
		"modules":        "modules",
		"proj":           "projects",
		"project":        "projects",
		"projects":       "projects",
		"ws":             "workspaces",
		"workspace":      "workspaces",
		"workspaces":     "workspaces",
		"app":            "applications",
		"application":    "applications",
		"applications":   "applications",
		"cl":             "clusters",
		"cluster":        "clusters",
		"clusters":       "clusters",
		"op":             "operations",
		"operation":      "operations",
		"operations":     "operations",
		"user":           "users",
		"users":          "users",
		"role":           "roles",
		"roles":          "roles",
		"addon":          "addons",
		"addons":         "addons",
		"cluster-addon":  "cluster-addons",
		"cluster-addons": "cluster-addons",
	}

	for input, expected := range cases {
		if got := Canonical(input); got != expected {
			t.Errorf("Canonical(%q) = %q, want %q", input, got, expected)
		}
		if !IsValid(input) {
			t.Errorf("IsValid(%q) = false, want true", input)
		}
	}

	if Canonical("unknown-resource") != "" {
		t.Errorf("Canonical(unknown) should be empty")
	}
	if IsValid("unknown-resource") {
		t.Errorf("IsValid(unknown) should be false")
	}
}
