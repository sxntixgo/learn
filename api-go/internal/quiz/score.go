package quiz

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
)

// Port of the scoring core of the retired Node API The stored lesson block
// carries `correct` on every quiz choice (the browser never sees it — see
// internal/content); this package reads the RAW row on purpose, exactly as
// quiz.ts does.

// quizResult is one question's outcome — also EXACTLY the shape stored in
// quiz_attempts.answers (key order included). An unanswered question carries a
// null choiceIndex, never an absent key.
type quizResult struct {
	QuestionIndex      int  `json:"questionIndex"`
	Track              any  `json:"track"`
	ChoiceIndex        *int `json:"choiceIndex"`
	CorrectChoiceIndex int  `json:"correctChoiceIndex"`
	Correct            bool `json:"correct"`
}

type trackScore struct {
	Correct int `json:"correct"`
	Total   int `json:"total"`
}

// quizSpec is the parsed FIRST quiz block of a lesson: the threshold, and per
// question the echoed track value plus the index of the first choice flagged
// correct — findIndex(choice => choice.correct === true), strict boolean true,
// so "no correct choice" is -1.
type quizSpec struct {
	pass      json.Number // raw literal, echoed verbatim in responses
	passValue float64     // the same number for comparisons
	tracks    []any       // per question: question.track ?? null
	correct   []int       // per question: correctChoiceIndex
}

// findQuiz decodes a lesson's blocks column and returns its FIRST quiz block,
// or nil when there is none (the route 422s). A blocks value that is not a
// JSON array at all is an error — the TS original throws on `blocks.find`
// there and the route turns that into the same 500.
func findQuiz(blocks []byte) (*quizSpec, error) {
	trimmed := bytes.TrimSpace(blocks)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, errors.New("quiz: lesson blocks column is not a JSON array")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, err
	}
	for _, item := range items {
		spec, isQuiz, err := decodeQuiz(item)
		if err != nil || isQuiz {
			return spec, err
		}
	}
	return nil, nil
}

func decodeQuiz(item json.RawMessage) (*quizSpec, bool, error) {
	var block struct {
		Type      string            `json:"type"`
		Pass      *json.Number      `json:"pass"`
		Questions []json.RawMessage `json:"questions"`
	}
	dec := json.NewDecoder(bytes.NewReader(item))
	dec.UseNumber()
	if err := dec.Decode(&block); err != nil {
		return nil, false, nil // unparseable block: not "the quiz", like TS skipping content it never authored this way
	}
	if block.Type != "quiz" {
		return nil, false, nil
	}
	// TS reads quiz.pass and quiz.questions unguarded: a malformed quiz block
	// (no threshold, no questions array) throws there and becomes a 500. Same
	// here — loud beats silently scoring an empty quiz as 100 %.
	if block.Pass == nil || block.Questions == nil {
		return nil, true, errors.New("quiz: quiz block has no pass threshold or questions array")
	}
	passValue, err := block.Pass.Float64()
	if err != nil {
		return nil, true, err
	}
	spec := &quizSpec{pass: *block.Pass, passValue: passValue}
	for _, raw := range block.Questions {
		var q struct {
			Track   any `json:"track"`
			Choices []struct {
				Correct any `json:"correct"`
			} `json:"choices"`
		}
		qd := json.NewDecoder(bytes.NewReader(raw))
		qd.UseNumber()
		if err := qd.Decode(&q); err != nil {
			return nil, true, err
		}
		spec.tracks = append(spec.tracks, q.Track)
		correct := -1
		for i, c := range q.Choices {
			if b, ok := c.Correct.(bool); ok && b { // === true, not merely truthy
				correct = i
				break
			}
		}
		spec.correct = append(spec.correct, correct)
	}
	return spec, true, nil
}

// score is quiz.ts's scoreQuiz: answers collapse into a per-question choice
// map (a later duplicate wins, Map.set semantics), then EVERY question of the
// block yields a result — unanswered included. The slice must already have
// passed the route's isAnswerInput validation; elements are {questionIndex,
// choiceIndex} integer pairs.
func (s *quizSpec) score(answers []answerPair) []quizResult {
	byQuestion := map[int]int{}
	for _, a := range answers {
		byQuestion[a.questionIndex] = a.choiceIndex // last write for a key wins
	}

	results := make([]quizResult, len(s.tracks))
	for i, track := range s.tracks {
		r := quizResult{QuestionIndex: i, Track: track, CorrectChoiceIndex: s.correct[i]}
		if c, ok := byQuestion[i]; ok {
			choice := c
			r.ChoiceIndex = &choice
			// TS: choiceIndex !== null && choiceIndex === correctChoiceIndex.
			// The null short-circuit is what keeps an UNANSWERED question wrong
			// even when the block declares no correct choice (-1).
			r.Correct = choice == r.CorrectChoiceIndex
		}
		results[i] = r
	}
	return results
}

type answerPair struct {
	questionIndex int
	choiceIndex   int
}

// scoreOf is `total === 0 ? 0 : correctCount / total`.
func scoreOf(results []quizResult) float64 {
	if len(results) == 0 {
		return 0
	}
	correct := 0
	for _, r := range results {
		if r.Correct {
			correct++
		}
	}
	return float64(correct) / float64(len(results))
}

// trackScoresOf buckets per-track {correct, total}; untracked questions are
// absent entirely (design §9.1/§9.3). Key order is invisible: the map feeds
// both the response (compared by value) and jsonb (which canonicalizes).
func trackScoresOf(results []quizResult) map[string]trackScore {
	scores := map[string]trackScore{}
	for _, r := range results {
		if r.Track == nil { // result.track === null: no bucket, TS `continue`
			continue
		}
		// Well-formed content types track as string; anything else would key a
		// JS object by its String() form — unreachable through validateBlocks.
		track, ok := r.Track.(string)
		if !ok {
			continue
		}
		b := scores[track]
		b.Total++
		if r.Correct {
			b.Correct++
		}
		scores[track] = b
	}
	return scores
}

// validateAndParseAnswers is the route's combined `Array.isArray(body.answers)
// && body.answers.every(isAnswerInput)` check plus the collapse into typed
// pairs; ok=false means the 400 message.
func validateAndParseAnswers(v any) ([]answerPair, bool) {
	items, ok := v.([]any)
	if !ok {
		return nil, false
	}
	pairs := make([]answerPair, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		q, qOK := jsInt(m["questionIndex"])
		c, cOK := jsInt(m["choiceIndex"])
		if !qOK || !cOK {
			return nil, false
		}
		pairs = append(pairs, answerPair{questionIndex: q, choiceIndex: c})
	}
	return pairs, true
}

// answersRejected reports whether well-formed pairs still describe a sheet the
// block cannot grade: a questionIndex outside 0..len(questions)-1, or the same
// questionIndex twice. Both used to be tolerated silently — an out-of-range row
// dropped at scoring time, a duplicate resolved last-wins — which made a buggy
// client answerable as if it were deliberate. They now earn the route's 400.
// score() keeps its permissive map semantics as defence in depth.
func answersRejected(pairs []answerPair, questions int) bool {
	seen := make(map[int]bool, len(pairs))
	for _, a := range pairs {
		if a.questionIndex < 0 || a.questionIndex >= questions || seen[a.questionIndex] {
			return true
		}
		seen[a.questionIndex] = true
	}
	return false
}

func jsInt(v any) (int, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := n.Float64()
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 0, false
	}
	return int(f), true
}
