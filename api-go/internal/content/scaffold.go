package content

// Go port of the retired Node implementation — `learn-api scaffold` drafts a
// course.yaml from an existing repository tree (design §6.1: "course.yaml owns
// structure and order"). Its output is a FIRST DRAFT a human then edits, not a
// finished manifest; the specific things it deliberately refuses to guess
// (tracks, a title it cannot find, module ids it cannot disambiguate) are the
// same ones the Node tool refuses. Every summary line, skip reason and exit
// code mirrors that CLI, and the rendered YAML is byte-identical for the same
// tree: renderCourseYAML reproduces what `yaml`'s stringify(manifest,
// { lineWidth: 0 }) emits for this document shape.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// ScaffoldLesson is one lesson file found under a module directory.
type ScaffoldLesson struct {
	// Repo-relative path (forward slashes), suitable for course.yaml lessons[].
	RelPath string
	Title   string
	// TitleSource "parsed" reused ParseLesson's frontmatter→H1 precedence;
	// "filename" humanized the name instead.
	TitleSource string
	// Note is set when TitleSource is "filename", explaining why (missing
	// title, or a real parse problem). Empty means absent.
	Note string
}

// ScaffoldModule is one inferred module: a directory that directly contains at
// least one markdown lesson file.
type ScaffoldModule struct {
	ID      string
	Title   string
	Lessons []ScaffoldLesson
}

// SkippedEntry is something the walk deliberately left out of the draft, and why.
type SkippedEntry struct {
	// Repo-relative path. Directories end in `/`.
	Path   string
	Reason string
}

// ScaffoldOptions overrides the slug/title otherwise derived from the
// directory's basename. A present-but-empty override follows the Node CLI: an
// empty slug falls back to "course", an empty title stays empty.
type ScaffoldOptions struct {
	Slug  *string
	Title *string
}

// ScaffoldResult is what ScaffoldCourse returns; YAML is the rendered
// course.yaml text, including the no-tracks comment.
type ScaffoldResult struct {
	Modules []ScaffoldModule
	Skipped []SkippedEntry
	YAML    string
}

const (
	titleSourceParsed   = "parsed"
	titleSourceFilename = "filename"
)

// Directories that are never lesson content, regardless of what they contain.
// Anything starting with "." is also always skipped — that alone covers
// .git/.github, but node_modules doesn't start with a dot so it needs an
// explicit entry.
var scaffoldSkipDirExact = map[string]bool{"node_modules": true}

// "docs/-style build output": directories conventionally *generated* by a
// static-site/docs toolchain rather than authored as lesson content.
var scaffoldBuildOutputDirs = map[string]bool{
	"docs": true, "site": true, "_site": true, "dist": true,
	"build": true, "out": true, ".next": true, "public": true,
}

// Only skipped when they sit directly at the course root (a README inside a
// module directory IS content and must be kept).
var scaffoldRootSkipBaseNames = map[string]bool{"readme": true, "changelog": true, "contributing": true}

var (
	leadingNumberRe   = regexp.MustCompile(`^([0-9]+)`)
	numericPrefixRe   = regexp.MustCompile(`^[0-9]+[-_.]*`)
	fileExtRe         = regexp.MustCompile(`\.[^../]+$`)
	slugStripRe       = regexp.MustCompile(`[^a-z0-9]+`)
	titleWordSplitRe  = regexp.MustCompile(`\s+`)
	parseTitleHintRe  = regexp.MustCompile(`(?i)title`)
	trailingFileExtRe = regexp.MustCompile(`\.[^./]+$`)
	// Literal ports of the `yaml` core-schema tag.test regexes (schema/core/
	// {int,float,bool}.js, common/null.js): a plain string matching any of
	// them would re-parse as that type, so stringify quotes it. Note int has
	// no leading-zero rule ("0812" resolves to 812) and oct/hex take no sign.
	scaffoldPlainIntRe    = regexp.MustCompile(`^[-+]?[0-9]+$`)
	scaffoldPlainOctRe    = regexp.MustCompile(`^0o[0-7]+$`)
	scaffoldPlainHexRe    = regexp.MustCompile(`^0x[0-9a-fA-F]+$`)
	scaffoldPlainFloatExp = regexp.MustCompile(`^[-+]?(?:\.[0-9]+|[0-9]+(?:\.[0-9]*)?)[eE][-+]?[0-9]+$`)
	scaffoldPlainFloatRe  = regexp.MustCompile(`^[-+]?(?:\.[0-9]+|[0-9]+\.[0-9]*)$`)
	scaffoldPlainSpecialF = regexp.MustCompile(`^(?:[-+]?\.(?:inf|Inf|INF)|\.nan|\.NaN|\.NAN)$`)
)

// scaffoldCollator mirrors `a.localeCompare(b, 'en')` — CLDR-root ordering for
// English, the same collation family V8's Intl.Collator applies: case- and
// accent-insensitive primaries with lowercase-first tertiary ties.
var scaffoldCollator = collate.New(language.MustParse("en"))

func isHiddenDir(name string) bool { return strings.HasPrefix(name, ".") }

// leadingNumber extracts a leading run of digits, or false when the name does
// not start with one. The float64 value matches JS Number() semantics for the
// compare below (equal digit runs like "007" and "7" compare equal).
func leadingNumber(name string) (float64, bool) {
	m := leadingNumberRe.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// comparePrefixed orders directory/file entries the way authors expect:
// numeric prefixes sort numerically (so `10-` comes after `9-`, not before),
// prefixed entries sort before unprefixed ones, and everything else falls back
// to en-collated alphabetical.
func comparePrefixed(a, b string) int {
	na, aOK := leadingNumber(a)
	nb, bOK := leadingNumber(b)
	if aOK && bOK && na != nb {
		if na < nb {
			return -1
		}
		return 1
	}
	if aOK && !bOK {
		return -1
	}
	if !aOK && bOK {
		return 1
	}
	return scaffoldCollator.CompareString(a, b)
}

// stripNumericPrefix removes a leading numeric prefix like `01-` / `2_` / `10.`.
func stripNumericPrefix(name string) string {
	return numericPrefixRe.ReplaceAllString(name, "")
}

// slugify lowercase-kebab-cases a string into something matching the schema's id/slug pattern.
func scaffoldSlugify(raw string) string {
	s := slugStripRe.ReplaceAllString(strings.ToLower(raw), "-")
	return strings.Trim(s, "-")
}

// deriveID turns a directory or file name into a stable, schema-valid id (the
// Node `slugify(stripped) || slugify(name) || 'module'` chain).
func scaffoldDeriveID(name string) string {
	if s := scaffoldSlugify(stripNumericPrefix(name)); s != "" {
		return s
	}
	if s := scaffoldSlugify(name); s != "" {
		return s
	}
	return "module"
}

// humanizeTitleCase is the JS `w[0].toUpperCase() + w.slice(1).toLowerCase()`
// word transform, applied per rune.
func humanizeTitleCase(w string) string {
	if w == "" {
		return w
	}
	r := []rune(w)
	return string(unicode.ToUpper(r[0])) + strings.ToLower(string(r[1:]))
}

// humanize turns a directory or file name into a human-readable draft title:
// strip the numeric prefix (and, for files, the extension), replace `-`/`_`
// with spaces, title-case each word.
func scaffoldHumanize(name string, isFile bool) string {
	withoutExt := name
	if isFile {
		withoutExt = fileExtRe.ReplaceAllString(name, "")
	}
	withoutPrefix := stripNumericPrefix(withoutExt)
	fields := strings.Fields(strings.ReplaceAll(strings.ReplaceAll(withoutPrefix, "-", " "), "_", " "))
	var source []string
	if len(fields) > 0 {
		source = fields
	} else if withoutExt != "" || name == "" {
		source = []string{withoutExt}
	} else {
		source = []string{name}
	}
	titled := make([]string, len(source))
	for i, w := range source {
		titled[i] = humanizeTitleCase(w)
	}
	return strings.Join(titled, " ")
}

// scaffoldUniqueID disambiguates repeated derived ids with -2, -3, … (the
// Node uniqueId(base, used)).
func scaffoldUniqueID(base string, used map[string]bool) string {
	if !used[base] {
		used[base] = true
		return base
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s-%d", base, n)
		if !used[candidate] {
			used[candidate] = true
			return candidate
		}
	}
}

func scaffoldRelJoin(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "/" + name
}

// inferLessonTitle is the port of inferLessonTitle: ParseLesson's own
// frontmatter→H1 precedence so the guess matches what the platform will show —
// but a file with neither (or a markdown/frontmatter problem of any kind) must
// never abort the whole scaffold: fall back to a humanised filename and note why.
func inferLessonTitle(absPath, fileName string) ScaffoldLesson {
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return ScaffoldLesson{
			Title:       scaffoldHumanize(fileName, true),
			TitleSource: titleSourceFilename,
			Note:        "could not read file: " + err.Error(),
		}
	}

	parsed, err := ParseLesson(string(raw))
	if err == nil {
		return ScaffoldLesson{Title: parsed.Title, TitleSource: titleSourceParsed}
	}
	message := err.Error()
	note := ""
	// A missing title is the expected, quiet case (no note beyond the generic
	// "used filename"). Any other ParseLesson failure (bad frontmatter
	// kind/track/estimate, etc.) is a real content problem — still don't
	// abort, but say so.
	if !parseTitleHintRe.MatchString(message) {
		note = "ParseLesson could not read this file: " + message
	}
	return ScaffoldLesson{
		Title:       scaffoldHumanize(fileName, true),
		TitleSource: titleSourceFilename,
		Note:        note,
	}
}

// scaffoldWalk walks courseDir depth-first, pre-order. A directory becomes a
// module the moment it directly contains at least one markdown file (its
// lessons are exactly those direct files, sorted); the walk still descends
// into its subdirectories afterward. A directory with no markdown files
// anywhere in it never becomes a module (the schema requires `lessons: minItems 1`).
func scaffoldWalk(courseDir string) ([]ScaffoldModule, []SkippedEntry) {
	modules := []ScaffoldModule{}
	skipped := []SkippedEntry{}
	usedIDs := map[string]bool{}

	var visitDir func(absDir, relDir string, depth int)
	visitDir = func(absDir, relDir string, depth int) {
		entries, err := os.ReadDir(absDir)
		if err != nil {
			return
		}

		var dirNames, fileNames []string
		for _, e := range entries {
			if e.IsDir() {
				dirNames = append(dirNames, e.Name())
			} else if e.Type().IsRegular() && strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
				fileNames = append(fileNames, e.Name())
			}
		}
		sort.SliceStable(dirNames, func(i, j int) bool { return comparePrefixed(dirNames[i], dirNames[j]) < 0 })
		sort.SliceStable(fileNames, func(i, j int) bool { return comparePrefixed(fileNames[i], fileNames[j]) < 0 })

		var lessons []ScaffoldLesson
		for _, fileName := range fileNames {
			relPath := scaffoldRelJoin(relDir, fileName)

			if depth == 0 {
				baseNoExt := strings.ToLower(trailingFileExtRe.ReplaceAllString(fileName, ""))
				if scaffoldRootSkipBaseNames[baseNoExt] {
					skipped = append(skipped, SkippedEntry{Path: relPath, Reason: "not lesson content at the repository root (skipped by name)"})
					continue
				}
			}

			lesson := inferLessonTitle(filepath.Join(absDir, fileName), fileName)
			lesson.RelPath = relPath
			lessons = append(lessons, lesson)
		}

		if depth == 0 {
			// Loose markdown sitting directly at the course root isn't inside
			// any module directory, so there's nowhere honest to put it in the
			// manifest — report it instead of silently dropping it or
			// inventing a module for it.
			for _, lesson := range lessons {
				skipped = append(skipped, SkippedEntry{
					Path:   lesson.RelPath,
					Reason: "sits at the repository root, not inside a module directory — move it into one to include it",
				})
			}
		} else if len(lessons) > 0 {
			dirName := filepath.Base(absDir)
			id := scaffoldUniqueID(scaffoldDeriveID(dirName), usedIDs)
			modules = append(modules, ScaffoldModule{ID: id, Title: scaffoldHumanize(dirName, false), Lessons: lessons})
		}

		for _, dirName := range dirNames {
			relSub := scaffoldRelJoin(relDir, dirName)
			if isHiddenDir(dirName) {
				skipped = append(skipped, SkippedEntry{Path: relSub + "/", Reason: "hidden directory (skipped by name)"})
				continue
			}
			if scaffoldSkipDirExact[dirName] {
				skipped = append(skipped, SkippedEntry{Path: relSub + "/", Reason: "dependency directory (skipped by name)"})
				continue
			}
			if scaffoldBuildOutputDirs[strings.ToLower(dirName)] {
				skipped = append(skipped, SkippedEntry{Path: relSub + "/", Reason: "looks like generated docs/build output (skipped by name) — rename it if it is real lesson content"})
				continue
			}
			visitDir(filepath.Join(absDir, dirName), relSub, depth+1)
		}
	}

	visitDir(courseDir, "", 0)
	return modules, skipped
}

const tracksComment = "# No tracks were inferred. Tracks are a human judgement call about this course's\n" +
	"# dimensions (design §6.1) — the scaffolder deliberately leaves this to you.\n" +
	"# Add up to 5, each with a unique hue from: blue, teal, ochre, maroon, slate\n" +
	"# tracks:\n" +
	"#   - { id: example, name: Example, hue: blue }\n"

// scaffoldScalar writes one scalar the way `yaml`'s stringify does with
// lineWidth 0: plain when representable, a literal block for multi-line text,
// double quotes otherwise (single quotes only when that avoids escaping every
// embedded double quote).
func scaffoldScalar(w *strings.Builder, s string, indent string) {
	if s == "" {
		w.WriteString(`""`)
		return
	}
	if strings.Contains(s, "\n") {
		marker, content, keepBlanks, ok := literalBlockOf(s)
		if ok {
			w.WriteString(marker + "\n")
			for _, line := range strings.Split(content, "\n") {
				if line != "" {
					w.WriteString(indent + "  ")
					w.WriteString(line)
				}
				w.WriteString("\n")
			}
			for range keepBlanks {
				w.WriteString("\n")
			}
			return
		}
		scaffoldDoubleQuoted(w, s)
		return
	}
	if scaffoldPlainSafe(s) {
		w.WriteString(s)
		return
	}
	if strings.Contains(s, `"`) && !strings.Contains(s, `'`) && !scaffoldNeedsEscapes(s) {
		w.WriteString("'" + strings.ReplaceAll(s, "'", "''") + "'")
		return
	}
	scaffoldDoubleQuoted(w, s)
}

// literalBlockOf decides whether `yaml` renders a multi-line string as a
// literal block (it does even for lines with trailing spaces or tab-indented
// content), returning the chomping header, the body without its trailing
// newlines and how many blank lines follow it. A \r, a control character or a
// first line starting with whitespace makes the library fall back to quoting —
// in the last case it actually keeps a block with an explicit indentation
// indicator (`|2-`), which this document's value domain never reaches; quoted
// output there is a deliberate degradation.
func literalBlockOf(s string) (header, body string, trailingBlanks int, ok bool) {
	if strings.ContainsRune(s, '\r') {
		return "", "", 0, false
	}
	for _, r := range s {
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f {
			return "", "", 0, false
		}
	}
	if strings.HasPrefix(s, " ") || strings.HasPrefix(s, "\t") {
		return "", "", 0, false
	}
	trailingNewlines := 0
	for suffix := s; strings.HasSuffix(suffix, "\n"); trailingNewlines++ {
		suffix = strings.TrimSuffix(suffix, "\n")
		s = suffix
	}
	body = s
	switch {
	case trailingNewlines == 0:
		return "|-", body, 0, true
	case trailingNewlines == 1:
		return "|", body, 0, true
	default:
		return "|+", body, trailingNewlines - 1, true
	}
}

// scaffoldPlainSafe is the plain-scalar frontend test for this document's
// value domain: leading indicators, ": ", trailing ":", " #", surrounding
// whitespace, control characters and any string that would re-parse as a
// bool/null/int/float all force quoting.
func scaffoldPlainSafe(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 0x20 && r != '\t') || r == 0x7f {
			return false
		}
	}
	switch s[0] {
	case '#', '&', '*', '!', '|', '>', '\'', '"', '%', '@', '`', ',', '[', ']', '{', '}':
		return false
	case '-', '?', ':':
		if len(s) == 1 || s[1] == ' ' {
			return false
		}
	}
	if strings.Contains(s, ": ") || strings.HasSuffix(s, ":") {
		return false
	}
	if strings.Contains(s, " #") {
		return false
	}
	first := rune(s[0])
	last := []rune(s)[len([]rune(s))-1]
	if first == ' ' || first == '\t' || last == ' ' || last == '\t' {
		return false
	}
	return !scaffoldResolvesNonString(s)
}

// scaffoldResolvesNonString: would `yaml`'s core schema re-parse this plain
// scalar as something other than a string? (Booleans and null only in their
// YAML 1.2 spellings — yes/no/on/off stay strings.)
func scaffoldResolvesNonString(s string) bool {
	switch s {
	case "true", "True", "TRUE", "false", "False", "FALSE", "null", "Null", "NULL", "~":
		return true
	}
	return scaffoldPlainIntRe.MatchString(s) ||
		scaffoldPlainOctRe.MatchString(s) ||
		scaffoldPlainHexRe.MatchString(s) ||
		scaffoldPlainFloatExp.MatchString(s) ||
		scaffoldPlainFloatRe.MatchString(s) ||
		scaffoldPlainSpecialF.MatchString(s)
}

// scaffoldNeedsEscapes reports whether any double-quoted-only escape sequence
// would be required; a backslash or a double quote needs none inside a
// single-quoted scalar, which is why they are not listed here.
func scaffoldNeedsEscapes(s string) bool {
	for _, r := range s {
		if (r < 0x20 && r != '\t') || r == 0x7f {
			return true
		}
	}
	return false
}

// scaffoldDoubleQuoted escapes the way `yaml` does: short escapes for the C0
// controls, \" and \\, everything else literal.
func scaffoldDoubleQuoted(w *strings.Builder, s string) {
	w.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			w.WriteString(`\"`)
		case '\\':
			w.WriteString(`\\`)
		case '\x00':
			w.WriteString(`\0`)
		case '\a':
			w.WriteString(`\a`)
		case '\b':
			w.WriteString(`\b`)
		case '\t':
			w.WriteString(`\t`)
		case '\n':
			w.WriteString(`\n`)
		case '\v':
			w.WriteString(`\v`)
		case '\f':
			w.WriteString(`\f`)
		case '\r':
			w.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(w, `\x%02x`, r)
			} else {
				w.WriteRune(r)
			}
		}
	}
	w.WriteByte('"')
}

// renderCourseYAML renders the draft manifest — schema, slug, title and the
// modules list — exactly as stringify(manifest, { lineWidth: 0 }) would, with
// the no-tracks comment spliced in just before the `modules:` key.
func renderCourseYAML(slug, title string, modules []ScaffoldModule) string {
	var body strings.Builder
	body.WriteString("schema: 1\n")
	body.WriteString("slug: ")
	scaffoldScalar(&body, slug, "")
	body.WriteString("\ntitle: ")
	scaffoldScalar(&body, title, "")
	body.WriteString("\nmodules:")
	if len(modules) == 0 {
		body.WriteString(" []\n")
	} else {
		body.WriteString("\n")
		for _, m := range modules {
			body.WriteString("  - id: ")
			scaffoldScalar(&body, m.ID, "  ")
			body.WriteString("\n    title: ")
			scaffoldScalar(&body, m.Title, "  ")
			if len(m.Lessons) == 0 {
				body.WriteString("\n    lessons: []\n")
				continue
			}
			body.WriteString("\n    lessons:\n")
			for _, l := range m.Lessons {
				body.WriteString("      - ")
				scaffoldScalar(&body, l.RelPath, "      ")
				body.WriteString("\n")
			}
		}
	}

	if idx := strings.Index(body.String(), "\nmodules:"); idx != -1 {
		out := body.String()
		return out[:idx+1] + tracksComment + out[idx+1:]
	}
	return tracksComment + body.String()
}

// ScaffoldCourse scaffolds a course.yaml draft from a repository tree. It does
// not touch the filesystem beyond reading it — callers decide whether/where to
// write the result (see ScaffoldCommand for the CLI's overwrite-protection).
func ScaffoldCourse(dir string, opts ScaffoldOptions) ScaffoldResult {
	modules, skipped := scaffoldWalk(dir)

	dirBase := filepath.Base(dir)
	slug := scaffoldSlugify(dirBase)
	if opts.Slug != nil {
		slug = *opts.Slug
	}
	if slug == "" {
		slug = "course"
	}
	title := scaffoldHumanize(dirBase, false)
	if opts.Title != nil {
		title = *opts.Title
	}

	return ScaffoldResult{Modules: modules, Skipped: skipped, YAML: renderCourseYAML(slug, title, modules)}
}

func printScaffoldSummary(w io.Writer, dir string, result ScaffoldResult) {
	lessonCount := 0
	for _, m := range result.Modules {
		lessonCount += len(m.Lessons)
	}
	fmt.Fprintf(w, "Scaffolded %d module(s), %d lesson(s) from %s\n", len(result.Modules), lessonCount, dir)
	for _, mod := range result.Modules {
		fmt.Fprintf(w, "  %s  (%d lesson(s))\n", mod.ID, len(mod.Lessons))
		for _, lesson := range mod.Lessons {
			flag := ""
			if lesson.TitleSource == titleSourceFilename {
				note := lesson.Note
				if note == "" {
					note = "no title found in file — used filename"
				}
				flag = "  [" + note + "]"
			}
			fmt.Fprintf(w, "    - %s: %s%s\n", lesson.RelPath, lesson.Title, flag)
		}
	}
	if len(result.Skipped) > 0 {
		fmt.Fprintf(w, "Skipped %d item(s):\n", len(result.Skipped))
		for _, s := range result.Skipped {
			fmt.Fprintf(w, "  %s — %s\n", s.Path, s.Reason)
		}
	}
	fmt.Fprintln(w, "")
	fmt.Fprint(w, "No tracks were inferred — add up to 5 by hand in the generated YAML, each with a unique hue from: blue, teal, ochre, maroon, slate (design §6.1).\n")
}

// ScaffoldCommand implements `learn-api scaffold <dir> [--out <file>] [--force] [--slug <slug>] [--title <title>]`.
// Like migrate.Command it takes its args, environment and writers as
// parameters and returns the process exit code; the argument loop mirrors the
// Node CLI's token-for-token (a value-looking-next-door flag wins, an unknown
// token becomes a positional).
func ScaffoldCommand(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	var positional []string
	var outFile, slugFlag, titleFlag *string
	force := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--out":
			if i+1 < len(args) {
				i++
				v := args[i]
				outFile = &v
			} else {
				outFile = nil
			}
		case "--force":
			force = true
		case "--slug":
			if i+1 < len(args) {
				i++
				v := args[i]
				slugFlag = &v
			} else {
				slugFlag = nil
			}
		case "--title":
			if i+1 < len(args) {
				i++
				v := args[i]
				titleFlag = &v
			} else {
				titleFlag = nil
			}
		default:
			positional = append(positional, arg)
		}
	}

	dirArg := ""
	if len(positional) > 0 {
		dirArg = positional[0]
	}
	if dirArg == "" {
		fmt.Fprintln(stderr, "Usage: npm run scaffold -- <dir> [--out <file>] [--force] [--slug <slug>] [--title <title>]")
		return 1
	}

	dir, err := filepath.Abs(dirArg)
	if err != nil || !pathExists(dir) {
		fmt.Fprintf(stderr, "Directory not found: %s\n", dir)
		return 1
	}

	if outFile != nil {
		if _, err := os.Stat(*outFile); err == nil && !force {
			fmt.Fprintf(stderr, "Refusing to overwrite existing file: %s (pass --force to overwrite)\n", *outFile)
			return 1
		}
	}

	result := ScaffoldCourse(dir, ScaffoldOptions{Slug: slugFlag, Title: titleFlag})

	if len(result.Modules) == 0 {
		fmt.Fprintf(stderr, "No lesson content found under %s — nothing to scaffold.\n", dir)
		return 1
	}

	printScaffoldSummary(stderr, dir, result)

	if outFile != nil {
		if err := os.WriteFile(*outFile, []byte(result.YAML), 0o644); err != nil {
			fmt.Fprintln(stderr, err.Error())
			return 1
		}
		fmt.Fprintf(stderr, "Wrote %s\n", *outFile)
	} else {
		io.WriteString(stdout, result.YAML)
	}
	return 0
}
