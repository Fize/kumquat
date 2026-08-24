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

	CodeRoleNotFound        = 1101
	CodeDefaultRoleNotFound = 1102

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
	CodeLastAdmin:       "cannot delete the last admin",

	CodeRoleNotFound:        "role not found",
	CodeDefaultRoleNotFound: "default role not found",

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
