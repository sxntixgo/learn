// Package backup is the Go port of the retired Node implementation: `learn-api backup`
// runs pg_dump -Fc against DATABASE_URL into a timestamped file and prunes
// the output directory down to the newest N dumps. Output lines and exit
// codes mirror the Node CLI one-for-one.
package backup

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sxntixgo/learn/api-go/internal/pgconn"
)

// DefaultKeep mirrors DEFAULT_KEEP in backup.ts.
const DefaultKeep = 7

// defaultOutDir is where dumps land when --out is not given. The Node CLI
// resolves <repo>/backups relative to its own module file; a compiled binary
// has no such anchor, so this one resolves "backups" against the working
// directory — run it from the repo root for the same result.
const defaultOutDir = "backups"

// backupFilenameRe is the only filename pattern retention pruning may ever
// touch: one misconfigured --out away from deleting something that isn't a
// backup at all (backup.ts says so at length).
var backupFilenameRe = regexp.MustCompile(`^learn-app-\d{8}-\d{6}\.dump$`)

// Result mirrors BackupResult.
type Result struct {
	File         string
	Bytes        int64
	DeletedFiles []string
}

// Options mirrors BackupOptions. OutDir "" means the default; Keep 0 means
// DefaultKeep (the CLI validates --keep as >= 1 before ever calling Run);
// Now zero means time.Now() — tests inject a fixed clock, exactly as Node's
// opts.now does.
type Options struct {
	OutDir string
	Keep   int
	Now    time.Time
}

// timestamp is the YYYYMMDD-HHMMSS stamp from the LOCAL wall-clock parts,
// like date.getFullYear()/getHours()/... in backup.ts.
func timestamp(t time.Time) string { return t.Format("20060102-150405") }

// Run writes a custom-format dump (compressed, selectively restorable —
// never plain SQL) of connectionString into OutDir, then prunes down to the
// newest Keep backups.
func Run(ctx context.Context, connectionString string, opts Options) (Result, error) {
	outDir := opts.OutDir
	if outDir == "" {
		outDir = defaultOutDir
	}
	keep := opts.Keep
	if keep == 0 {
		keep = DefaultKeep
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return Result{}, err
	}

	file := filepath.Join(outDir, fmt.Sprintf("learn-app-%s.dump", timestamp(now)))
	parts, err := pgconn.Parse(connectionString)
	if err != nil {
		return Result{}, err
	}

	// Host/port/user/dbname as separate flags, password only via PGPASSWORD —
	// never in argv, and never in a log line (nothing below logs the command).
	cmd := exec.CommandContext(ctx, "pg_dump",
		"-h", parts.Host, "-p", parts.Port, "-U", parts.User, "-Fc", "-f", file, parts.Database)
	cmd.Env = append(os.Environ(), "PGPASSWORD="+parts.Password)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.Remove(file) // half a dump would count as one, and push a good one out
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return Result{}, fmt.Errorf("pg_dump failed: %s", msg)
	}

	info, err := os.Stat(file)
	if err != nil {
		return Result{}, err
	}
	deleted, err := pruneOldBackups(outDir, keep)
	if err != nil {
		return Result{}, err
	}
	return Result{File: file, Bytes: info.Size(), DeletedFiles: deleted}, nil
}

// pruneOldBackups deletes the oldest dumps beyond `keep`. The lexical sort is
// chronological here: the fixed-width, zero-padded YYYYMMDD-HHMMSS timestamp
// sorts identically as a string and as a date.
func pruneOldBackups(dir string, keep int) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var backups []string
	for _, e := range entries {
		if backupFilenameRe.MatchString(e.Name()) {
			backups = append(backups, e.Name())
		}
	}
	sort.Strings(backups)

	excess := len(backups) - keep
	if excess <= 0 {
		return nil, nil
	}
	toDelete := backups[:excess]
	var deleted []string
	for _, f := range toDelete {
		if err := os.Remove(filepath.Join(dir, f)); err != nil {
			return deleted, err
		}
		deleted = append(deleted, f)
	}
	return deleted, nil
}

// formatBytes matches JS `${value.toFixed(1)} ${unit}`: one decimal. The
// explicit round-half-up mirrors toFixed's tie rule (3_328 B is "3.3 KB" in
// both ports; Go's %.1f alone would round the exact tie down).
func formatBytes(bytes int64) string {
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	value := float64(bytes) / 1024
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	return fmt.Sprintf("%.1f %s", math.Round(value*10)/10, units[unit])
}

// keepValue mirrors Number(s) + Number.isInteger(...) for --keep: trimmed
// whitespace, empty string is 0 (and so rejected), "3x" is NaN (rejected).
func keepValue(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false // Number("") === 0 -> fails the >= 1 check
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || v != math.Trunc(v) || v < 1 {
		return 0, false
	}
	return int(v), true
}

// Command implements `learn-api backup [--out <dir>] [--keep N]`. Like the
// Node CLI it reads DATABASE_URL first and ignores unknown arguments; unlike
// it, no .env file is consulted — the real environment is the only source.
func Command(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	connectionString := getenv("DATABASE_URL")
	if connectionString == "" {
		fmt.Fprintln(stderr, "DATABASE_URL is not set")
		return 1
	}

	var outDir string
	var keep int
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--out" && i+1 < len(args):
			outDir = args[i+1]
			i++
		case args[i] == "--keep" && i+1 < len(args):
			raw := args[i+1]
			i++
			v, ok := keepValue(raw)
			if !ok {
				fmt.Fprintf(stderr, "--keep must be a positive integer, got: %s\n", raw)
				return 1
			}
			keep = v
		}
	}

	result, err := Run(context.Background(), connectionString, Options{OutDir: outDir, Keep: keep})
	if err != nil {
		fmt.Fprintln(stderr, "Backup failed: "+err.Error())
		return 1
	}

	fmt.Fprintf(stdout, "%s (%s)\n", result.File, formatBytes(result.Bytes))
	if len(result.DeletedFiles) > 0 {
		fmt.Fprintf(stdout, "Pruned %d old backup(s): %s\n", len(result.DeletedFiles), strings.Join(result.DeletedFiles, ", "))
	}
	return 0
}
