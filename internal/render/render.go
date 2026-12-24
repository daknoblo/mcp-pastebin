package render

import (
	"bytes"
	"errors"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/alecthomas/chroma/v2"
	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	highlighting "github.com/yuin/goldmark-highlighting/v2"
	"github.com/yuin/goldmark/extension"
)

// MaxHighlight is the largest source with syntax highlighting. Highlighted HTML is
// about 25 times as big as the code: 4 MiB took 10 seconds and 600 MB of memory.
const MaxHighlight = 512 << 10

type Renderer struct {
	markdown      goldmark.Markdown
	plainMarkdown goldmark.Markdown // without highlighted code blocks
	policy        *bluemonday.Policy
}

func New() *Renderer {
	p := bluemonday.UGCPolicy()
	p.AllowAttrs("class").Matching(regexp.MustCompile(`^[a-zA-Z0-9 _-]+$`)).OnElements("div", "pre", "code", "span", "table", "td")
	// GFM task lists render as disabled checkboxes; without them the state of an item would be lost.
	p.AllowAttrs("type").Matching(regexp.MustCompile(`^checkbox$`)).OnElements("input")
	p.AllowAttrs("checked", "disabled").Matching(regexp.MustCompile(`^(checked|disabled)?$`)).OnElements("input")
	p.RequireNoFollowOnLinks(true)
	p.RequireNoReferrerOnLinks(true)
	return &Renderer{
		policy: p,
		markdown: goldmark.New(goldmark.WithExtensions(
			extension.GFM,
			highlighting.NewHighlighting(highlighting.WithFormatOptions(chromahtml.WithClasses(true))),
		)),
		plainMarkdown: goldmark.New(goldmark.WithExtensions(extension.GFM)),
	}
}

func (r *Renderer) Sanitize(source string) string {
	return r.policy.Sanitize(source)
}

func Lexer(language, source string) chroma.Lexer {
	var l chroma.Lexer
	if language != "" && language != "auto" {
		l = lexers.Get(language)
	}
	if l == nil {
		l = lexers.Analyse(source[:min(len(source), 65536)])
	}
	if l == nil {
		l = lexers.Fallback
	}
	return chroma.Coalesce(l)
}

// HTML renders an entry. Source code above MaxHighlight yields no HTML; the
// browser then shows the plain text.
func (r *Renderer) HTML(kind, language, source string) (string, error) {
	var b bytes.Buffer
	switch kind {
	case "markdown":
		markdown := r.markdown
		if len(source) > MaxHighlight {
			markdown = r.plainMarkdown
		}
		if err := markdown.Convert([]byte(source), &b); err != nil {
			return "", err
		}
	case "code":
		if len(source) > MaxHighlight {
			return "", nil
		}
		tokens, err := Lexer(language, source).Tokenise(nil, source)
		if err != nil {
			return "", err
		}
		formatter := chromahtml.New(chromahtml.WithClasses(true), chromahtml.WithLineNumbers(true), chromahtml.LineNumbersInTable(false))
		if err := formatter.Format(&b, styles.Fallback, tokens); err != nil {
			return "", err
		}
	case "rich":
		return r.Sanitize(source), nil
	case "text", "files":
		return "", nil
	default:
		return "", errors.New("unbekannter Inhaltstyp")
	}
	return r.Sanitize(b.String()), nil
}

func Extension(kind, language, content string) string {
	switch kind {
	case "markdown":
		return ".md"
	case "rich":
		return ".html"
	case "code":
		for _, pattern := range Lexer(language, content).Config().Filenames {
			ext := filepath.Ext(pattern)
			if regexp.MustCompile(`^\.[a-zA-Z0-9]+$`).MatchString(ext) {
				return strings.ToLower(ext)
			}
		}
	}
	return ".txt"
}
