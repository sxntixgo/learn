package profiles

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func TestAvatarDescriptorFor(t *testing.T) {
	sum := sha256.Sum256([]byte("identicon:user-7"))
	wantSeed := hex.EncodeToString(sum[:])[:16]

	plain := AvatarDescriptorFor("user-7", "ada", nil)
	raw, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	wantPlain := `{"kind":"identicon","seed":"` + wantSeed + `"}`
	if string(raw) != wantPlain {
		t.Errorf("no upload: got %s want %s", raw, wantPlain)
	}

	digest := strings.Repeat("ab", 32)
	up := AvatarDescriptorFor("user-7", "ada", &digest)
	if up.Kind != "upload" || up.Seed != wantSeed {
		t.Errorf("upload descriptor changed kind/seed: %+v", up)
	}
	raw, _ = json.Marshal(up)
	body := string(raw)
	for _, want := range []string{`"kind":"upload"`, `"url":"/api/v1/profiles/ada/avatar?v=` + strings.Repeat("ab", 8) + `"`} {
		if !strings.Contains(body, want) {
			t.Errorf("upload json %s missing %s", body, want)
		}
	}
}
