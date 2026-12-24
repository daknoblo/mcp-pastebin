package render

import (
	"strings"
	"testing"
)

func TestSanitizingAndMarkdown(t *testing.T) {
	r := New()
	source := `<h2 onclick="alert(1)">Titel</h2><p><strong>fett</strong> <em>kursiv</em></p><script>alert(1)</script><a href="javascript:alert(1)">Link</a><iframe src="https://evil.example"></iframe><p style="position:fixed">Text</p>`
	safe := r.Sanitize(source)
	for _, bad := range []string{"onclick", "<script", "javascript:", "<iframe", "style="} {
		if strings.Contains(safe, bad) {
			t.Fatalf("unsafe %q survived: %s", bad, safe)
		}
	}
	if !strings.Contains(safe, "<strong>fett</strong>") || !strings.Contains(safe, "<em>kursiv</em>") {
		t.Fatalf("formatting removed: %s", safe)
	}
	html, err := r.HTML("markdown", "", "# Titel\n\n~~durchgestrichen~~\n\n```go\npackage main\n```\n\n<script>alert(1)</script>\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<h1>Titel</h1>", "<del>", `class="chroma"`, `class="kn"`} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %q: %s", want, html)
		}
	}
	if strings.Contains(html, "<script") {
		t.Fatal("unsafe markdown")
	}
}

func TestTaskListCheckboxesSurviveSanitizing(t *testing.T) {
	r := New()
	html, err := r.HTML("markdown", "", "- [x] erledigt\n- [ ] offen\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(html, `type="checkbox"`) != 2 || !strings.Contains(html, "checked") || !strings.Contains(html, "disabled") {
		t.Fatalf("task checkboxes missing: %s", html)
	}
	for _, bad := range []string{`type="text"`, `onclick`, `name=`, `value=`} {
		got := r.Sanitize(`<input type="text" onclick="x()" name="a" value="b"><input type="checkbox" onclick="x()" name="a" value="b">`)
		if strings.Contains(got, bad) {
			t.Fatalf("%q survived: %s", bad, got)
		}
	}
}

func TestCodeHighlightingAndExtension(t *testing.T) {
	r := New()
	source := "package main\r\n\t// <script> & trailing  \r\n"
	html, err := r.HTML("code", "go", source)
	if err != nil || !strings.Contains(html, `class="ln"`) || strings.Contains(html, "<script>") {
		t.Fatalf("invalid highlighted code: %s, %v", html, err)
	}
	for kind, want := range map[string]string{"code": ".go", "markdown": ".md", "rich": ".html", "text": ".txt"} {
		if got := Extension(kind, "go", source); got != want {
			t.Fatalf("%s: %s, want %s", kind, got, want)
		}
	}
}

func TestLargeSourceIsNotHighlighted(t *testing.T) {
	r := New()
	line := "if err != nil { return err }\n"
	small, large := strings.Repeat(line, 10), strings.Repeat(line, MaxHighlight/len(line)+1)
	if html, err := r.HTML("code", "go", small); err != nil || !strings.Contains(html, "chroma") {
		t.Fatalf("small source lost its highlighting: %v", err)
	}
	if html, err := r.HTML("code", "go", large); err != nil || html != "" {
		t.Fatalf("large source: %d bytes of HTML, %v", len(html), err)
	}
	html, err := r.HTML("markdown", "", "# Titel\n\n```go\n"+large+"```\n")
	if err != nil || !strings.Contains(html, "<h1") || len(html) > 2*len(large) {
		t.Fatalf("large fenced code: %d bytes of HTML for %d, %v", len(html), len(large), err)
	}
}
