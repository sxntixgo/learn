package content

// ParseLesson is the Go port of the retired Node implementation: markdown in, title +
// typed block array out. The two halves mirror the TS pipeline exactly —
// CommonMark structure from goldmark (the TS side runs remark-parse with NO GFM
// extensions, so ~~strikethrough~~ and pipe tables stay literal), and prose
// HTML produced under the same double guarantee as parse.ts: raw HTML written
// in a lesson is discarded rather than rendered — our node renderers emit
// NOTHING for it, exactly like remark-rehype WITHOUT allowDangerousHtml drops
// mdast `html` nodes without a trace (not even their line break) — and whatever
// markdown itself can emit goes through SanitizeProseHTML (the rehype-sanitize
// half).

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	gmast "github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/renderer"
	htmlrenderer "github.com/yuin/goldmark/renderer/html"
	gtext "github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	yaml "go.yaml.in/yaml/v3"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// ParsedLesson mirrors parse.ts's ParsedLesson. Track and EstimateMinutes are
// pointers so a lesson without them serializes exactly like the TS object,
// whose conditional spreads omit the keys entirely.
type ParsedLesson struct {
	Title           string           `json:"title"`
	Blocks          []map[string]any `json:"blocks"`
	Kind            string           `json:"kind"`
	Track           *string          `json:"track,omitempty"`
	EstimateMinutes *int             `json:"estimateMinutes,omitempty"`
}

// The TS pipeline parses with remark-parse core only — no GFM. goldmark.New()
// without WithExtensions is the same CommonMark: tables, strikethrough and
// autolink literals stay literal text, exactly as the vectors require.
//
// Two deviations from stock goldmark are needed for byte parity with the TS
// pipeline (hast-util `allowDangerousHtml` + a sanitizer that never saw \r):
//
//   - Unsafe rendering, so raw-HTML nodes reach children instead of being
//     blanked — but only through our own renderer funcs, which drop them with
//     no output at all the way mdast-util-to-hast WITHOUT allowDangerousHtml
//     drops an `html` node to undefined: not even a line break survives, or a
//     "<!-- raw HTML omitted -->" comment and its newline would leak as stray
//     blank lines inside a <li> or <blockquote>. goldmark's *safe* mode would
//     also empty javascript: URLs (src=""); TS instead drops the attribute and
//     lets the sanitizer decide, which Unsafe rendering reproduces.
//   - A text renderer that emits a soft line break as the source's own \r\n
//     when the document used CRLF endings; hast serializes what remark kept.
//
// One parse-level deviation is knowingly NOT reproduced: micromark lets only a
// 1-starting ordered list start after an indented code block — "    c\n\n3) a"
// becomes a paragraph there, while goldmark (and cmark) yield <ol start="3">.
// That is remark's unfinished interruption logic (micromark-core-commonmark
// code-indented.js, after(): "To do: allow interrupting like markdown-rs"), so
// the Go side follows CommonMark instead; fuzz vector md/776 pins the gap.
var lessonMarkdown = goldmark.New(
	goldmark.WithRenderer(renderer.NewRenderer(
		renderer.WithNodeRenderers(
			util.Prioritized(htmlrenderer.NewRenderer(htmlrenderer.WithUnsafe()), 1000),
			util.Prioritized(lessonNodeRenderer{}, 900),
		),
	)),
)

type lessonNodeRenderer struct{}

func (lessonNodeRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(gmast.KindRawHTML, renderRawHTMLDropped)
	reg.Register(gmast.KindHTMLBlock, renderHTMLBlockDropped)
	reg.Register(gmast.KindListItem, renderLessonListItem)
	reg.Register(gmast.KindTextBlock, renderLessonTextBlock)
	reg.Register(gmast.KindText, renderLessonText)
}

// renderRawHTMLDropped and renderHTMLBlockDropped emit nothing: mdast-util-to-
// hast (disallowDangerousHtml) turns an `html` node into undefined and the
// serializer then has no reason to leave its line break behind either. The
// placeholder-and-newline goldmark's safe mode writes would survive sanitizing
// as blank lines inside a <li> ("<li>\n\n</li>") or around a sibling block
// ("</p>\n\n</blockquote>"). Unsafe rendering routes both node kinds here;
// javascript: URLs stay untouched for the sanitizer to judge, as in TS.
func renderRawHTMLDropped(w util.BufWriter, source []byte, node gmast.Node, entering bool) (gmast.WalkStatus, error) {
	return gmast.WalkSkipChildren, nil
}

func renderHTMLBlockDropped(w util.BufWriter, source []byte, node gmast.Node, entering bool) (gmast.WalkStatus, error) {
	return gmast.WalkContinue, nil
}

// firstNonDroppedChild / nextNonDroppedSibling look past the HTML blocks that
// renderHTMLBlockDropped renders to nothing. goldmark's own list-item and
// text-block renderers place their \n by asking whether a NEXT sibling exists
// at all — with the raw-HTML node still occupying that spot they leave "<li>\n
// </li>" or "text\n</li>", while hast, having no child left to separate,
// writes "<li></li>" and "text</li>".

func firstNonDroppedChild(n gmast.Node) gmast.Node {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if _, html := c.(*gmast.HTMLBlock); !html {
			return c
		}
	}
	return nil
}

func nextNonDroppedSibling(n gmast.Node) gmast.Node {
	for s := n.NextSibling(); s != nil; s = s.NextSibling() {
		if _, html := s.(*gmast.HTMLBlock); !html {
			return s
		}
	}
	return nil
}

// renderLessonListItem is goldmark's renderListItem with the \n after <li>
// decided by the first NON-dropped child (see firstNonDroppedChild).
func renderLessonListItem(w util.BufWriter, source []byte, node gmast.Node, entering bool) (gmast.WalkStatus, error) {
	if entering {
		n := node.(*gmast.ListItem)
		if n.Attributes() != nil {
			_, _ = w.WriteString("<li")
			htmlrenderer.RenderAttributes(w, n, htmlrenderer.ListItemAttributeFilter)
			_ = w.WriteByte('>')
		} else {
			_, _ = w.WriteString("<li>")
		}
		if fc := firstNonDroppedChild(n); fc != nil {
			if _, ok := fc.(*gmast.TextBlock); !ok {
				_ = w.WriteByte('\n')
			}
		}
	} else {
		_, _ = w.WriteString("</li>\n")
	}
	return gmast.WalkContinue, nil
}

// renderLessonTextBlock is goldmark's renderTextBlock: the \n closing a tight
// item's content exists to separate it from the block that follows, so an
// all-dropped tail of HTML blocks must not trigger one.
func renderLessonTextBlock(w util.BufWriter, source []byte, node gmast.Node, entering bool) (gmast.WalkStatus, error) {
	if !entering && node.FirstChild() != nil && nextNonDroppedSibling(node) != nil {
		_ = w.WriteByte('\n')
	}
	return gmast.WalkContinue, nil
}

// renderLessonText mirrors html.Renderer's text renderer, except that a soft
// line break writes the source's \r\n when the source had one (stock goldmark
// always writes bare \n; remark's CRLF-normalized parse never had \r to keep).
func renderLessonText(w util.BufWriter, source []byte, node gmast.Node, entering bool) (gmast.WalkStatus, error) {
	if !entering {
		return gmast.WalkContinue, nil
	}
	n := node.(*gmast.Text)
	segment := n.Segment
	if n.IsRaw() {
		htmlrenderer.DefaultWriter.RawWrite(w, segment.Value(source))
		return gmast.WalkContinue, nil
	}
	htmlrenderer.DefaultWriter.Write(w, segment.Value(source))
	switch {
	case n.HardLineBreak():
		_, _ = w.WriteString("<br>\n")
	case n.SoftLineBreak():
		if softBreakWasCRLF(source, segment.Stop) {
			_, _ = w.WriteString("\r\n")
		} else {
			_ = w.WriteByte('\n')
		}
	}
	return gmast.WalkContinue, nil
}

// softBreakWasCRLF reports whether the newline ending a soft-broken text
// segment was \r\n. The parser trims the \r off the segment: for an empty
// break node the stop position sits right on it, after trailing spaces it is
// just past them, so look forward first and then step back over spaces.
func softBreakWasCRLF(source []byte, stop int) bool {
	if stop < len(source) && source[stop] == '\r' {
		return true
	}
	for i := stop - 1; i >= 0; i-- {
		switch source[i] {
		case '\r':
			return true
		case ' ', '\t':
			continue
		default:
			return false
		}
	}
	return false
}

// ParseLesson converts a markdown lesson document into a title and a typed
// block array. Title resolution: YAML frontmatter `title:` wins; otherwise the
// first level-1 heading (removed from the blocks, like parse.ts splices it out
// of mdast); error if neither yields a non-empty string.
func ParseLesson(markdown string) (ParsedLesson, error) {
	fmBody, body, offsetLines := extractYamlFrontmatter(markdown)

	var meta map[string]any
	if fmBody != nil {
		var parsed any
		if err := yaml.Unmarshal([]byte(yamlDoc(*fmBody)), &parsed); err != nil {
			return ParsedLesson{}, err
		}
		// parse.ts's parseYamlFrontmatter: anything that is not a non-null,
		// non-array object yields `undefined` metadata — a list or scalar
		// front matter is ignored, not an error.
		meta, _ = parsed.(map[string]any)
	}

	title := ""
	if t, ok := meta["title"].(string); ok && strings.TrimSpace(t) != "" {
		title = strings.TrimSpace(t)
	}

	srcBytes := []byte(body)
	doc := lessonMarkdown.Parser().Parse(gtext.NewReader(srcBytes))

	if title == "" {
		for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
			h, ok := n.(*gmast.Heading)
			if !ok || h.Level != 1 {
				continue
			}
			text := strings.TrimSpace(renderedText(doc, srcBytes, n, h))
			if text != "" {
				title = text
				parent := h.Parent()
				parent.RemoveChild(parent, h)
			}
			break // parse.ts's findIndex: only the FIRST level-1 heading is considered
		}
	}
	if title == "" {
		return ParsedLesson{}, fmt.Errorf("Could not determine lesson title: no YAML frontmatter %q field and no level-1 heading found.", "title")
	}

	// parse.ts evaluates track before kind before estimate; keep that order so a
	// lesson with two bad fields fails on the same one TS reports.
	track, err := parseTrack(meta)
	if err != nil {
		return ParsedLesson{}, err
	}
	kind, err := parseKind(meta)
	if err != nil {
		return ParsedLesson{}, err
	}
	estimate, err := parseEstimate(meta)
	if err != nil {
		return ParsedLesson{}, err
	}

	blocks, err := buildBlocks(doc, srcBytes, offsetLines)
	if err != nil {
		return ParsedLesson{}, err
	}

	return ParsedLesson{Title: title, Blocks: blocks, Kind: kind, Track: track, EstimateMinutes: estimate}, nil
}

// extractYamlFrontmatter mirrors remark-frontmatter's `yaml` mode: the document
// must OPEN with a line that is exactly "---" (trailing blanks allowed) and be
// CLOSED by a later such line; otherwise there is no front matter at all. It
// returns the YAML body between the fences (nil when absent), the rest of the
// document, and how many newlines the consumed prefix spans — fence-relative
// positions must still report whole-file lines.
func extractYamlFrontmatter(src string) (fmBody *string, body string, offsetLines int) {
	if !strings.HasPrefix(src, "---") {
		return nil, src, 0
	}
	lineEnd := strings.IndexByte(src, '\n') // end of the opening fence line; -1 = whole file is one line
	firstLine := src
	if lineEnd >= 0 {
		firstLine = src[:lineEnd]
	}
	if !isFenceLine(firstLine) {
		return nil, src, 0
	}
	rest := ""
	prefixLen := len(src) // bytes of the opening fence line, including its newline (all of src if there is none)
	if lineEnd >= 0 {
		rest = src[lineEnd+1:]
		prefixLen = lineEnd + 1
	}

	for pos := 0; ; {
		end := strings.IndexByte(rest[pos:], '\n')
		line := rest[pos:]
		lineLen := len(line)
		if end >= 0 {
			line = rest[pos : pos+end]
			lineLen = end + 1 // the line and its newline
		}
		if isFenceLine(line) {
			fm := rest[:pos] // YAML body: everything before the closing fence line
			consumed := prefixLen + pos + lineLen
			return &fm, src[consumed:], strings.Count(src[:consumed], "\n")
		}
		if end < 0 {
			break // no closing fence: unclosed front matter is just content (parse.ts never sees a yaml node)
		}
		pos += lineLen
	}
	return nil, src, 0
}

// codeNodeValue extracts a code node's content. remark keeps the document's
// line endings verbatim inside fenced and indented code ("graph TD\r\n%% cap"),
// trimming only the ONE final line break — its \r included — so take the bytes
// as written and clip that break, nothing else.
func codeNodeValue(n gmast.Node, src []byte) string {
	v := strings.TrimSuffix(string(n.Lines().Value(src)), "\n")
	return strings.TrimSuffix(v, "\r")
}

func isFenceLine(line string) bool {
	line = strings.TrimSuffix(line, "\r") // a CRLF document: remark normalized, we did not
	if !strings.HasPrefix(line, "---") {
		return false
	}
	return strings.TrimLeft(line[3:], " \t") == ""
}

var estimateRE = regexp.MustCompile(`^(\d+)m$`)

func parseTrack(meta map[string]any) (*string, error) {
	raw, ok := meta["track"]
	if !ok {
		return nil, nil
	}
	if s, isStr := raw.(string); isStr && strings.TrimSpace(s) != "" {
		t := strings.TrimSpace(s)
		return &t, nil
	}
	return nil, fmt.Errorf("Invalid lesson frontmatter %q: expected a non-empty string, got %s.", "track", jsonStringify(raw))
}

var lessonKinds = map[string]bool{"lesson": true, "exercise": true, "quiz": true}

func parseKind(meta map[string]any) (string, error) {
	raw, ok := meta["kind"]
	if !ok {
		return "lesson", nil
	}
	if s, isStr := raw.(string); isStr && lessonKinds[s] {
		return s, nil
	}
	return "", fmt.Errorf("Invalid lesson frontmatter %q: %s — must be one of \"lesson\", \"exercise\", \"quiz\".", "kind", jsonStringify(raw))
}

// Only "<N>m" (whole minutes) is supported — the one form design §6.1 shows.
func parseEstimate(meta map[string]any) (*int, error) {
	raw, ok := meta["estimate"]
	if !ok {
		return nil, nil
	}
	if s, isStr := raw.(string); isStr {
		if m := estimateRE.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
			n, err := strconv.Atoi(m[1])
			if err == nil {
				return &n, nil
			}
		}
	}
	return nil, fmt.Errorf("Invalid lesson frontmatter %q: %s — expected a duration like \"25m\".", "estimate", jsonStringify(raw))
}

// yamlDoc feeds go-yaml the trailing newline js-yaml implies at EOF: `|`
// scalars end with "\n" in both libraries only when the document does too.
func yamlDoc(s string) string {
	if strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}

// jsonStringify is JS's JSON.stringify for the values a YAML mapping can hold.
func jsonStringify(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // JSON.stringify does not escape < > &
	if err := enc.Encode(v); err != nil {
		return fmt.Sprintf("%v", v)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// buildBlocks walks the document's top level: ```quiz/rubric/chart/figure/
// mermaid fences become typed blocks, every other code node becomes a `code`
// block with annotations stripped out of its source, and consecutive non-code
// nodes collapse into one sanitized-prose block (parse.ts's buildBlocks).
func buildBlocks(doc gmast.Node, src []byte, offsetLines int) ([]map[string]any, error) {
	blocks := make([]map[string]any, 0)
	var proseGroup []gmast.Node

	flushProse := func() error {
		htmlOut, err := renderProse(proseGroup, src)
		if err != nil {
			return err
		}
		if htmlOut != "" {
			blocks = append(blocks, map[string]any{"type": "prose", "html": htmlOut})
		}
		proseGroup = proseGroup[:0]
		return nil
	}

	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		var (
			value string
			lang  string // "" for an indented block AND for a fence with no info string — both mean null
		)
		switch c := n.(type) {
		case *gmast.FencedCodeBlock:
			value = codeNodeValue(n, src)
			lang = string(c.Language(src))
		case *gmast.CodeBlock: // indented code: no info string, no fence of its own
			value = codeNodeValue(n, src)
		default:
			proseGroup = append(proseGroup, n)
			continue
		}
		if err := flushProse(); err != nil {
			return nil, err
		}

		fenceLine := offsetLines + bytes.Count(src[:n.Pos()], []byte("\n")) + 1 // 1-based line of the fence in the WHOLE file
		switch lang {
		case "quiz":
			b, err := taggedYamlBlock("quiz", value, fenceLine, []string{"pass", "questions"}, `"pass" and "questions" keys`)
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, b)
		case "rubric":
			b, err := taggedYamlBlock("rubric", value, fenceLine, []string{"criteria"}, `a "criteria" key`)
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, b)
		case "chart":
			b, err := taggedYamlBlock("chart", value, fenceLine, []string{"kind", "caption", "data"}, `"kind", "caption" and "data" keys`)
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, b)
		case "figure":
			b, err := buildFigureBlock(value, fenceLine)
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, b)
		case "mermaid":
			b, err := buildDiagramBlock(value, fenceLine)
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, b)
		default:
			source, annotations := extractAnnotations(value)
			block := map[string]any{"type": "code", "lang": langOrNil(lang), "source": source}
			if len(annotations) > 0 {
				block["annotations"] = annotations
			}
			blocks = append(blocks, block)
		}
	}
	if err := flushProse(); err != nil {
		return nil, err
	}
	return blocks, nil
}

// langOrNil: an indented code block has no info string at all; a fence may have
// one that is empty. parse.ts stores `codeNode.lang ?? null` — the key always
// exists, the value is null.
func langOrNil(lang string) any {
	if lang == "" {
		return nil
	}
	return lang
}

// renderProse renders one prose group to sanitized HTML: each top-level node
// on its own (raw-HTML nodes render to nothing, so an html-only piece is empty
// and skipped — exactly what parse.ts's buildBlocks sees when mdast `html`
// nodes are gone), groups joined by the "\n" the expected vectors show, then
// SanitizeProseHTML and trimmed.
func renderProse(nodes []gmast.Node, src []byte) (string, error) {
	parts := make([]string, 0, len(nodes))
	for _, n := range nodes {
		var buf bytes.Buffer
		if err := lessonMarkdown.Renderer().Render(&buf, src, n); err != nil {
			return "", err
		}
		piece := strings.TrimSpace(buf.String())
		if piece == "" {
			continue
		}
		parts = append(parts, piece)
	}
	if len(parts) == 0 {
		return "", nil
	}
	joined := strings.Join(parts, "\n")
	// An HTML parser normalizes \r\n to \n during preprocessing — but the TS
	// pipeline sanitizes the hast tree it already has and never re-parses its
	// own serialization, so a CRLF source keeps its \r\n inside prose. Carry
	// soft-break CRLFs across our parse as a private-use codepoint (inert to
	// the tokenizer) and restore them after sanitizing; an authored U+E000 can
	// at worst turn one output newline into \r\n.
	marked := strings.Contains(joined, "\r\n")
	if marked {
		joined = strings.ReplaceAll(joined, "\r\n", crlfMark)
	}
	out := SanitizeProseHTML(joined)
	if marked {
		out = strings.ReplaceAll(out, crlfMark, "\r\n")
	}
	return strings.TrimSpace(out), nil
}

// crlfMark is the transport placeholder for a source \r\n inside prose.
const crlfMark = "\uE000"

// renderedText mirrors mdast-util-to-string for a heading: text with entities
// decoded and markup gone. Rendering through the SAME renderer and then
// collecting only text nodes gets both halves of that from one pass — inline
// raw HTML renders to nothing there, so it contributes no text either way.
func renderedText(doc gmast.Node, src []byte, node gmast.Node, h *gmast.Heading) string {
	var buf bytes.Buffer
	if err := lessonMarkdown.Renderer().Render(&buf, src, node); err != nil {
		return ""
	}
	body := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	fragment, err := html.ParseFragment(strings.NewReader(buf.String()), body)
	if err != nil {
		return ""
	}
	var text strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			text.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	for _, n := range fragment {
		walk(n)
	}
	return text.String()
}

// ---------------------------------------------------------------------------
// Tagged fenced YAML blocks (```quiz/rubric/chart/figure, ```mermaid). The
// error-quality contract of parse.ts is kept verbatim: a YAML syntax error
// names the whole-file line it falls on — fence line + line-within-the-fence.
// Shape validation beyond "is it a mapping" stays the schema's job.
// ---------------------------------------------------------------------------

var yamlErrorLine = regexp.MustCompile(`yaml: line (\d+)`)

// fencedYamlContentLine is parse.ts's helper of the same name: content starts
// on the line AFTER the fence, so body line N sits on file line fence+N.
func fencedYamlContentLine(fenceLine, relativeLine int) int { return fenceLine + relativeLine }

func yamlRelativeLine(err error) int {
	if m := yamlErrorLine.FindStringSubmatch(err.Error()); m != nil {
		if n, e := strconv.Atoi(m[1]); e == nil {
			return n
		}
	}
	return 1 // parse.ts's `?? 1` fallback for positionless errors
}

func taggedYamlBlock(kind, value string, fenceLine int, keys []string, shape string) (map[string]any, error) {
	var parsed any
	if err := yaml.Unmarshal([]byte(yamlDoc(value)), &parsed); err != nil {
		line := fencedYamlContentLine(fenceLine, yamlRelativeLine(err))
		return nil, fmt.Errorf("invalid %s block YAML at line %d: %s", kind, line, err.Error())
	}
	rec, ok := parsed.(map[string]any)
	if !ok {
		line := fencedYamlContentLine(fenceLine, 1)
		return nil, fmt.Errorf("invalid %s block at line %d: the ```%s fence body must be a YAML mapping with %s, got %s.", kind, line, kind, shape, jsTypeOf(parsed))
	}
	block := map[string]any{"type": kind}
	for _, k := range keys {
		if v, present := rec[k]; present {
			block[k] = v
		}
	}
	return block, nil
}

// buildDiagramBlock: NOT a tagged-YAML block — the fence body stays mermaid
// source, with its caption riding in mermaid's own `%%` comment syntax.
var diagramCaptionRE = regexp.MustCompile(`^%%\s*caption:\s*(.+)$`)

func buildDiagramBlock(value string, fenceLine int) (map[string]any, error) {
	lines := strings.Split(value, "\n")

	var caption any
	first := ""
	if len(lines) > 0 {
		first = lines[0]
	}
	if m := diagramCaptionRE.FindStringSubmatch(strings.TrimSpace(first)); m != nil {
		caption = strings.TrimSpace(m[1])
		lines = lines[1:]
	}

	source := strings.TrimSpace(strings.Join(lines, "\n"))
	if source == "" {
		return nil, fmt.Errorf("invalid diagram block at line %d: the ```mermaid fence body is empty", fenceLine)
	}

	block := map[string]any{"type": "diagram", "format": "mermaid", "source": source}
	if caption != nil {
		block["caption"] = caption
	}
	return block, nil
}

// buildFigureBlock: the one tagged block that touches its payload — `svg` is
// sanitized here at parse time (design §8.1), but only when it parsed as a
// string; anything else passes through so the schema reports the real problem.
func buildFigureBlock(value string, fenceLine int) (map[string]any, error) {
	var parsed any
	if err := yaml.Unmarshal([]byte(yamlDoc(value)), &parsed); err != nil {
		line := fencedYamlContentLine(fenceLine, yamlRelativeLine(err))
		return nil, fmt.Errorf("invalid figure block YAML at line %d: %s", line, err.Error())
	}
	rec, ok := parsed.(map[string]any)
	if !ok {
		line := fencedYamlContentLine(fenceLine, 1)
		return nil, fmt.Errorf("invalid figure block at line %d: the ```figure fence body must be a YAML mapping with \"svg\" and \"caption\" keys, got %s.", line, jsTypeOf(parsed))
	}
	block := map[string]any{"type": "figure"}
	if svg, present := rec["svg"]; present {
		if s, isStr := svg.(string); isStr {
			svg = SanitizeSVG(s)
		}
		block["svg"] = svg
	}
	if caption, present := rec["caption"]; present {
		block["caption"] = caption
	}
	return block, nil
}

// jsTypeOf renders the `got <what>` of parse.ts's non-mapping errors: JS's
// typeof, with arrays named the way that message names them.
func jsTypeOf(v any) string {
	switch t := v.(type) {
	case nil:
		return "object" // typeof null === "object"
	case bool:
		return "boolean"
	case string:
		return "string"
	case []any:
		return "a list"
	case float64, int, int64, uint64:
		return "number"
	default:
		_ = t
		return "object"
	}
}

// ---------------------------------------------------------------------------
// In-source annotation markers (design §6.3): a trailing comment of the form
// `[!note <track>] <body>`, track optional. Same three comment styles, same
// byte-identical-when-no-markers guarantee as parse.ts's extractAnnotations.
// ---------------------------------------------------------------------------

// The body class is JS's `.` minus line terminators: \r, \u2028 and \u2029 end
// it without being consumed, so a marker on a CRLF document's interior line
// (which still carries its \r) fails to match here exactly as the TS regex
// fails there — annotation line numbers count lines split on "\n" in both.
var annotationMarkerRE = regexp.MustCompile(`[ \t]*(?:#|//|--)[ \t]*\[!note(?:[ \t]+([A-Za-z0-9][\w-]*))?\][ \t]*([^\r\x{2028}\x{2029}]*)$`)

func extractAnnotations(source string) (string, []map[string]any) {
	lines := strings.Split(source, "\n")
	var annotations []map[string]any
	changed := false

	stripped := make([]string, len(lines))
	for i, line := range lines {
		loc := annotationMarkerRE.FindStringSubmatchIndex(line)
		if loc == nil {
			stripped[i] = line
			continue
		}
		body := strings.TrimSpace(line[loc[4]:loc[5]])
		if body == "" {
			stripped[i] = line // a marker with no body is left exactly as written
			continue
		}
		changed = true
		a := map[string]any{"line": i + 1, "body": body}
		if loc[2] >= 0 {
			a["track"] = line[loc[2]:loc[3]]
		}
		// parse.ts pushes { line, ...track?, body } — key order is irrelevant
		// once the block round-trips through JSON.
		annotations = append(annotations, a)
		stripped[i] = line[:loc[0]]
	}

	if !changed {
		return source, nil
	}
	return strings.Join(stripped, "\n"), annotations
}
