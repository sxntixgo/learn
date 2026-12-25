package adminbadges

import (
	"strings"

	yaml "go.yaml.in/yaml/v3"
)

type badgeEntry struct {
	Slug        string     `yaml:"slug"`
	Title       string     `yaml:"title"`
	Description *string    `yaml:"description,omitempty"`
	Course      *string    `yaml:"course,omitempty"`
	Criteria    *yaml.Node `yaml:"criteria"`
}

// badgeFragment is a badge as it is written under `badges:` in a course.yaml:
// one list item, indented to paste straight in. The criteria come as the JSON
// the database holds and keep its key order (JSON is YAML, so the YAML reader
// takes it as it is).
func badgeFragment(b badgeJSON) (string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(b.Criteria, &doc); err != nil {
		return "", err
	}
	blockStyle(&doc)
	var out strings.Builder
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	err := enc.Encode(map[string][]badgeEntry{"badges": {{b.Slug, b.Title, b.Description, b.CourseSlug, doc.Content[0]}}})
	_, fragment, _ := strings.Cut(out.String(), "\n")
	return fragment, err
}

// blockStyle drops JSON's braces and quotes; the writer puts quotes back where
// a value would otherwise read as something else.
func blockStyle(n *yaml.Node) {
	n.Style = 0
	for _, child := range n.Content {
		blockStyle(child)
	}
}
