package errors

const (
	CodeOK           = 0
	CodeBadRequest   = 400
	CodeUnauthorized = 401
	CodeForbidden    = 403
	CodeNotFound     = 404
	CodeConflict     = 409
	CodeInternal     = 500

	CodeUserNotFound    = 1001
	CodeUserExists      = 1002
	CodeInvalidPassword = 1003
	CodeUsernameExists  = 1004
	CodeEmailExists     = 1005
	CodeLastAdmin       = 1006
	CodeUserDisabled    = 1007
	CodeSelfAction      = 1008

	CodeRoleNotFound        = 1101
	CodeDefaultRoleNotFound = 1102
	CodeRoleExists          = 1103
	CodeRoleBuiltin         = 1104
	CodeRoleInUse           = 1105
	CodeEscalation          = 1106

	CodeModuleNotFound    = 1201
	CodeModuleHasChildren = 1202

	CodeProjectNotFound = 1301

	CodeInvalidToken      = 1401
	CodeTokenExpired      = 1402
	CodeMissingAuthHeader = 1403
)

var codeMessages = map[int]string{
	CodeOK:           "success",
	CodeBadRequest:   "bad request",
	CodeUnauthorized: "unauthorized",
	CodeForbidden:    "forbidden",
	CodeNotFound:     "not found",
	CodeConflict:     "conflict",
	CodeInternal:     "internal server error",

	CodeUserNotFound:    "user not found",
	CodeUserExists:      "user already exists",
	CodeInvalidPassword: "invalid password",
	CodeUsernameExists:  "username already exists",
	CodeEmailExists:     "email already exists",
	CodeLastAdmin:       "cannot remove the last active admin",
	CodeUserDisabled:    "user is disabled",
	CodeSelfAction:      "you cannot do this to your own account",

	CodeRoleNotFound:        "role not found",
	CodeDefaultRoleNotFound: "default role not found",
	CodeRoleExists:          "role already exists",
	CodeRoleBuiltin:         "builtin roles cannot be changed this way",
	CodeRoleInUse:           "role is assigned to users",
	CodeEscalation:          "you cannot grant permissions you do not have",

	CodeModuleNotFound:    "module not found",
	CodeModuleHasChildren: "module has children, cannot delete",

	CodeProjectNotFound: "project not found",

	CodeInvalidToken:      "invalid token",
	CodeTokenExpired:      "token expired",
	CodeMissingAuthHeader: "missing authorization header",
}

func GetMessage(code int) string {
	if msg, ok := codeMessages[code]; ok {
		return msg
	}
	return "unknown error"
}
