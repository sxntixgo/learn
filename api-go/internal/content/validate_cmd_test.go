package content

// Port of the retired Node implementation to in-process Go tests against
// ValidateCommand (the TS suite spawns node subprocesses; here the command IS
// the function, so exit code and writers are observable directly). Fixture
// directories are reused from tools/test-fixtures via repoRoot, exactly as
// validate_dir_test.go addresses them.

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fixturePath resolves one directory under tools/test-fixtures. Shared with
// scaffold_test.go — both ported suites read the same fixtures as Node does.
func fixturePath(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join(repoRoot(t), "tools", "test-fixtures", name)
}

func runValidateCommand(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := ValidateCommand(args, os.Getenv, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestValidateCommand(t *testing.T) {
	tests := []struct {
		name        string
		fixture     string // "" means run without a directory argument
		wantExit    int
		stdoutHas   []string
		stderrHas   []string
		stdoutRe    []*regexp.Regexp
		stderrRe    []*regexp.Regexp
		minStderrLn int
	}{
		{
			name:      "no argument prints usage",
			wantExit:  1,
			stderrHas: []string{"Usage: npm run validate -- <dir>\n"},
		},
		{
			name:      "valid fixture exits 0 with slug and counts",
			fixture:   "valid-course",
			wantExit:  0,
			stdoutHas: []string{"fixture-course"},
			stdoutRe:  []*regexp.Regexp{regexp.MustCompile(`1 module`), regexp.MustCompile(`2 lesson`)},
		},
		{
			name:      "bad hue names the JSON-Pointer path",
			fixture:   "bad-hue-course",
			wantExit:  1,
			stderrHas: []string{"/tracks/0/hue"},
		},
		{
			name:      "missing lesson names the file",
			fixture:   "missing-lesson-course",
			wantExit:  1,
			stderrHas: []string{"modules/01-intro/does-not-exist.md"},
		},
		{
			name:      "invalid lesson kind names the file",
			fixture:   "bad-kind-course",
			wantExit:  1,
			stderrHas: []string{"modules/01-intro/bad-kind.md"},
			stderrRe:  []*regexp.Regexp{regexp.MustCompile(`(?i)kind`)},
		},
		{
			name:      "quiz block exits 0",
			fixture:   "quiz-course",
			wantExit:  0,
			stdoutHas: []string{"quiz-fixture-course"},
			stdoutRe:  []*regexp.Regexp{regexp.MustCompile(`1 module`), regexp.MustCompile(`1 lesson`)},
		},
		{
			name:      "quiz without correct answer names the choices array",
			fixture:   "quiz-no-correct-course",
			wantExit:  1,
			stderrHas: []string{"modules/01-intro/quiz-one.md", "/1/questions/1/choices"},
			stderrRe:  []*regexp.Regexp{regexp.MustCompile(`(?i)contain`)},
		},
		{
			name:      "inline chart, CSV sidecar and figure exit 0",
			fixture:   "chart-figure-course",
			wantExit:  0,
			stdoutHas: []string{"chart-figure-fixture-course"},
			stdoutRe:  []*regexp.Regexp{regexp.MustCompile(`1 module`), regexp.MustCompile(`3 lesson`)},
		},
		{
			name:      "chart with no data names the chart",
			fixture:   "chart-no-data-course",
			wantExit:  1,
			stderrHas: []string{"modules/01-intro/chart.md", "/0/data"},
		},
		{
			name:      "non-numeric chart value names the pointer",
			fixture:   "chart-bad-value-course",
			wantExit:  1,
			stderrHas: []string{"modules/01-intro/chart.md", "/0/data/0/value"},
		},
		{
			name:      "unknown chart kind names the pointer",
			fixture:   "chart-unknown-kind-course",
			wantExit:  1,
			stderrHas: []string{"modules/01-intro/chart.md", "/0/kind"},
		},
		{
			name:      "figure with no caption names the file",
			fixture:   "figure-no-caption-course",
			wantExit:  1,
			stderrHas: []string{"modules/01-intro/figure.md"},
			stderrRe:  []*regexp.Regexp{regexp.MustCompile(`(?i)caption`)},
		},
		{
			name:      "missing chart CSV sidecar names the csv",
			fixture:   "chart-missing-csv-course",
			wantExit:  1,
			stderrHas: []string{"modules/01-intro/chart.md", "enrollment.csv"},
			stderrRe:  []*regexp.Regexp{regexp.MustCompile(`(?i)not found`)},
		},
		{
			name:        "every problem is printed, not just the first",
			fixture:     "multi-problem-course",
			wantExit:    1,
			stderrHas:   []string{"modules/01-intro/does-not-exist.md", "modules/01-intro/bad-kind.md"},
			minStderrLn: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{}
			if tc.fixture != "" {
				args = append(args, fixturePath(t, tc.fixture))
			}
			code, stdout, stderr := runValidateCommand(args...)

			if code != tc.wantExit {
				t.Fatalf("exit code = %d, want %d\nstdout: %s\nstderr: %s", code, tc.wantExit, stdout, stderr)
			}
			for _, want := range tc.stdoutHas {
				if !strings.Contains(stdout, want) {
					t.Errorf("stdout %q does not contain %q", stdout, want)
				}
			}
			for _, re := range tc.stdoutRe {
				if !re.MatchString(stdout) {
					t.Errorf("stdout %q does not match %s", stdout, re)
				}
			}
			for _, want := range tc.stderrHas {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr %q does not contain %q", stderr, want)
				}
			}
			for _, re := range tc.stderrRe {
				if !re.MatchString(stderr) {
					t.Errorf("stderr %q does not match %s", stderr, re)
				}
			}
			if tc.minStderrLn > 0 && len(strings.Split(strings.TrimSpace(stderr), "\n")) < tc.minStderrLn {
				t.Errorf("stderr has fewer than %d problem lines:\n%s", tc.minStderrLn, stderr)
			}
		})
	}
}
