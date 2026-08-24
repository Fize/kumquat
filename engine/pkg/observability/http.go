package observability

import (
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

func NewHTTPHandler(handler http.Handler, name string) http.Handler {
	if !tracerEnabled {
		return handler
	}
	return otelhttp.NewHandler(handler, name)
}

func NewHTTPHandlerFunc(handlerFunc http.HandlerFunc, name string) http.HandlerFunc {
	if !tracerEnabled {
		return handlerFunc
	}
	return otelhttp.NewHandler(handlerFunc, name).ServeHTTP
}
