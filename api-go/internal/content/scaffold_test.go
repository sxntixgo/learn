package content

// Port of the retired Node implementation to in-process Go tests against
// ScaffoldCourse and ScaffoldCommand (the TS suite spawns node subprocesses;
// here the command IS the function). The fixture directories are shared with
// tools/test-fixtures via fixturePath, so both suites read identical trees.

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	yaml "go.yaml.in/yaml/v3"
)

func runScaffoldCommand(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := ScaffoldCommand(args, os.Getenv, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// copyTree mirrors the TS tests' `cp(fixture, tmp, { recursive: true })`:
// contents of src are placed inside the existing dst directory.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode().Perm())
	})
	if err != nil {
		t.Fatalf("copy %s: %v", src, err)
	}
}

func moduleIDs(result ScaffoldResult) []string {
	ids := make([]string, len(result.Modules))
	for i, m := range result.Modules {
		ids[i] = m.ID
	}
	return ids
}

func lessonPaths(mod ScaffoldModule) []string {
	paths := make([]string, len(mod.Lessons))
	for i, l := range mod.Lessons {
		paths[i] = l.RelPath
	}
	return paths
}

func skippedPaths(result ScaffoldResult) []string {
	paths := make([]string, len(result.Skipped))
	for i, s := range result.Skipped {
		paths[i] = s.Path
	}
	return paths
}

func TestScaffoldOrdersNumericPrefixesNumerically(t *testing.T) {
	result := ScaffoldCourse(fixturePath(t, "scaffold-numeric-order"), ScaffoldOptions{})

	if got := moduleIDs(result); !slices.Equal(got, []string{"intro", "second", "ninth", "tenth"}) {
		t.Errorf("module ids = %v", got)
	}
	want := []string{"01-intro/1-a.md", "01-intro/2-b.md", "01-intro/9-i.md", "01-intro/10-j.md"}
	if got := lessonPaths(result.Modules[0]); !slices.Equal(got, want) {
		t.Errorf("intro lessons = %v, want %v", got, want)
	}
}

func TestScaffoldFallsBackToAlphabeticalOrder(t *testing.T) {
	result := ScaffoldCourse(fixturePath(t, "scaffold-no-prefix"), ScaffoldOptions{})

	if got := moduleIDs(result); !slices.Equal(got, []string{"alpha", "beta"}) {
		t.Errorf("module ids = %v", got)
	}
	want := []string{"alpha/alpha.md", "alpha/zeta.md"}
	if got := lessonPaths(result.Modules[0]); !slices.Equal(got, want) {
		t.Errorf("alpha lessons = %v, want %v", got, want)
	}
}

func TestScaffoldSurvivesLessonsWithoutTitle(t *testing.T) {
	result := ScaffoldCourse(fixturePath(t, "scaffold-no-title"), ScaffoldOptions{})

	find := func(suffix string) *ScaffoldLesson {
		for i, l := range result.Modules[0].Lessons {
			if strings.HasSuffix(l.RelPath, suffix) {
				return &result.Modules[0].Lessons[i]
			}
		}
		return nil
	}

	noTitle := find("no-title.md")
	if noTitle == nil {
		t.Fatal("no-title.md not scaffolded")
	}
	if noTitle.TitleSource != "filename" || noTitle.Title != "No Title" {
		t.Errorf("no-title lesson = %+v", *noTitle)
	}

	titled := find("has-title.md")
	if titled == nil {
		t.Fatal("has-title.md not scaffolded")
	}
	if titled.TitleSource != "parsed" || titled.Title != "Has Title" {
		t.Errorf("has-title lesson = %+v", *titled)
	}
}

func TestScaffoldSkipsRootReadmeButKeepsModuleReadme(t *testing.T) {
	result := ScaffoldCourse(fixturePath(t, "scaffold-readme"), ScaffoldOptions{})

	if len(result.Modules) != 1 {
		t.Fatalf("modules = %v, want exactly one", moduleIDs(result))
	}
	lessons := lessonPaths(result.Modules[0])
	for _, want := range []string{"mod-one/README.md", "mod-one/lesson.md"} {
		if !slices.Contains(lessons, want) {
			t.Errorf("lessons %v missing %q", lessons, want)
		}
	}
	skipped := skippedPaths(result)
	for _, want := range []string{"README.md", "CHANGELOG.md"} {
		if !slices.Contains(skipped, want) {
			t.Errorf("skipped %v missing %q", skipped, want)
		}
	}
}

func TestScaffoldSkipsHiddenDependencyAndBuildDirs(t *testing.T) {
	// .git/ and node_modules/ cannot be committed as fixtures (see the TS
	// comment): build them at runtime in a copy so the test is hermetic.
	src := fixturePath(t, "scaffold-skip-dirs")
	tmp := t.TempDir()
	copyTree(t, src, tmp)
	for _, dir := range []string{".git", "node_modules"} {
		if err := os.MkdirAll(filepath.Join(tmp, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, dir, "ignore-me.md"), []byte("# Should never be a lesson\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	result := ScaffoldCourse(tmp, ScaffoldOptions{})

	if got := moduleIDs(result); !slices.Equal(got, []string{"mod-one"}) {
		t.Errorf("modules = %v, want exactly mod-one", got)
	}
	skipped := skippedPaths(result)
	for _, want := range []string{".git/", "node_modules/", "docs/"} {
		if !slices.Contains(skipped, want) {
			t.Errorf("skipped %v missing %q", skipped, want)
		}
	}
	for _, m := range result.Modules {
		for _, l := range lessonPaths(m) {
			if strings.Contains(l, "ignore-me") {
				t.Errorf("lesson %q leaked from a skipped directory", l)
			}
		}
	}
}

func TestScaffoldEmitsNoTracksKeyOnlyTheHueComment(t *testing.T) {
	result := ScaffoldCourse(fixturePath(t, "scaffold-numeric-order"), ScaffoldOptions{})

	if regexp.MustCompile(`(?m)^tracks:`).MatchString(result.YAML) {
		t.Errorf("YAML carries a tracks key:\n%s", result.YAML)
	}
	if !strings.Contains(result.YAML, "blue, teal, ochre, maroon, slate") {
		t.Error("YAML does not comment the five allowed hues")
	}

	var manifest map[string]any
	if err := yaml.Unmarshal([]byte(result.YAML), &manifest); err != nil {
		t.Fatalf("parse rendered YAML: %v", err)
	}
	if _, present := manifest["tracks"]; present {
		t.Error("parsed manifest carries a tracks key")
	}
}

func TestScaffoldManifestValidatesAgainstSchema(t *testing.T) {
	result := ScaffoldCourse(fixturePath(t, "scaffold-numeric-order"), ScaffoldOptions{})

	var parsed any
	if err := yaml.Unmarshal([]byte(result.YAML), &parsed); err != nil {
		t.Fatalf("parse rendered YAML: %v", err)
	}
	// Same normalization LoadCourseManifest applies before validating — the
	// TS side gets JSON-shaped numbers from parseYaml for free.
	parsed = normalizeManifestNumbers(parsed)
	validation := ValidateCourseManifest(parsed)
	if !validation.Valid || len(validation.Errors) != 0 {
		t.Errorf("manifest invalid: %+v", validation.Errors)
	}
}

func TestScaffoldManifestPassesValidateOnlyPipeline(t *testing.T) {
	src := fixturePath(t, "scaffold-readme")
	result := ScaffoldCourse(src, ScaffoldOptions{})

	tmp := t.TempDir()
	copyTree(t, src, tmp)
	if err := os.WriteFile(filepath.Join(tmp, "course.yaml"), []byte(result.YAML), 0o644); err != nil {
		t.Fatal(err)
	}

	validation := ValidateCourseDir(tmp)
	if !validation.OK || len(validation.Problems) != 0 {
		t.Errorf("scaffolded manifest fails the validate-only pipeline: %v", validation.Problems)
	}
}

func TestScaffoldCommandPrintsYAMLAndSummary(t *testing.T) {
	code, stdout, stderr := runScaffoldCommand(fixturePath(t, "scaffold-numeric-order"))
	if code != 0 {
		t.Fatalf("exit code = %d\nstderr: %s", code, stderr)
	}
	for _, want := range []string{"schema: 1", "modules:"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
	if !regexp.MustCompile(`4 module\(s\), 7 lesson\(s\)`).MatchString(stderr) {
		t.Errorf("stderr summary missing counts:\n%s", stderr)
	}
}

func TestScaffoldCommandListsSkipsWithReason(t *testing.T) {
	code, _, stderr := runScaffoldCommand(fixturePath(t, "scaffold-readme"))
	if code != 0 {
		t.Fatalf("exit code = %d\nstderr: %s", code, stderr)
	}
	if !strings.Contains(stderr, "README.md") {
		t.Errorf("stderr missing README.md:\n%s", stderr)
	}
	if !regexp.MustCompile(`README\.md.*—.*root`).MatchString(stderr) {
		t.Errorf("stderr missing root skip reason:\n%s", stderr)
	}
}

func TestScaffoldCommandOutFlagAndOverwriteRefusal(t *testing.T) {
	fixture := fixturePath(t, "scaffold-numeric-order")
	outFile := filepath.Join(t.TempDir(), "course.yaml")

	code, _, stderr := runScaffoldCommand(fixture, "--out", outFile)
	if code != 0 {
		t.Fatalf("first write failed: exit %d\n%s", code, stderr)
	}
	firstContent, err := os.ReadFile(outFile)
	if err != nil || !strings.Contains(string(firstContent), "schema: 1") {
		t.Fatalf("written file missing manifest content: %q (%v)", firstContent, err)
	}

	code, _, stderr = runScaffoldCommand(fixture, "--out", outFile)
	if code != 1 {
		t.Fatalf("overwrite without --force exited %d, want 1", code)
	}
	if !regexp.MustCompile(`(?i)refus`).MatchString(stderr) || !strings.Contains(stderr, "--force") {
		t.Errorf("refusal message wrong:\n%s", stderr)
	}

	code, _, stderr = runScaffoldCommand(fixture, "--out", outFile, "--force")
	if code != 0 {
		t.Fatalf("--force write failed: exit %d\n%s", code, stderr)
	}
	secondContent, err := os.ReadFile(outFile)
	if err != nil || !strings.Contains(string(secondContent), "schema: 1") {
		t.Fatalf("forced file missing manifest content: %q (%v)", secondContent, err)
	}
}

func TestScaffoldCommandUsageWithoutArgs(t *testing.T) {
	code, stdout, stderr := runScaffoldCommand()
	if code != 1 || stdout != "" {
		t.Fatalf("exit = %d, stdout = %q", code, stdout)
	}
	want := "Usage: npm run scaffold -- <dir> [--out <file>] [--force] [--slug <slug>] [--title <title>]\n"
	if stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}
