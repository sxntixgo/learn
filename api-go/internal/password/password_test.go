package password

import (
	"strings"
	"testing"
)

// Generated with the exact parameters this package must reproduce, by
// @node-rs/argon2 — the same library api/src/auth/password.ts uses. If Go's
// argon2.IDKey and Node's Argon2id ever disagree on a byte, verifying this
// literal is what catches it.
const nodeHash = "$argon2id$v=19$m=19456,t=2,p=1$VKi1wYczOsTlq6xJ80aSqg$eRy/BDgg7U3uO9uy+RaMn05L7zTPrREM1iQ2hvb0lSA"

const correct = "correct horse battery staple"

func TestVerifyNodeGeneratedHash(t *testing.T) {
	ok, err := Verify(correct, nodeHash)
	if err != nil {
		t.Fatalf("Verify errored on a valid hash: %v", err)
	}
	if !ok {
		t.Error("the Node-generated Argon2id hash must verify in Go")
	}

	if ok, _ := Verify("wrong password", nodeHash); ok {
		t.Error("a wrong password must not verify")
	}
	// A truncated tail decodes to a different (or invalid) digest, never the
	// original one: it must not verify, whether that surfaces as false or error.
	if ok, _ := Verify(correct, nodeHash[:len(nodeHash)-2]); ok {
		t.Error("a truncated hash must not verify")
	}
}

func TestVerifyRejectsMalformed(t *testing.T) {
	for _, bad := range []string{
		"", "hello", "$argon2id$v=19$m=1,t=1,p=1$c2FsdA$aaaa",
		"$argon2i$v=19$m=19456,t=2,p=1$VKi1wYczOsTlq6xJ80aSqg$eRy/BDgg7U3uO9uy+RaMn05L7zTPrREM1iQ2hvb0lSA", // argon2i, not id
	} {
		ok, _ := Verify(correct, bad)
		if ok {
			t.Errorf("Verify accepted %q", bad)
		}
	}
}

func TestHashRoundTripAndFormat(t *testing.T) {
	hash, err := Hash(correct)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Errorf("hash format = %q", hash[:min(len(hash), 40)])
	}
	ok, err := Verify(correct, hash)
	if err != nil || !ok {
		t.Errorf("own hash must verify: ok=%v err=%v", ok, err)
	}

	// Fresh salt per call: two hashes of the same password differ.
	other, _ := Hash(correct)
	if other == hash {
		t.Error("Hash must use a fresh random salt")
	}
}
