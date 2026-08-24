package utils

import (
	apperr "github.com/fize/kumquat/apiserver/pkg/errors"
	"github.com/gin-gonic/gin"
)

type Response struct {
	Code    int         `json:"code"`
	Message string      `json:"message"`
	Data    interface{} `json:"data,omitempty"`
}

type PageResult struct {
	Total int64       `json:"total"`
	Page  int         `json:"page"`
	Size  int         `json:"size"`
	List  interface{} `json:"list"`
}

func Success(c *gin.Context, data interface{}) {
	c.JSON(200, Response{Code: 0, Message: "success", Data: data})
}

func SuccessWithMessage(c *gin.Context, message string, data interface{}) {
	c.JSON(200, Response{Code: 0, Message: message, Data: data})
}

func Error(c *gin.Context, httpCode int, code int, message string) {
	c.JSON(httpCode, Response{Code: code, Message: message})
}

func ErrorFromAppError(c *gin.Context, err *apperr.AppError) {
	c.JSON(err.HTTPStatus(), Response{Code: err.Code, Message: err.Message})
}

func ErrorFromErr(c *gin.Context, err error) {
	if appErr, ok := apperr.AsAppError(err); ok {
		ErrorFromAppError(c, appErr)
		return
	}
	msg := err.Error()
	switch {
	case containsAny(msg, "not found"):
		NotFound(c, msg)
	case containsAny(msg, "already exists"):
		Conflict(c, msg)
	case containsAny(msg, "cannot delete", "insufficient", "not allowed"):
		Forbidden(c, msg)
	case containsAny(msg, "invalid", "incorrect", "required"):
		BadRequest(c, msg)
	default:
		BadRequest(c, msg)
	}
}

func BadRequest(c *gin.Context, message string) {
	Error(c, 400, 400, message)
}

func Unauthorized(c *gin.Context, message string) {
	if message == "" {
		message = "unauthorized"
	}
	Error(c, 401, 401, message)
}

func Forbidden(c *gin.Context, message string) {
	if message == "" {
		message = "forbidden"
	}
	Error(c, 403, 403, message)
}

func NotFound(c *gin.Context, message string) {
	if message == "" {
		message = "not found"
	}
	Error(c, 404, 404, message)
}

func Conflict(c *gin.Context, message string) {
	Error(c, 409, 409, message)
}

func InternalError(c *gin.Context, message string) {
	if message == "" {
		message = "internal server error"
	}
	Error(c, 500, 500, message)
}

func PageSuccess(c *gin.Context, total int64, page, size int, list interface{}) {
	Success(c, PageResult{Total: total, Page: page, Size: size, List: list})
}

func ErrorFromMessage(c *gin.Context, msg string) {
	switch {
	case containsAny(msg, "not found"):
		NotFound(c, msg)
	case containsAny(msg, "already exists"):
		Conflict(c, msg)
	case containsAny(msg, "cannot delete", "insufficient", "not allowed"):
		Forbidden(c, msg)
	case containsAny(msg, "invalid", "incorrect", "required"):
		BadRequest(c, msg)
	default:
		BadRequest(c, msg)
	}
}

func containsAny(s string, keywords ...string) bool {
	for _, k := range keywords {
		if len(s) >= len(k) {
			for i := 0; i <= len(s)-len(k); i++ {
				if s[i:i+len(k)] == k {
					return true
				}
			}
		}
	}
	return false
}
