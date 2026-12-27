package httpx

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// Router reproduces find-my-way's observable behavior, which differs from
// net/http in three ways e2e-api/transport.test.ts pins:
//
//   - HEAD is auto-exposed for every GET route and runs the same handler
//     (exposeHeadRoute); net/http discards the body itself.
//   - There is no automatic 405. A known path with an unknown method is just
//     another 404 with Fastify's default JSON envelope naming METHOD:path.
//   - Unknown routes get {"statusCode":404,"error":"Not Found","message":
//     "Route GET:/x not found"} — never HTML, never a bare {"message":...}.
//
// Paths may carry `:name` segments (find-my-way's params). Matching is per
// segment with static-over-param priority at the same position — so
// /courses/manage wins over /courses/:courseSlug regardless of registration
// order — and among competing param patterns, first registered wins. The API
// has no two shapes that compete beyond that; find-my-way's full radix tree
// is not worth reproducing for a closed route table. Params are read with
// Param(r, "name").
type Router struct {
	routes map[string]http.HandlerFunc // exact paths, keyed "METHOD /path"
	params []paramRoute                // :param patterns, in registration order
	// rawBody holds the static "METHOD /path" keys whose requests skip the
	// JSON parser and go through ParseImageBody instead (the avatar upload).
	rawBody map[string]bool
	// ownBody holds the static "METHOD /path" keys whose handler reads (and caps)
	// the body itself: no parser runs before it (the Feedback button's multipart form).
	ownBody map[string]bool
}

type paramRoute struct {
	method   string
	segments []string // split on "/", params stored as ":name"
	handler  http.HandlerFunc
}

func NewRouter() *Router {
	return &Router{routes: map[string]http.HandlerFunc{}, rawBody: map[string]bool{}, ownBody: map[string]bool{}}
}

// GET registers the GET route and its auto-exposed HEAD twin.
func (rt *Router) GET(path string, h http.HandlerFunc) {
	rt.register(http.MethodGet, path, h)
	rt.register(http.MethodHead, path, h)
}

func (rt *Router) POST(path string, h http.HandlerFunc)   { rt.register(http.MethodPost, path, h) }
func (rt *Router) PUT(path string, h http.HandlerFunc)    { rt.register(http.MethodPut, path, h) }
func (rt *Router) PATCH(path string, h http.HandlerFunc)  { rt.register(http.MethodPatch, path, h) }
func (rt *Router) DELETE(path string, h http.HandlerFunc) { rt.register(http.MethodDelete, path, h) }

// PUTRaw registers a PUT route whose body is an image buffer, not JSON — the
// Fastify seam of addContentTypeParser(image/*, parseAs:'buffer'). Static paths
// only; that is all the API has.
func (rt *Router) PUTRaw(path string, h http.HandlerFunc) {
	rt.register(http.MethodPut, path, h)
	rt.rawBody[http.MethodPut+" "+path] = true
}

// POSTOwnBody registers a POST route whose handler reads the body itself, with its
// own content type and size limit. Static paths only.
func (rt *Router) POSTOwnBody(path string, h http.HandlerFunc) {
	rt.register(http.MethodPost, path, h)
	rt.ownBody[http.MethodPost+" "+path] = true
}

func (rt *Router) register(method, path string, h http.HandlerFunc) {
	if strings.Contains(path, ":") {
		rt.params = append(rt.params, paramRoute{method: method, segments: splitPath(path), handler: h})
		return
	}
	rt.routes[method+" "+path] = h
}

// lookup resolves method+path the way find-my-way does: exact paths first,
// then param patterns with static segments beating `:param` at the same
// position. Returns nil when nothing matches.
func (rt *Router) lookup(method, path string) (http.HandlerFunc, map[string]string) {
	if h, ok := rt.routes[method+" "+path]; ok {
		return h, nil
	}

	segs := splitPath(path)
	best := rt.bestParam(method, segs)
	if best == nil {
		return nil, nil
	}

	var params map[string]string
	for j, s := range best.segments {
		if strings.HasPrefix(s, ":") {
			if params == nil {
				params = map[string]string{}
			}
			params[s[1:]] = segs[j]
		}
	}
	return best.handler, params
}

// bestParam finds the most specific registered `:param` pattern for method and
// segments: more static segments win; a tie keeps the earlier registration
// (find-my-way's order among equals). nil when none matches.
func (rt *Router) bestParam(method string, segs []string) *paramRoute {
	var best *paramRoute
	bestStatic := -1
	for i := range rt.params {
		cand := &rt.params[i]
		if cand.method != method || len(cand.segments) != len(segs) {
			continue
		}
		match := true
		staticCount := 0
		for j, s := range cand.segments {
			if strings.HasPrefix(s, ":") {
				continue
			}
			if s != segs[j] {
				match = false
				break
			}
			staticCount++
		}
		if !match {
			continue
		}
		if best == nil || staticCount > bestStatic {
			best, bestStatic = cand, staticCount
		}
	}
	return best
}

// Pattern returns the registered route pattern that would serve method+path —
// "POST /api/v1/courses/:courseSlug" — or "" when no route matches. The audit
// trail's RouteFromMux hook uses it so events carry stable routes, not raw
// paths with ids in them.
func (rt *Router) Pattern(method, path string) string {
	if _, ok := rt.routes[method+" "+path]; ok {
		return method + " " + path
	}
	if best := rt.bestParam(method, splitPath(path)); best != nil {
		return method + " /" + strings.Join(best.segments, "/")
	}
	return ""
}

func splitPath(path string) []string {
	return strings.Split(strings.Trim(path, "/"), "/")
}

// ctxKeyParams keys the route params carried on the request context.
type ctxKeyParams struct{}

// Param returns the named `:param` captured for this request, or "" when the
// route has no such param (mirrors Fastify's request.params being per-route).
func Param(r *http.Request, name string) string {
	params, _ := r.Context().Value(ctxKeyParams{}).(map[string]string)
	return params[name]
}

// routesWithBody lists the methods whose requests run through the content-type
// parser before the handler — Fastify parses for writes, not for reads.
var routesWithBody = map[string]bool{"POST": true, "PUT": true, "PATCH": true, "DELETE": true}

func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	h, params := rt.lookup(r.Method, path)
	if h == nil {
		WriteError(w, NewFrameworkError(http.StatusNotFound, fmt.Sprintf("Route %s:%s not found", r.Method, path)))
		return
	}

	if params != nil {
		r = r.WithContext(context.WithValue(r.Context(), ctxKeyParams{}, params))
	}

	if routesWithBody[r.Method] && !rt.ownBody[r.Method+" "+path] {
		var body Body
		var failure *FrameworkError
		if rt.rawBody[r.Method+" "+path] {
			body, failure = ParseImageBody(r)
		} else {
			body, failure = ParseBody(r)
		}
		if failure != nil {
			WriteError(w, failure)
			return
		}
		r = WithBody(r, body)
	}

	h(w, r)
}
