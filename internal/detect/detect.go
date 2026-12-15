// Package detect guesses the format of pasted text. The language rules live in
// rules.json and are shared with the browser (internal/web/src/detect.js); both
// sides run the same cases from cases.json, so the server fallback and the
// live detection in the form agree.
package detect

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"strings"
)

// maxScan bounds the work for huge pastes; the head of a text decides its format.
const maxScan = 64 * 1024

const (
	Text     = "text"
	Markdown = "markdown"
	Code     = "code"
)

// Result is the detected format and, for Code, the language ("" when unknown).
type Result struct {
	Format   string
	Language string
}

//go:embed rules.json
var rulesJSON []byte

type pattern struct {
	re  *regexp.Regexp
	w   int
	max int
}

type language struct {
	name     string
	patterns []pattern
}

var (
	minScore  int
	shebangs  map[string]string
	languages []language
)

var (
	shebangRe    = regexp.MustCompile(`^#!\s*(?:\S*/)?(?:env\s+(?:-S\s+)?)?([\w.-]+)`)
	versionRe    = regexp.MustCompile(`[\d.]+$`)
	fenceRe      = regexp.MustCompile("^\\s*(?:```|~~~)")
	headingRe    = regexp.MustCompile(`(?m)^#{1,6}[ \t]+\S`)
	listRe       = regexp.MustCompile(`(?m)^[ \t]*(?:[-*+]|\d{1,3}[.)])[ \t]+\S`)
	linkRe       = regexp.MustCompile(`\[[^\]\n]+\]\([^)\s]+\)`)
	tableRe      = regexp.MustCompile(`(?m)^[ \t]*\|.+\|[ \t]*\n[ \t]*\|?[ \t]*:?-{3,}:?[ \t]*(?:\|[ \t]*:?-{3,}:?[ \t]*)*\|?[ \t]*$`)
	boldRe       = regexp.MustCompile(`\*\*[^*\n]+\*\*|__[^_\n]+__`)
	inlineCodeRe = regexp.MustCompile("`[^`\\n]+`")
	quoteRe      = regexp.MustCompile(`(?m)^>[ \t]+\S`)
	firstHeading = regexp.MustCompile(`^#{1,6}[ \t]+\S`)
	yamlRuleRe   = regexp.MustCompile(`^(?:---|\.\.\.)\s*$`)
	yamlItemRe   = regexp.MustCompile(`^\s*-\s+\S`)
	yamlKeyRe    = regexp.MustCompile(`^[ \t]*[A-Za-z_][\w.-]*:(?:[ \t]+\S.*)?[ \t]*$`)
	commentRe    = regexp.MustCompile(`^\s*#`)
	indentedRe   = regexp.MustCompile(`^[ \t]+\S`)
	codeEndRe    = regexp.MustCompile(`[;{]\s*$`)
	codeCloseRe  = regexp.MustCompile(`^\s*[})\]]+[;,]?\s*$`)
	proseStartRe = regexp.MustCompile(`^[A-Za-zÄÖÜäöüß]`)
	proseCodeRe  = regexp.MustCompile(`[{};=<>$|&~\\\[\]]|\w\(`)
	proseEndRe   = regexp.MustCompile(`[.!?:,;]$`)
	wordsRe      = regexp.MustCompile(`\s+`)
)

func init() {
	var rules struct {
		MinScore  int               `json:"min_score"`
		Shebang   map[string]string `json:"shebang"`
		Languages []struct {
			Name     string `json:"name"`
			Patterns []struct {
				Re  string `json:"re"`
				W   int    `json:"w"`
				Max int    `json:"max"`
				I   bool   `json:"i"`
			} `json:"patterns"`
		} `json:"languages"`
	}
	if err := json.Unmarshal(rulesJSON, &rules); err != nil {
		panic(err)
	}
	minScore, shebangs = rules.MinScore, rules.Shebang
	for _, l := range rules.Languages {
		lang := language{name: l.Name}
		for _, p := range l.Patterns {
			flags := "(?m)"
			if p.I {
				flags += "(?i)"
			}
			max := p.Max
			if max == 0 {
				max = 2
			}
			lang.patterns = append(lang.patterns, pattern{regexp.MustCompile(flags + p.Re), p.W, max})
		}
		languages = append(languages, lang)
	}
}

// Detect classifies content as Text, Markdown or Code. Rich text is never
// returned: only the browser knows that HTML came from the clipboard.
func Detect(content string) Result {
	if len(content) > maxScan {
		content = strings.ToValidUTF8(content[:maxScan], "")
	}
	text := strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n")
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return Result{Format: Text}
	}
	if m := shebangRe.FindStringSubmatch(trimmed); m != nil {
		return Result{Code, shebangs[versionRe.ReplaceAllString(m[1], "")]}
	}
	if len(trimmed) >= 5 && (trimmed[0] == '{' || trimmed[0] == '[') && (strings.HasSuffix(trimmed, "}") || strings.HasSuffix(trimmed, "]")) && json.Valid([]byte(trimmed)) {
		return Result{Code, "JSON"}
	}

	lines := strings.Split(text, "\n")
	var outside []string
	fences, inFence := 0, false
	for _, line := range lines {
		if fenceRe.MatchString(line) {
			fences++
			inFence = !inFence
			continue
		}
		if !inFence {
			outside = append(outside, line)
		}
	}
	prose := strings.Join(outside, "\n")
	codeText, codeLines := text, lines
	if fences >= 2 {
		codeText, codeLines = prose, outside
	}
	md := markdownKinds(prose, fences)
	best, score := bestLanguage(codeText)
	ratio := proseRatio(codeLines)

	if md >= 3 {
		return Result{Format: Markdown}
	}
	if score >= minScore && ratio < 0.5 && (md < 2 || score >= 2*minScore) {
		return Result{Code, best}
	}
	if looksLikeYAML(lines) {
		return Result{Code, "YAML"}
	}
	nonEmpty := nonEmptyLines(lines)
	if md >= 2 || (len(nonEmpty) >= 2 && firstHeading.MatchString(nonEmpty[0])) {
		return Result{Format: Markdown}
	}
	if structural(nonEmpty) && ratio < 0.3 {
		return Result{Format: Code}
	}
	return Result{Format: Text}
}

func nonEmptyLines(lines []string) []string {
	var out []string
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func markdownKinds(text string, fences int) int {
	n := 0
	if fences >= 2 {
		n += 2
	}
	if headingRe.MatchString(text) {
		n++
	}
	if len(listRe.FindAllStringIndex(text, 2)) >= 2 {
		n++
	}
	if linkRe.MatchString(text) {
		n++
	}
	if tableRe.MatchString(text) {
		n += 2
	}
	if boldRe.MatchString(text) {
		n++
	}
	if inlineCodeRe.MatchString(text) {
		n++
	}
	if quoteRe.MatchString(text) {
		n++
	}
	return n
}

func bestLanguage(text string) (string, int) {
	best, top := "", 0
	for _, l := range languages {
		score := 0
		for _, p := range l.patterns {
			score += len(p.re.FindAllStringIndex(text, p.max)) * p.w
		}
		if score > top {
			best, top = l.name, score
		}
	}
	return best, top
}

// proseRatio is the share of non-empty lines that read like a German or English sentence.
func proseRatio(lines []string) float64 {
	total, sentences := 0, 0
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		total++
		if !proseStartRe.MatchString(l) || proseCodeRe.MatchString(l) {
			continue
		}
		if words := len(wordsRe.Split(l, -1)); words >= 7 || (words >= 5 && proseEndRe.MatchString(l)) {
			sentences++
		}
	}
	if total == 0 {
		return 0
	}
	return float64(sentences) / float64(total)
}

func looksLikeYAML(lines []string) bool {
	keys, nested, count := 0, false, 0
	for _, l := range lines {
		if strings.TrimSpace(l) == "" || commentRe.MatchString(l) {
			continue
		}
		count++
		switch {
		case yamlRuleRe.MatchString(l):
		case yamlItemRe.MatchString(l):
			nested = nested || indentedRe.MatchString(l)
		case yamlKeyRe.MatchString(l):
			keys++
			nested = nested || indentedRe.MatchString(l)
		default:
			return false
		}
	}
	return count >= 3 && keys >= 3 && nested
}

func structural(lines []string) bool {
	codey := 0
	for _, l := range lines {
		if codeEndRe.MatchString(l) || codeCloseRe.MatchString(l) {
			codey++
		}
	}
	return len(lines) >= 3 && codey >= 3 && float64(codey)/float64(len(lines)) >= 0.3
}
