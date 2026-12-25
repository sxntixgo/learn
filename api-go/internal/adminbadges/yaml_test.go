package adminbadges

import (
	"encoding/json"
	"testing"

	yaml "go.yaml.in/yaml/v3"
)

func TestBadgeFragmentKeepsTheOrderAndPastesUnderBadges(t *testing.T) {
	course := "knots"
	got, err := badgeFragment(badgeJSON{Slug: "first", Title: "First: steps", CourseSlug: &course, Criteria: []byte(`{"type": "lessons_completed", "count": 5}`)})
	const want = `  - slug: first
    title: 'First: steps'
    course: knots
    criteria:
      type: lessons_completed
      count: 5
`
	if err != nil || got != want {
		t.Errorf("%v\n%s\nwant\n%s", err, got, want)
	}
	if out, err := badgeFragment(badgeJSON{Criteria: []byte(`{`)}); err == nil {
		t.Errorf("broken criteria were written as %q", out)
	}
}

// What the export writes for any stored value reads back as that value.
func TestBadgeFragmentReadsBack(t *testing.T) {
	const criteria = `{"empty":"","none":null,"yes":true,"no":false,"like a number":"12","like a date":"2026-12-25","n":0.5,"big":1e21,"small":1e-7,"neg":-3,
		"list":["x",1,null,[],{},["nested",{"k":"v"}],{"a":1,"b":[true]}],"object":{"deep":{"er":"line\nbreak\ttab \"q\" \\ \u0007"}},"emptyList":[],"emptyObject":{},"~":"null","é":"ü 🪢"}`
	for _, title := range []string{"a: b #c", "true", "12", "- x", "", " x ", "two\nlines", "it's", `"q"`, "漢字"} {
		text, err := badgeFragment(badgeJSON{Slug: "s", Title: title, Description: &title, Criteria: []byte(criteria)})
		if err != nil {
			t.Fatal(err)
		}
		var read struct {
			Badges []struct {
				Title, Description string
				Criteria           any
			}
		}
		if err := yaml.Unmarshal([]byte("badges:\n"+text), &read); err != nil {
			t.Fatalf("%v\n%s", err, text)
		}
		var want any
		if err := json.Unmarshal([]byte(criteria), &want); err != nil {
			t.Fatal(err)
		}
		gotJSON, _ := json.Marshal(read.Badges[0].Criteria)
		wantJSON, _ := json.Marshal(want)
		if read.Badges[0].Title != title || read.Badges[0].Description != title || string(gotJSON) != string(wantJSON) {
			t.Errorf("%q read back as %q with\n%s\nwant\n%s\nfrom\n%s", title, read.Badges[0].Title, gotJSON, wantJSON, text)
		}
	}
}
