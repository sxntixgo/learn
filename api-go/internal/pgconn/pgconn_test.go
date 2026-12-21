package pgconn

import (
	"strings"
	"testing"
)

// Expectations below were taken from the WHATWG URL behaviour of
// the Node-era pg-conn script (new URL(...).hostname/.port/... plus
// decodeURIComponent), so both ports agree on the same strings.

func TestParseFullConnectionString(t *testing.T) {
	parts, err := Parse("postgres://learn:secret@db.example:6432/learn_dev")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := Parts{"db.example", "6432", "learn", "secret", "learn_dev"}
	if parts != want {
		t.Errorf("parts = %+v, want %+v", parts, want)
	}
}

func TestParseDefaultsAndPercentDecoding(t *testing.T) {
	parts, err := Parse("postgres://u%40co:p%40ss%2Bw@h:5433/my%20db?sslmode=disable")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := Parts{"h", "5433", "u@co", "p@ss+w", "my db"}
	if parts != want {
		t.Errorf("parts = %+v, want %+v", parts, want)
	}

	// No host, no port, no user: the localhost/5432 defaults apply, exactly as
	// url.hostname || 'localhost' and url.port || '5432' do in pg-conn.ts.
	parts, err = Parse("postgres:///learn_dev")
	if err != nil {
		t.Fatalf("Parse(hostless): %v", err)
	}
	want = Parts{"localhost", "5432", "", "", "learn_dev"}
	if parts != want {
		t.Errorf("hostless parts = %+v, want %+v", parts, want)
	}
}

func TestParseRejectsMissingDatabaseName(t *testing.T) {
	_, err := Parse("postgres://learn:pw@h:5432/")
	if err == nil {
		t.Fatal("expected an error for a connection string without a database name")
	}
	want := "Connection string has no database name: postgres://learn:***@h:5432/"
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}
}

func TestParseRejectsNonURL(t *testing.T) {
	if _, err := Parse("definitely not a url"); err == nil {
		t.Fatal("expected an error for a string that is not a URL")
	}
}

func TestRedact(t *testing.T) {
	tests := []struct{ in, want string }{
		{"postgres://learn:secret@db.example:6432/learn_dev", "postgres://learn:***@db.example:6432/learn_dev"},
		// The username's own percent-encoding and the query survive; only the
		// password is blanked.
		{"postgres://u%40co:p%40ss%2Bw@h:5433/my%20db?sslmode=disable", "postgres://u%40co:***@h:5433/my%20db?sslmode=disable"},
		{"postgres:///learn_dev", "postgres:///learn_dev"},
		{"postgres://learn:pw@h:5432/", "postgres://learn:***@h:5432/"},
		// No password to blank — the string passes through untouched.
		{"postgres://learn@h/db", "postgres://learn@h/db"},
		// What new URL would have thrown on becomes '***'.
		{"definitely not a url", "***"},
	}
	for _, tc := range tests {
		if got := Redact(tc.in); got != tc.want {
			t.Errorf("Redact(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRedactNeverLeaksPassword(t *testing.T) {
	const pw = "s3cr3t-p@ss"
	got := Redact("postgres://learn:" + pw + "@localhost:5432/learn_test")
	if strings.Contains(got, pw) {
		t.Errorf("redacted string still contains the password: %q", got)
	}
}
