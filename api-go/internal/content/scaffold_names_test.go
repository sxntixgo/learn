package content

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	yaml "go.yaml.in/yaml/v3"
)

// Any folder or title a person might use comes back unchanged from the draft
// that was written for it.
var oddNames = []string{
	"plain", "with space", " leading", "trailing ", "true", "no", "null", "~", "12", "1e3", "0x1F", ".5", "2026-12-25", "1:20",
	"a: b", "a #b", "- item", "? key", "[x]", "{x}", "&a", "*a", "!tag", "|", ">", "%", "@x", "`x`", `"quoted"`, `it's`, `back\slash`,
	"#hash", "comma, comma", "tab\there", "café", "漢字", "emoji 🪢", "ends:", "---", "...", "=", "<<", "", "\u00a0nbsp", "bell\a", "line\u2028sep",
	"two\nlines", "two\nlines\n", "\nstarts empty", "del\u007f", "nel\u0085",
}

func TestScaffoldYAMLReadsBackEveryName(t *testing.T) {
	var modules []ScaffoldModule
	for _, name := range oddNames {
		modules = append(modules, ScaffoldModule{ID: name, Title: name, Lessons: []ScaffoldLesson{{RelPath: name}}})
	}
	for _, name := range oddNames {
		text := renderCourseYAML(name, name, modules)
		var read struct {
			Slug, Title string
			Modules     []struct {
				ID, Title string
				Lessons   []string
			}
		}
		if err := yaml.Unmarshal([]byte(text), &read); err != nil {
			t.Fatalf("%q: %v\n%s", name, err, text)
		}
		if read.Slug != name || read.Title != name {
			t.Errorf("%q read back as %q and %q", name, read.Slug, read.Title)
		}
		for i, m := range read.Modules {
			if want := oddNames[i]; m.ID != want || m.Title != want || m.Lessons[0] != want {
				t.Fatalf("%q read back as %q", want, m)
			}
		}
	}
}

func TestScaffoldCommandOptionsAndRefusals(t *testing.T) {
	dir := t.TempDir()
	for path, text := range map[string]string{
		"02-knots/README.md": "# Knots\n", "02-knots/10 Reef_knot.md": "no title\n", "02-knots/9-bowline.md": "---\ntitle: The bowline\n---\n",
		"1-ropes/a.md": "# A\n", "Ropes/b.md": "# B\n", "empty/notes.txt": "x",
	} {
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	code, out, said := runScaffoldCommand(dir, "--slug", "ropework", "--title", "Rope: work")
	if code != 0 || !strings.Contains(out, "slug: ropework") || !strings.Contains(out, "'Rope: work'") {
		t.Fatalf("%d\n%s\n%s", code, out, said)
	}
	if strings.Index(out, "9-bowline") > strings.Index(out, "10 Reef_knot") {
		t.Error("lesson 10 comes before lesson 9")
	}
	if !strings.Contains(said, "The bowline") || !strings.Contains(said, "no title found in file") {
		t.Errorf("the summary says:\n%s", said)
	}
	if code, _, said := runScaffoldCommand(filepath.Join(dir, "empty")); code != 1 || !strings.Contains(said, "No lesson content") {
		t.Errorf("an empty course: %d %s", code, said)
	}
	if code, _, _ := runScaffoldCommand(filepath.Join(dir, "nowhere")); code != 1 {
		t.Error("a missing folder passed")
	}
	if code, _, _ := runScaffoldCommand(dir, "--out", filepath.Join(dir, "nowhere", "course.yaml")); code != 1 {
		t.Error("an unwritable file passed")
	}
	if code, _, _ := runScaffoldCommand(dir, "--out"); code != 0 { // no file named: print it
		t.Error("--out without a file failed")
	}
}
