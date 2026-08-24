package middleware

import (
	"fmt"
	"net/http"
	"runtime/debug"

	"github.com/fize/go-ext/log"
	"github.com/fize/kumquat/apiserver/pkg/utils"
	"github.com/gin-gonic/gin"
)

func Recovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if err := recover(); err != nil {
				stack := string(debug.Stack())
				log.ErrorContext(c.Request.Context(), "panic recovered",
					"panic", fmt.Sprintf("%v", err),
					"stack", stack,
					"method", c.Request.Method,
					"path", c.Request.URL.Path,
				)
				c.AbortWithStatusJSON(http.StatusInternalServerError, utils.Response{
					Code:    http.StatusInternalServerError,
					Message: "an unexpected error occurred",
				})
			}
		}()
		c.Next()
	}
}
