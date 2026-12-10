package errors

import (
	"errors"
	"fmt"
)

type AppError struct {
	Code    int
	Message string
	Err     error
}

func New(code int, message string) *AppError {
	if message == "" {
		message = GetMessage(code)
	}
	return &AppError{Code: code, Message: message}
}

func Wrap(code int, message string, err error) *AppError {
	if message == "" {
		message = GetMessage(code)
	}
	return &AppError{Code: code, Message: message, Err: err}
}

func WrapCode(code int, err error) *AppError {
	return &AppError{Code: code, Message: GetMessage(code), Err: err}
}

func (e *AppError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Message, e.Err)
	}
	return e.Message
}

func (e *AppError) Unwrap() error {
	return e.Err
}

func (e *AppError) Is(target error) bool {
	t, ok := target.(*AppError)
	if !ok {
		return false
	}
	return e.Code == t.Code
}

func AsAppError(err error) (*AppError, bool) {
	var appErr *AppError
	if errors.As(err, &appErr) {
		return appErr, true
	}
	return nil, false
}

func IsCode(err error, code int) bool {
	appErr, ok := AsAppError(err)
	if !ok {
		return false
	}
	return appErr.Code == code
}

// businessStatus maps business codes to the HTTP status that describes them.
// Unlisted business codes are request validation failures (400).
var businessStatus = map[int]int{
	CodeUserNotFound:        404,
	CodeRoleNotFound:        404,
	CodeModuleNotFound:      404,
	CodeProjectNotFound:     404,
	CodeUserExists:          409,
	CodeUsernameExists:      409,
	CodeEmailExists:         409,
	CodeModuleHasChildren:   409,
	CodeLastAdmin:           403,
	CodeUserDisabled:        401,
	CodeSelfAction:          409,
	CodeRoleExists:          409,
	CodeRoleBuiltin:         409,
	CodeRoleInUse:           409,
	CodeEscalation:          403,
	CodeInvalidToken:        401,
	CodeTokenExpired:        401,
	CodeMissingAuthHeader:   401,
	CodeDefaultRoleNotFound: 500,
}

func (e *AppError) HTTPStatus() int {
	switch {
	case e.Code >= 1000:
		if status, ok := businessStatus[e.Code]; ok {
			return status
		}
		return 400
	case e.Code >= 500:
		return e.Code
	case e.Code >= 400:
		return e.Code
	default:
		return 500
	}
}

func NotFoundError(message string) *AppError {
	return New(CodeNotFound, message)
}

func BadRequestError(message string) *AppError {
	return New(CodeBadRequest, message)
}

func UnauthorizedError(message string) *AppError {
	return New(CodeUnauthorized, message)
}

func ForbiddenError(message string) *AppError {
	return New(CodeForbidden, message)
}

func ConflictError(message string) *AppError {
	return New(CodeConflict, message)
}

func InternalError(message string) *AppError {
	return New(CodeInternal, message)
}
