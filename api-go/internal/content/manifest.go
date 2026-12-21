package content

// Go port of the retired Node implementation — manifest loading, the single path
// chokepoint (design §8.1), chart CSV sidecar resolution and the end-to-end
// course loader. Error strings are output contracts here: validate-dir prefixes
// them, loadCourse wraps them and the Node-era validate script prints them verbatim, so
// they mirror the TypeScript character for character.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	yaml "go.yaml.in/yaml/v3"
)

type CourseManifest = map[string]any

// The manifest is read before any path check exists to protect it, so
// findManifestFile gets resolveLessonPath's symlink rule directly: a
// course.yaml linking to /etc/shadow would otherwise be read, fail to parse and
// have the file it could not parse quoted back at the operator.
var manifestFilenames = []string{"course.yaml", "course.yml"}

func findManifestFile(dir string) (string, error) {
	for _, name := range manifestFilenames {
		candidate := filepath.Join(dir, name)
		if !pathExists(candidate) {
			continue
		}
		info, err := os.Lstat(candidate)
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%s is a symbolic link — refusing to read it (content repos may not contain symlinks).", name)
		}
		return candidate, nil
	}
	return "", fmt.Errorf("No course manifest found in %s (expected one of: %s).", dir, strings.Join(manifestFilenames, ", "))
}

// LoadCourseManifest reads and validates a directory's course.yaml (or
// .yml), returning the parsed document exactly as validate.ts saw it — the Go
// form of manifest.ts's `parsed as CourseManifest`. On an invalid manifest the
// error message has one line per problem, each naming the file name and the
// JSON-Pointer path (`course.yaml:/tracks/0/hue: must be …`).
func LoadCourseManifest(dir string) (CourseManifest, error) {
	file, err := findManifestFile(dir)
	if err != nil {
		return nil, err
	}
	fileName := filepath.Base(file)

	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, errors.New(readErrorMessage(err, file))
	}

	var parsed any
	if err := yaml.Unmarshal([]byte(yamlDoc(string(raw))), &parsed); err != nil {
		return nil, fmt.Errorf("%s: could not parse YAML — %s", fileName, err.Error())
	}
	parsed = normalizeManifestNumbers(parsed)

	result := ValidateCourseManifest(parsed)
	if !result.Valid {
		lines := make([]string, len(result.Errors))
		for i, e := range result.Errors {
			lines[i] = fmt.Sprintf("%s:%s: %s", fileName, e.Path, e.Message)
		}
		return nil, errors.New(strings.Join(lines, "\n"))
	}

	// validateCourseManifest's root schema requires an object, so a non-map
	// document has already returned above.
	doc, _ := parsed.(map[string]any)
	return doc, nil
}

// ---------------------------------------------------------------------------
// Path resolution — the single chokepoint (design §8.1: "Path traversal is
// the real vulnerability here"). Every string arrives from a course.yaml in a
// repository cloned from someone else's URL; four independent checks run in
// order: lexical (no absolute, no "..", no NUL), containment against the REAL
// course directory, lstat on every segment below it, and containment again on
// the fully resolved real path.
// ---------------------------------------------------------------------------

// windowsAbsolute is `C:\…`, `C:/…` or a UNC `\\server\share` — absolute on
// Windows, and not caught by an absolute-path check written for POSIX.
var windowsAbsolute = regexp.MustCompile(`^(?:[A-Za-z]:[\\/]|[\\/][\\/])`)

// pathSeparators splits on both separators: `modules\..\..\etc` must be seen as
// traversal even though `\` is a legal filename character on POSIX.
var pathSeparators = regexp.MustCompile(`[\\/]+`)

// rejectPath names the offending manifest entry exactly as written (that is
// what the author has to go and fix) and never echoes the resolved absolute
// path, which would turn a rejection into a filesystem-layout oracle. Callers
// pass the display form: the string as written, or JSON.stringify's rendering
// when the manifest value was not a usable string at all.
func rejectPath(display, reason string) error {
	return fmt.Errorf("%s: %s", display, reason)
}

// isInside reports whether candidate is strictly below root (never equal). It
// compares with filepath.Rel — never a prefix test, which cannot tell
// /tmp/clone-evil from inside /tmp/clone.
func isInside(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel != "" && rel != ".." && !strings.HasPrefix(rel, "../") && !filepath.IsAbs(rel)
}

// pathExists mirrors fs.existsSync: stat through symlinks, every error (and a
// dangling link) meaning "no".
func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// realpathIfExists resolves symlinks, or returns "" for a path that does not
// exist yet. Any other error (permissions, symlink loop) is a real failure and
// propagates.
func realpathIfExists(p string) (string, error) {
	real, err := filepath.EvalSymlinks(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return real, nil
}

// assertNoSymlinkedSegment walks every component below root and refuses the
// first symlink — a symlinked intermediate directory escapes just as
// effectively as a symlinked file. It stops at the first component that does
// not exist: an unreadable path is the caller's error to report, with a far
// better message than anything produced here could be.
func assertNoSymlinkedSegment(root, candidate string, display string) error {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return rejectPath(display, "resolves outside the course directory — refused.")
	}
	var segments []string
	for _, s := range strings.Split(filepath.ToSlash(rel), "/") {
		if s != "" {
			segments = append(segments, s)
		}
	}

	current := root
	for index, segment := range segments {
		current = filepath.Join(current, segment)

		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}

		if info.Mode()&os.ModeSymlink != 0 {
			return rejectPath(display, fmt.Sprintf("\"%s\" is a symbolic link — symlinks are refused inside a content repo, whether they point inside it or out of it.", strings.Join(segments[:index+1], "/")))
		}

		if index == len(segments)-1 && !info.Mode().IsRegular() && !info.IsDir() {
			// A FIFO or device node would make the read block forever or stream
			// unbounded data. Git cannot store one, but a directory imported from
			// local disk is not necessarily a git checkout.
			return rejectPath(display, "is not a regular file — refused.")
		}
	}
	return nil
}

// ResolveLessonPath resolves a manifest src path (a modules[].lessons[] entry)
// to an absolute filesystem path inside the course directory, or refuses. ALL
// path resolution for manifest-referenced files must go through this function;
// do not join courseDir and a manifest path anywhere else.
//
// srcPath is `any` because it arrives straight from the parsed YAML: anything
// that is not a usable string (including an empty one) is refused by name, with
// JSON.stringify's rendering of the value, exactly as manifest.ts words it.
func ResolveLessonPath(courseDir string, srcPath any) (string, error) {
	src, ok := srcPath.(string)
	if !ok || strings.TrimSpace(src) == "" {
		return "", rejectPath(jsonStringify(srcPath), "is not a usable path — manifest paths must be non-empty strings.")
	}
	if strings.ContainsRune(src, 0) {
		return "", rejectPath(jsonStringify(srcPath), "contains a NUL byte — refused.")
	}
	if strings.HasPrefix(src, "/") || windowsAbsolute.MatchString(src) {
		return "", rejectPath(src, "is an absolute path — manifest paths must be relative to the course directory.")
	}
	for _, seg := range pathSeparators.Split(src, -1) {
		if seg == ".." {
			return "", rejectPath(src, `contains a ".." segment — a lesson path may not climb out of the course directory.`)
		}
	}

	// Resolve the ROOT through symlinks first, so a course directory that is
	// itself reached via a symlink does not make every path inside it look like
	// an escape. A root that does not exist cannot be traversed out of, so
	// lexical resolution is enough there.
	root, err := filepath.Abs(courseDir)
	if err != nil {
		return "", err
	}
	if real, err := realpathIfExists(root); err != nil {
		return "", err
	} else if real != "" {
		root = real
	}

	candidate := filepath.Join(root, src)
	if !isInside(root, candidate) {
		return "", rejectPath(src, "resolves outside the course directory — refused.")
	}

	if err := assertNoSymlinkedSegment(root, candidate, src); err != nil {
		return "", err
	}

	real, err := realpathIfExists(candidate)
	if err != nil {
		return "", err
	}
	if real != "" && !isInside(root, real) {
		return "", rejectPath(src, "resolves outside the course directory — refused.")
	}

	return candidate, nil
}

// ---------------------------------------------------------------------------
// Chart CSV sidecars (design §6.3). parse.ts has no filesystem access, so a
// chart block's `data: ./x.csv` leaves ParseLesson as a raw string; this is the
// ONE place that string becomes rows — before blocks reach ValidateBlocks or
// the database. The path goes through ResolveLessonPath, so traversal and
// symlink defenses apply for free rather than through a second door.
// ---------------------------------------------------------------------------

func chartSidecarPath(block map[string]any) (string, bool) {
	if block["type"] != "chart" {
		return "", false
	}
	s, ok := block["data"].(string)
	return s, ok
}

// ResolveChartSidecars turns every chart block's CSV sidecar reference into
// inline {label, value} rows relative to the LESSON's own directory: a
// `data: ./enrollment.csv` in modules/01-intro/lesson.md means
// modules/01-intro/enrollment.csv. Blocks with inline data pass through.
// Failures name the sidecar exactly as the author wrote it; loadCourse and
// ValidateCourseDir prefix the lesson's own srcPath, matching how a parse
// failure is reported.
func ResolveChartSidecars(courseDir, lessonSrcPath string, blocks []map[string]any) ([]map[string]any, error) {
	lessonDir := filepath.Dir(lessonSrcPath)

	resolved := make([]map[string]any, 0, len(blocks))
	for _, block := range blocks {
		sidecarPath, isSidecar := chartSidecarPath(block)
		if !isSidecar {
			resolved = append(resolved, block)
			continue
		}

		// filepath.Join normalizes ".." against lessonDir, so a sidecar that
		// stays inside the course directory never trips ResolveLessonPath's
		// literal ".." check even when it climbs out of the LESSON's own
		// directory; only one that actually escapes still carries a "..".
		manifestRelativePath := filepath.Join(lessonDir, sidecarPath)

		absPath, err := ResolveLessonPath(courseDir, manifestRelativePath)
		if err != nil {
			return nil, fmt.Errorf("%s: chart data sidecar %s", sidecarPath, err.Error())
		}

		if !pathExists(absPath) {
			return nil, fmt.Errorf("%s: chart data sidecar not found (resolved to %s).", sidecarPath, manifestRelativePath)
		}

		raw, err := os.ReadFile(absPath)
		if err != nil {
			return nil, fmt.Errorf("%s: chart data sidecar could not be read — %s", sidecarPath, readErrorMessage(err, absPath))
		}

		rows, err := ParseChartCsv(string(raw))
		if err != nil {
			return nil, fmt.Errorf("%s: %s", sidecarPath, err.Error())
		}

		block["data"] = rows
		resolved = append(resolved, block)
	}

	return resolved, nil
}

// ---------------------------------------------------------------------------
// loadCourse — the happy-path loader an importer builds on. It throws on the
// first problem (an import runs in one transaction and a single failure aborts
// it). Validate-only mode, which collects every problem instead, is
// ValidateCourseDir in validate_dir.go.
// ---------------------------------------------------------------------------

type LoadedLesson struct {
	ParsedLesson
	// SrcPath is the manifest-relative source path this lesson was loaded from.
	SrcPath string `json:"srcPath"`
}

type LoadedModule struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Lessons []LoadedLesson `json:"lessons"`
}

type LoadedCourse struct {
	Slug  string `json:"slug"`
	Title string `json:"title"`
	// Optional manifest fields are `any` so an absent one is omitted from JSON
	// exactly as TypeScript's undefined would be, while a present one passes the
	// validated value through unchanged.
	Subtitle    any            `json:"subtitle,omitempty"`
	Description any            `json:"description,omitempty"`
	Tags        any            `json:"tags,omitempty"`
	Tracks      any            `json:"tracks"`
	Modules     []LoadedModule `json:"modules"`
	Degrees     any            `json:"degrees"`
	Badges      any            `json:"badges"`
}

// LoadCourse loads a course directory end to end: validate the manifest, then
// read and parse every lesson it references, in manifest order. It does not
// touch the database and does not run ValidateBlocks — see ValidateCourseDir
// for that (design §8).
func LoadCourse(dir string) (LoadedCourse, error) {
	manifest, err := LoadCourseManifest(dir)
	if err != nil {
		return LoadedCourse{}, err
	}

	declaredModules := entriesOf(manifest["modules"])
	modules := make([]LoadedModule, 0, len(declaredModules))
	for _, m := range declaredModules {
		mod, _ := m.(map[string]any)
		// TS starts every module's lessons at []; a nil Go slice would marshal
		// to null where JavaScript writes [].
		lessons := make([]LoadedLesson, 0)
		for _, entry := range entriesOf(mod["lessons"]) {
			lesson, err := loadLesson(dir, mod, entry)
			if err != nil {
				return LoadedCourse{}, err
			}
			lessons = append(lessons, lesson)
		}
		modules = append(modules, LoadedModule{ID: asString(mod["id"]), Title: asString(mod["title"]), Lessons: lessons})
	}

	return LoadedCourse{
		Slug:        asString(manifest["slug"]),
		Title:       asString(manifest["title"]),
		Subtitle:    manifest["subtitle"],
		Description: manifest["description"],
		Tags:        manifest["tags"],
		Tracks:      orEmptyArray(manifest["tracks"]),
		Modules:     modules,
		Degrees:     orEmptyArray(manifest["degrees"]),
		Badges:      orEmptyArray(manifest["badges"]),
	}, nil
}

// loadLesson resolves one manifest lesson entry, reads it, parses it and
// resolves its chart sidecars; every failure is wrapped with the srcPath
// prefix that makes it actionable.
func loadLesson(dir string, mod map[string]any, entry any) (LoadedLesson, error) {
	srcPath := asString(entry)

	absPath, err := ResolveLessonPath(dir, entry)
	if err != nil {
		return LoadedLesson{}, err
	}

	raw, err := os.ReadFile(absPath)
	if err != nil {
		return LoadedLesson{}, fmt.Errorf("%s: lesson file could not be read (module \"%s\", resolved to %s) — %s",
			srcPath, asString(mod["id"]), absPath, readErrorMessage(err, absPath))
	}

	parsed, err := ParseLesson(string(raw))
	if err != nil {
		return LoadedLesson{}, fmt.Errorf("%s: %s", srcPath, err.Error())
	}

	blocks, err := ResolveChartSidecars(dir, srcPath, parsed.Blocks)
	if err != nil {
		return LoadedLesson{}, fmt.Errorf("%s: %s", srcPath, err.Error())
	}
	parsed.Blocks = blocks

	return LoadedLesson{ParsedLesson: parsed, SrcPath: srcPath}, nil
}

func entriesOf(v any) []any {
	arr, _ := v.([]any)
	return arr
}

// orEmptyArray mirrors `manifest.x ?? []`: a track list is always an array in
// the loaded course, empty when the manifest declared none.
func orEmptyArray(v any) any {
	if v == nil {
		return []any{}
	}
	return v
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

// normalizeManifestNumbers rewrites the integer values go-yaml produces into
// float64 — the single number type a JS `yaml.parse` result holds. Without it a
// course.yaml `schema: 1` arrives as int and fails the schema's const 1 (a JSON
// number), so every manifest in existence would be rejected. Non-numeric leaves
// (strings, bools, timestamps) pass through untouched: the validator rejects a
// date where a string is required exactly as AJV rejects the Date object the TS
// side gets.
func normalizeManifestNumbers(v any) any {
	switch value := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(value))
		for k, elem := range value {
			out[k] = normalizeManifestNumbers(elem)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, elem := range value {
			out[i] = normalizeManifestNumbers(elem)
		}
		return out
	case int:
		return float64(value)
	case int64:
		return float64(value)
	case uint64:
		return float64(value)
	default:
		return v
	}
}

// uvReadErrors holds libuv's wording of the errnos opening or reading a content
// file can produce. manifest.ts interpolates node's error message into its own
// ("… — ENOENT: no such file or directory, open '<path>'"), so Go has to render
// the same text; its own would say "open <path>: no such file or directory".
var uvReadErrors = map[syscall.Errno]struct{ code, desc string }{
	syscall.ENOENT:  {"ENOENT", "no such file or directory"},
	syscall.EACCES:  {"EACCES", "permission denied"},
	syscall.EPERM:   {"EPERM", "operation not permitted"},
	syscall.ENOTDIR: {"ENOTDIR", "not a directory"},
	// node's readFile reaches EISDIR from its read() call, not open().
	syscall.EISDIR: {"EISDIR", "illegal operation on a directory"},
}

func readErrorMessage(err error, p string) string {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return err.Error()
	}
	info, ok := uvReadErrors[errno]
	if !ok {
		return err.Error()
	}
	call := "open"
	if errno == syscall.EISDIR {
		call = "read"
	}
	return fmt.Sprintf("%s: %s, %s '%s'", info.code, info.desc, call, p)
}
