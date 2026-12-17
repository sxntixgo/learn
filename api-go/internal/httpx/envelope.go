// Package httpx is the transport layer the routes share: Fastify's wire
// behavior reproduced on net/http — the framework error envelopes a Go server
// must answer identically (e2e-api/transport.test.ts pins each of these),
// body parsing with Fastify's content-type and size rules, HEAD-as-GET
// routing, no automatic 405, and the security-header onSend hook.
package httpx

import (
	"encoding/json"
	"net/http"
)

// ErrorText is Fastify's status-name vocabulary: its envelopes print these
// exact strings in `error` (http.StatusText renamed 413 on modern Go).
var ErrorText = map[int]string{
	http.StatusBadRequest:            "Bad Request",
	http.StatusUnauthorized:          "Unauthorized",
	http.StatusForbidden:             "Forbidden",
	http.StatusNotFound:              "Not Found",
	http.StatusConflict:              "Conflict",
	http.StatusGone:                  "Gone",
	http.StatusRequestEntityTooLarge: "Request Entity Too Large",
	http.StatusUnsupportedMediaType:  "Unsupported Media Type",
	http.StatusTooManyRequests:       "Too Many Requests",
	http.StatusInternalServerError:   "Internal Server Error",
}

// FrameworkError is the envelope Fastify serializes for errors that never
// reach a handler — statusCode + error + message, no `validation` key. The
// content-type parser's refusals additionally carry its custom code (e.g.
// FST_ERR_CTP_INVALID_MEDIA_TYPE); ordinary framework errors do not, hence
// omitempty.
type FrameworkError struct {
	StatusCode int    `json:"statusCode"`
	Code       string `json:"code,omitempty"`
	Error      string `json:"error"`
	Message    string `json:"message"`
}

func NewFrameworkError(status int, message string) *FrameworkError {
	name := ErrorText[status]
	if name == "" {
		name = http.StatusText(status)
	}
	return &FrameworkError{StatusCode: status, Error: name, Message: message}
}

// WriteJSON sends an application/json response the way Fastify's default
// serializer does — same content type, keys in struct order.
func WriteJSON(w http.ResponseWriter, status int, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		WriteError(w, NewFrameworkError(http.StatusInternalServerError, "Internal Server Error"))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// WriteMessage sends the application envelope — { message } only, no
// statusCode/error pair. Routes refuse with this; the framework never does.
func WriteMessage(w http.ResponseWriter, status int, message string) {
	WriteJSON(w, status, struct {
		Message string `json:"message"`
	}{message})
}

// WriteError sends a FrameworkError envelope.
func WriteError(w http.ResponseWriter, e *FrameworkError) {
	WriteJSON(w, e.StatusCode, e)
}
