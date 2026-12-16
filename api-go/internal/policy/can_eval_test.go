package policy

import (
	"encoding/json"
	"os"
	"testing"
)

// TestCanMatchesTypeScriptEvaluation replays testdata/can_eval.json, which
// gen_matrix_eval.mjs produced by RUNNING the TypeScript can() over every
// action × actor × resource combination, and requires Can() to agree on each.
func TestCanMatchesTypeScriptEvaluation(t *testing.T) {
	raw, err := os.ReadFile("testdata/can_eval.json")
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Actors []struct {
			ID        string   `json:"id"`
			Roles     []string `json:"roles"`
			Anonymous bool     `json:"anonymous"`
		} `json:"actors"`
		Resources []*struct {
			Course *struct {
				OwnerID    *string `json:"ownerId"`
				Visibility *string `json:"visibility"`
			} `json:"course"`
			UserID *string `json:"userId"`
			Budget *struct {
				Remaining float64 `json:"remaining"`
			} `json:"budget"`
		} `json:"resources"`
		Actions map[string]string `json:"actions"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	resources := make([]Resource, len(data.Resources))
	for i, r := range data.Resources {
		if r == nil {
			continue
		}
		if r.Course != nil {
			c := &Course{OwnerID: r.Course.OwnerID}
			if r.Course.Visibility != nil {
				c.Visibility = *r.Course.Visibility
			}
			resources[i].Course = c
		}
		resources[i].UserID = r.UserID
		if r.Budget != nil {
			rem := r.Budget.Remaining
			resources[i].BudgetRemaining = &rem
		}
	}
	if len(data.Actions) == 0 {
		t.Fatal("no actions in can_eval.json")
	}
	mismatches := 0
	for action, bits := range data.Actions {
		if len(bits) != len(data.Actors)*len(resources) {
			t.Fatalf("%s: %d bits for %d cells", action, len(bits), len(data.Actors)*len(resources))
		}
		for ai, a := range data.Actors {
			actor := Actor{ID: a.ID, Roles: a.Roles, Anonymous: a.Anonymous}
			for ri, res := range resources {
				want := bits[ai*len(resources)+ri] == '1'
				if got := Can(actor, action, res); got != want {
					mismatches++
					if mismatches <= 20 {
						t.Errorf("%s actor=%+v resource#%d=%+v: Go %v, TS %v", action, a, ri, data.Resources[ri], got, want)
					}
				}
			}
		}
	}
	if mismatches > 20 {
		t.Errorf("... %d mismatches in total", mismatches)
	}
}
