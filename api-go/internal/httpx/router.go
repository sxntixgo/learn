package httpx

import (
	"fmt"
	"net/http"
)

// Router reproduces find-my-way's observable behavior, which differs from
// net/http in three ways e2e-api/transport.test.ts pins:
//
//   - HEAD is auto-exposed for every GET route and runs the same handler
//     (exposeHeadRoute); net/http discards the body itself.
//   - There is no automatic 405. A known path with an unknown method is just
//     another 404 with Fastify's default JSON envelope naming METHOD:path.
//     http.ServeMux answers 405 here, which is exactly why this is not one.
//   - Unknown routes get {"statusCode":404,"error":"Not Found","message":
//     "Route GET:/x not found"} — never HTML, never a bare {"message":...}.
type Router struct {
	routes map[string]http.HandlerFunc
}

func NewRouter() *Router {
	return &Router{routes: map[string]http.HandlerFunc{}}
}

// GET registers the GET route and its auto-exposed HEAD twin.
func (rt *Router) GET(path string, h http.HandlerFunc) {
	rt.routes["GET "+path] = h
	rt.routes["HEAD "+path] = h
}

func (rt *Router) POST(path string, h http.HandlerFunc) {
	rt.routes["POST "+path] = h
}

// PATCH has no body-parsing surprise here (routesWithBody already lists it);
// Fastify parses for writes, and /me is the first PATCH route.
func (rt *Router) PATCH(path string, h http.HandlerFunc) {
	rt.routes["PATCH "+path] = h
}

// routesWithBody lists the methods whose requests run through the content-type
// parser before the handler — Fastify parses for writes, not for reads.
var routesWithBody = map[string]bool{"POST": true, "PUT": true, "PATCH": true, "DELETE": true}

func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	h, ok := rt.routes[r.Method+" "+path]
	if !ok {
		WriteError(w, NewFrameworkError(http.StatusNotFound, fmt.Sprintf("Route %s:%s not found", r.Method, path)))
		return
	}

	if routesWithBody[r.Method] {
		body, failure := ParseBody(r)
		if failure != nil {
			WriteError(w, failure)
			return
		}
		r = WithBody(r, body)
	}

	h(w, r)
}
