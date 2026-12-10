package handler

import "github.com/gin-gonic/gin/binding"

// Request bodies follow the OpenAPI contract, whose objects forbid additional
// properties: an unknown or misspelt field is rejected with 400 instead of
// being silently dropped.
func init() {
	binding.EnableDecoderDisallowUnknownFields = true
}
