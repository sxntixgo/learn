package content

import (
	"bytes"
	"os"
	"testing"
)

// The Go importer validates against schemas embedded at build time, but the
// real contract lives in schemas/ at the repo root (shared with api/src). If
// an embedded copy drifts from the source of truth, every vector result above
// describes a schema that no longer exists. This test fails loudly on drift.

func TestEmbeddedSchemasMatchRepoRoot(t *testing.T) {
	for name := range schemaFiles {
		t.Run(name, func(t *testing.T) {
			embedded, err := schemaFS.ReadFile("schemas/" + name)
			if err != nil {
				t.Fatal(err)
			}
			tracked, err := os.ReadFile("../../../schemas/" + name)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(embedded, tracked) {
				t.Errorf("embedded schemas/%s drifted from ../../../schemas/%s; re-copy it", name, name)
			}
		})
	}
}
