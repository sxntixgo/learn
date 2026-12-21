package content

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Go port of the retired Node implementation PresentBlocks runs on values decoded
// from jsonb (map[string]any / []any / string / float64 / bool / nil) — the
// same `unknown` shape TS sees off `lessons.blocks` — and is equally defensive:
// anything it does not recognise comes back unchanged instead of erroring, so
// a stripping bug can never become a 500 on every lesson page.

// PresentBlocks strips `correct` from every quiz choice — the one chokepoint
// that keeps the answer key out of what leaves the API (design §9.1).
func PresentBlocks(blocks any) any {
	arr, ok := blocks.([]any)
	if !ok {
		return blocks
	}
	out := make([]any, len(arr))
	for i, block := range arr {
		out[i] = presentBlock(block)
	}
	return out
}

func presentBlock(block any) any {
	quiz, ok := block.(map[string]any)
	if !ok || quiz["type"] != "quiz" {
		return block
	}
	questions, ok := quiz["questions"].([]any)
	if !ok {
		return block
	}
	stripped := make([]any, len(questions))
	for i, question := range questions {
		q, ok := question.(map[string]any)
		if !ok {
			stripped[i] = question
			continue
		}
		choices, ok := q["choices"].([]any)
		if !ok {
			stripped[i] = question // TS returns the original object, not the destructure
			continue
		}
		newQ := make(map[string]any, len(q))
		for k, v := range q {
			newQ[k] = v
		}
		strippedChoices := make([]any, len(choices))
		for i, choice := range choices {
			c, ok := choice.(map[string]any)
			if !ok {
				strippedChoices[i] = choice
				continue
			}
			rest := make(map[string]any, len(c))
			for k, v := range c {
				rest[k] = v
			}
			delete(rest, "correct")
			strippedChoices[i] = rest
		}
		newQ["choices"] = strippedChoices
		stripped[i] = newQ
	}
	newQuiz := make(map[string]any, len(quiz))
	for k, v := range quiz {
		newQuiz[k] = v
	}
	newQuiz["questions"] = stripped
	return newQuiz
}

// HashSnapshot is the sha256 hex fingerprint of a snapshot exactly as stored —
// deliberately not key-order normalising (present.ts explains why).
func HashSnapshot(snapshotJSON string) string {
	sum := sha256.Sum256([]byte(snapshotJSON))
	return hex.EncodeToString(sum[:])
}

// CodeLineCount counts source lines the way spa/src/lib/annotations.ts does,
// which is what every stored anchor is expressed in: split on \n, drop one
// trailing empty line (shiki's artifact for a trailing newline), floor at 1.
func CodeLineCount(source string) int {
	lines := strings.Split(source, "\n")
	if len(lines) > 1 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) < 1 {
		return 1
	}
	return len(lines)
}
