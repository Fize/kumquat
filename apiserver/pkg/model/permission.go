package model

type ResourceType string

const (
	ResourceModule  = "module"
	ResourceProject = "project"
	ResourceUser    = "user"
	ResourceRole    = "role"
	ResourceAll     = "*"

	ResourceCluster     = "cluster"
	ResourceAddon       = "addon"
	ResourceApplication = "application"
	ResourceWorkspace   = "workspace"
)

const (
	ActionRead   = "read"
	ActionWrite  = "write"
	ActionDelete = "delete"
	ActionAll    = "*"
)

type Permission struct {
	Base
	RoleID   uint   `json:"role_id" gorm:"index;not null"`
	Role     Role   `json:"role" gorm:"foreignKey:RoleID"`
	Resource string `json:"resource" gorm:"size:64;not null"`
	Action   string `json:"action" gorm:"size:32;not null"`
	Effect   string `json:"effect" gorm:"size:16;not null;default:allow"`
}

func (Permission) TableName() string {
	return "permissions"
}

const (
	EffectAllow = "allow"
	EffectDeny  = "deny"
)

// PredefinedPermissions predefined role permissions
// Admin: manage all resources
// Member: developer role, only manage applications, no system resource permissions
// Guest: visitor, read-only all resources
var PredefinedPermissions = map[string][]Permission{
	RoleAdmin: {
		{Resource: ResourceAll, Action: ActionAll, Effect: EffectAllow},
	},
	RoleMember: {
		// System resources - Member has no permissions (not configured means denied)
		// System resources like cluster, addon are not visible to Member

		// Application resources - Member full permissions
		{Resource: ResourceApplication, Action: ActionAll, Effect: EffectAllow},

		// Workspace - Member full permissions (for application grouping)
		{Resource: ResourceWorkspace, Action: ActionAll, Effect: EffectAllow},

		// Original permissions
		{Resource: ResourceModule, Action: ActionRead, Effect: EffectAllow},
		{Resource: ResourceProject, Action: ActionAll, Effect: EffectAllow},
		{Resource: ResourceUser, Action: ActionRead, Effect: EffectAllow},
		{Resource: ResourceRole, Action: ActionRead, Effect: EffectAllow},
	},
	RoleGuest: {
		// Guest read-only applications and workspaces
		{Resource: ResourceApplication, Action: ActionRead, Effect: EffectAllow},
		{Resource: ResourceWorkspace, Action: ActionRead, Effect: EffectAllow},
		{Resource: ResourceAll, Action: ActionRead, Effect: EffectAllow},
	},
}

// MatchPermission checks if permission matches (supports * wildcard)
func MatchPermission(ruleResource, ruleAction, reqResource, reqAction string) bool {
	return (ruleResource == "*" || ruleResource == reqResource) &&
		(ruleAction == "*" || ruleAction == reqAction)
}
