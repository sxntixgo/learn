// Package healthcheck is `learn-api healthcheck`, the container probe the
// distroless image runs in place of curl: GET the API's own /api/v1/health on
// loopback, exit 0 when it answers 200. api/src/healthcheck.ts is the ported
// original and says why this is a committed program rather than an inline
// shell one-liner; the two rules that survive the port are reading API_PORT so
// the probe cannot drift from the bound port, and targeting 127.0.0.1 because
// `localhost` can resolve to ::1 while the server listens on IPv4 only.
package healthcheck

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

const defaultPort = 3001

// checkTimeout mirrors healthcheck.ts's AbortSignal.timeout(4000); the Docker
// HEALTHCHECK gives it 5s, so a hung server is reported as unhealthy rather
// than making the probe wait forever.
const checkTimeout = 4 * time.Second

// URL builds http://127.0.0.1:$API_PORT/api/v1/health. A port that will not
// parse as a number falls back to the default: healthcheck.ts does
// Number(env.API_PORT) || DEFAULT_PORT and must stay able to probe an API it
// is not itself refusing to boot for.
func URL(getenv func(string) string) string {
	port, err := strconv.Atoi(getenv("API_PORT"))
	if err != nil || port == 0 {
		port = defaultPort
	}
	return fmt.Sprintf("http://127.0.0.1:%d/api/v1/health", port)
}

// Check reports whether url answers 200. Any other outcome — a refused
// connection, a DNS failure, a timeout — is false; there is nothing a probe
// can usefully distinguish between them.
func Check(url string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// Command is the subcommand: 0 healthy, 1 not. No output — Docker only reads
// the exit code, and healthcheck.ts prints nothing either.
func Command(getenv func(string) string) int {
	if Check(URL(getenv)) {
		return 0
	}
	return 1
}
