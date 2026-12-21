package backup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Port of the retired Node implementation: both cases drive a real pg_dump against
// TEST_DATABASE_URL, so both skip without it.

func testDatabaseURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skipf("TEST_DATABASE_URL is not set")
	}
	return url
}

func TestWritesTimestampedCustomFormatDumpAndReportsItsSize(t *testing.T) {
	connectionString := testDatabaseURL(t)
	scratchDir := t.TempDir()

	result, err := Run(context.Background(), connectionString, Options{OutDir: scratchDir, Keep: 7})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	name := filepath.Base(result.File)
	if !regexp.MustCompile(`^learn-app-\d{8}-\d{6}\.dump$`).MatchString(name) {
		t.Errorf("file name %q does not match the backup naming pattern", name)
	}
	if info, err := os.Stat(result.File); err != nil || info.Size() == 0 {
		t.Errorf("dump file missing or empty: %v", err)
	}
	if result.Bytes <= 0 {
		t.Errorf("bytes = %d, want > 0", result.Bytes)
	}
	if len(result.DeletedFiles) != 0 {
		t.Errorf("deletedFiles = %v, want none", result.DeletedFiles)
	}
}

func TestPrunesToNewestNAndNeverTouchesOtherFiles(t *testing.T) {
	connectionString := testDatabaseURL(t)
	scratchDir := t.TempDir()

	// 9 fake backups at successive seconds, oldest first, plus one file that
	// matches nothing this tool is allowed to delete.
	for i := 0; i < 9; i++ {
		fileName := filepath.Join(scratchDir, fmt.Sprintf("learn-app-20260101-0000%02d.dump", i))
		if err := os.WriteFile(fileName, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const decoy = "not-a-backup.txt"
	if err := os.WriteFile(filepath.Join(scratchDir, decoy), []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The real backup created here becomes the 10th, newest file — at
	// 000009, one second after the last fake — so with keep=3 exactly the
	// three newest (000007, 000008, 000009) should survive.
	result, err := Run(context.Background(), connectionString, Options{
		OutDir: scratchDir,
		Keep:   3,
		Now:    time.Date(2026, 1, 1, 0, 0, 9, 0, time.Local),
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(result.DeletedFiles) != 7 {
		t.Errorf("deletedFiles = %v (%d deleted), want 7", result.DeletedFiles, len(result.DeletedFiles))
	}

	entries, err := os.ReadDir(scratchDir)
	if err != nil {
		t.Fatal(err)
	}
	var remainingBackups []string
	hasDecoy := false
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".dump") {
			remainingBackups = append(remainingBackups, e.Name())
		}
		if e.Name() == decoy {
			hasDecoy = true
		}
	}

	want := []string{
		"learn-app-20260101-000007.dump",
		"learn-app-20260101-000008.dump",
		"learn-app-20260101-000009.dump",
	}
	if strings.Join(remainingBackups, ",") != strings.Join(want, ",") {
		t.Errorf("remaining dumps = %v, want %v", remainingBackups, want)
	}
	// The decoy file is untouched — retention only ever deletes files
	// matching its own naming pattern.
	if !hasDecoy {
		t.Errorf("%s was deleted or never present", decoy)
	}
}

func TestFormatBytes(t *testing.T) {
	tests := []struct {
		in   int64
		want string
	}{
		{0, "0 B"},
		{1023, "1023 B"},
		{1024, "1.0 KB"},
		// 3328/1024 is exactly 3.25: JS toFixed(1) rounds the tie up and Go's
		// %.1f alone would round it down — formatBytes exists for this case.
		{3328, "3.3 KB"},
		{1536, "1.5 KB"},
		{1024 * 1024, "1.0 MB"},
		{5 * 1024 * 1024 * 1024, "5.0 GB"},
	}
	for _, tc := range tests {
		if got := formatBytes(tc.in); got != tc.want {
			t.Errorf("formatBytes(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestKeepValue(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{"3", 3},
		{" 7 ", 7},
		{"1", 1},
	} {
		if got, ok := keepValue(tc.raw); !ok || got != tc.want {
			t.Errorf("keepValue(%q) = (%d, %v), want (%d, true)", tc.raw, got, ok, tc.want)
		}
	}
	for _, raw := range []string{"", "0", "-2", "3x", "1.5"} {
		if got, ok := keepValue(raw); ok {
			t.Errorf("keepValue(%q) = (%d, true), want rejected", raw, got)
		}
	}
}
