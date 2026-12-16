package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// MaxBodyBytes is Fastify's default bodyLimit with no global override.
const MaxBodyBytes = 1_048_576 // 1 MiB

// BodyKind distinguishes what the content-type parser produced — routes must
// tell an absent body from a JSON scalar from a text/plain string, because
// their refusals differ (setup's "A JSON object body is required." only fires
// for valid JSON that is not an object).
type BodyKind int

const (
	BodyNone BodyKind = iota
	BodyJSON
	BodyText
)

// Body is the parsed request body. Value holds the decoded JSON (numbers as
// json.Number via UseNumber, so a raw timezone value re-serializes exactly);
// Text holds text/plain payloads verbatim.
type Body struct {
	Kind  BodyKind
	Value any
	Text  string
}

type bodyKey struct{}

func BodyOf(r *http.Request) Body {
	if b, ok := r.Context().Value(bodyKey{}).(Body); ok {
		return b
	}
	return Body{}
}

func WithBody(r *http.Request, b Body) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), bodyKey{}, b))
}

// ParseBody applies Fastify's content-type contract:
//
//   - application/json (any parameters): empty is a 400 parser refusal, as is
//     malformed JSON; otherwise the decoded value.
//   - text/plain (and fetch's inferred string body): kept as a raw string —
//     Fastify ships this parser by default and lets the route refuse it.
//   - anything else with bytes behind it: 415 before any handler runs.
//   - more than MaxBodyBytes: 413 before the handler runs, so an oversized
//     credential attempt never touches a route's rate limiter.
func ParseBody(r *http.Request) (Body, *FrameworkError) {
	contentType := r.Header.Get("Content-Type")
	raw, err := readCapped(r.Body)
	if err != nil {
		return Body{}, NewFrameworkError(http.StatusRequestEntityTooLarge, "request body too large")
	}

	mediaType, _, _ := strings.Cut(contentType, ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))

	switch mediaType {
	case "":
		if len(raw) == 0 {
			return Body{}, nil
		}
		return Body{}, NewFrameworkError(http.StatusUnsupportedMediaType, "Unsupported Media Type: undefined or unknown")
	case "application/json":
		if len(bytes.TrimSpace(raw)) == 0 {
			return Body{}, NewFrameworkError(http.StatusBadRequest, "Body cannot be empty when content-type is set to 'application/json'")
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var value any
		if err := dec.Decode(&value); err != nil {
			return Body{}, NewFrameworkError(http.StatusBadRequest, "Body deserialization failed: "+err.Error())
		}
		if dec.More() {
			return Body{}, NewFrameworkError(http.StatusBadRequest, "Body deserialization failed: unexpected trailing data")
		}
		return Body{Kind: BodyJSON, Value: value}, nil
	case "text/plain":
		return Body{Kind: BodyText, Text: string(raw)}, nil
	default:
		return Body{}, NewFrameworkError(http.StatusUnsupportedMediaType, "Unsupported Media Type: "+mediaType)
	}
}

func readCapped(body io.ReadCloser) ([]byte, error) {
	if body == nil || body == http.NoBody {
		return nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(body, MaxBodyBytes+1))
	if err != nil {
		return nil, errors.Join(errBodyRead, err)
	}
	if len(raw) > MaxBodyBytes {
		return raw, errTooLarge
	}
	return raw, nil
}

var (
	errTooLarge = errors.New("body too large")
	errBodyRead = errors.New("body read failed")
)
