package resource

import "strings"

var canonicalMap = map[string]string{
	"user":           "users",
	"users":          "users",
	"role":           "roles",
	"roles":          "roles",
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
	"addon":          "addons",
	"addons":         "addons",
	"cluster-addon":  "cluster-addons",
	"cluster-addons": "cluster-addons",
}

// Canonical maps singular, plural, and short alias names to the standard plural resource name.
func Canonical(name string) string {
	return canonicalMap[strings.ToLower(strings.TrimSpace(name))]
}

// IsValid checks if the given name is a known resource or alias.
func IsValid(name string) bool {
	return Canonical(name) != ""
}
