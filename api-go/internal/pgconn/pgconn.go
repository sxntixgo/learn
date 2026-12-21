// Package pgconn is the Go port of the retired Node implementation: the minimal
// postgres connection-string parsing shared by the backup and restore CLIs.
//
// Both need to invoke pg_dump/pg_restore, which take host/port/user/dbname as
// separate flags. Passing the whole connection string (with an embedded
// password) as a single CLI argument would put the password in argv, visible
// to anything that can list processes and to any log line capturing the
// invoked command. Splitting it lets the password travel only via PGPASSWORD
// in the child process's environment.
package pgconn

import (
	"fmt"
	"net/url"
	"strings"
)

// Parts mirrors PgConnectionParts in pg-conn.ts.
type Parts struct {
	Host     string
	Port     string
	User     string
	Password string
	Database string
}

// Parse splits a postgres:// connection string into its parts, exactly as
// parseConnectionString does: host defaults to localhost, port to 5432, and
// an empty database name is an error naming the REDACTED string (connection
// strings end up in operator logs; passwords must not).
func Parse(connectionString string) (Parts, error) {
	u, err := url.Parse(connectionString)
	// WHATWG's new URL throws on anything without a scheme; Go's parser is
	// lenient, so enforce the same "absolute URL" bar. An EMPTY host stays
	// legal — postgres:///dbname means localhost, per the defaults below.
	if err != nil || u.Scheme == "" {
		return Parts{}, fmt.Errorf("invalid postgres connection string")
	}
	// net/url already percent-decodes userinfo and path — the equivalent of
	// WHATWG's encoded username/pathname run through decodeURIComponent.
	database := strings.TrimPrefix(u.Path, "/")
	if database == "" {
		return Parts{}, fmt.Errorf("Connection string has no database name: %s", Redact(connectionString))
	}
	user := ""
	password := ""
	if u.User != nil {
		user = u.User.Username()
		password, _ = u.User.Password()
	}
	host := u.Hostname()
	if host == "" {
		host = "localhost"
	}
	port := u.Port()
	if port == "" {
		port = "5432"
	}
	return Parts{Host: host, Port: port, User: user, Password: password, Database: database}, nil
}

// Redact returns the same connection string with the password blanked to
// *** — safe to print or log. Node re-serializes through URL.toString(); this
// splices in place instead because Go's url.URL.String() would percent-encode
// the asterisks, and these strings appear verbatim in error messages.
func Redact(connectionString string) string {
	i := strings.Index(connectionString, "://")
	if i < 0 {
		return "***" // new URL would have thrown here
	}
	rest := connectionString[i+3:]
	authEnd := len(rest)
	if s := strings.IndexAny(rest, "/?#"); s >= 0 && s < authEnd {
		authEnd = s
	}
	at := strings.Index(rest[:authEnd], "@")
	if at < 0 {
		return connectionString // no userinfo, nothing to blank
	}
	colon := strings.LastIndex(rest[:at], ":")
	if colon < 0 || colon+1 == at {
		return connectionString // username only, or empty password: url.password was falsy
	}
	return connectionString[:i+3+colon+1] + "***" + rest[at:]
}
