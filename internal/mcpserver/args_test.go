package mcpserver

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"testing"

	"github.com/daknoblo/mcp-pastebin/internal/config"
	"github.com/daknoblo/mcp-pastebin/internal/store"
)

func TestSchemasNameTheAllowedValues(t *testing.T) {
	tools := toolNames(t, newEnv(t, nil).session())
	for tool, want := range map[string]map[string]int{
		"search": {"type": 5}, "list": {"type": 5, "sort": 4, "order": 2}, "create": {"type": 3}, "upload_file": {"encoding": 2},
	} {
		properties := tools[tool].InputSchema.(map[string]any)["properties"].(map[string]any)
		for name, count := range want {
			if values, _ := properties[name].(map[string]any)["enum"].([]any); len(values) != count {
				t.Errorf("%s.%s: enum %v", tool, name, values)
			}
		}
	}
}

func TestHarmlessSpellingsAreAccepted(t *testing.T) {
	s := newEnv(t, nil).session()
	for _, encoding := range []string{"", "utf8", "UTF-8", "Base64"} {
		if msg := callTool(t, s, "upload_file", map[string]any{"filename": "a.txt", "content": "eHl6", "encoding": encoding}, nil); msg != "" {
			t.Errorf("encoding %q: %s", encoding, msg)
		}
	}
	if msg := callTool(t, s, "create", map[string]any{"content": "x", "type": ""}, nil); msg != "" {
		t.Error(msg)
	}
	if msg := callTool(t, s, "list", map[string]any{"sort": "", "order": "", "type": ""}, nil); msg != "" {
		t.Error(msg)
	}
}

func TestUploadErrorsTellHowToFixTheCall(t *testing.T) {
	e := newEnv(t, nil)
	e.store.CreateGroup("Berichte", e.now)
	s := e.session()
	data := bytes.Repeat([]byte{0xfb, 0xff, 0x01}, 30)
	b64 := base64.StdEncoding.EncodeToString(data)
	for name, tc := range map[string]struct {
		args         map[string]any
		want, reason string
	}{
		"group":     {map[string]any{"filename": "a", "content": "x", "group": "Bericht"}, "„Berichte“", "group_unknown"},
		"data url":  {map[string]any{"filename": "a", "encoding": "base64", "content": "data:image/png;base64," + b64}, "Präfix", "base64_data_url"},
		"url safe":  {map[string]any{"filename": "a", "encoding": "base64", "content": base64.URLEncoding.EncodeToString(data)}, "URL-Alphabet", "base64_url_alphabet"},
		"truncated": {map[string]any{"filename": "a", "encoding": "base64", "content": b64[:len(b64)-1]}, "abgeschnitten", "base64_length"},
		"character": {map[string]any{"filename": "a", "encoding": "base64", "content": "abc$"}, "Position 3", "base64"},
		"schema":    {map[string]any{"filename": "a", "content": "x", "geheimes_feld": "y"}, "geheimes_feld", "schema"},
	} {
		if msg := callTool(t, s, "upload_file", tc.args, nil); !strings.Contains(msg, tc.want) {
			t.Errorf("%s: %q", name, msg)
		}
		lines := strings.Split(strings.TrimSpace(e.log.String()), "\n")
		if last := lines[len(lines)-1]; !strings.Contains(last, `"reason":"`+tc.reason+`"`) || strings.Contains(last, "geheimes_feld") || strings.Contains(last, "Bericht") {
			t.Errorf("%s: log %s", name, last)
		}
	}
}

func TestUploadReportsHashAndSuspiciousBase64(t *testing.T) {
	s := newEnv(t, nil).session()
	data := bytes.Repeat([]byte{0, 1, 2, 0xff}, 30)
	b64 := base64.StdEncoding.EncodeToString(data)
	var out UploadFileOutput
	callTool(t, s, "upload_file", map[string]any{"filename": "a.pdf", "content": b64, "encoding": "base64"}, &out)
	if sum := sha256.Sum256(data); out.SHA256 != hex.EncodeToString(sum[:]) || out.Encoding != "base64" || out.Note != "" {
		t.Fatalf("%#v", out)
	}
	callTool(t, s, "upload_file", map[string]any{"filename": "a.pdf", "content": b64}, &out)
	if out.Encoding != "utf-8" || !strings.Contains(out.Note, "base64") {
		t.Fatalf("binary data stored as text must be pointed out: %#v", out)
	}
}

func TestLongEntriesAndFilesAreReadInParts(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.MCPMaxBytes, c.MCPRatePerMinute = 64, 100000 })
	text := strings.Repeat("aä€😀\r\n", 40)
	entry := e.text("Lang", text, "")
	s := e.session()
	for _, size := range []int{1, 7, 64} {
		var got strings.Builder
		for offset, calls := 0, 0; ; calls++ {
			var out GetOutput
			if msg := callTool(t, s, "get", map[string]any{"id": entry.ID, "offset": offset, "max_bytes": size}, &out); msg != "" || calls > len(text) {
				t.Fatalf("size %d offset %d: %s", size, offset, msg)
			}
			got.WriteString(out.Content)
			if !out.Truncated {
				break
			}
			offset = out.NextOffset
		}
		if got.String() != text {
			t.Fatalf("parts of %d bytes do not add up to the entry", size)
		}
	}
	for _, offset := range []int{-1, len(text) + 1, 2} {
		if msg := callTool(t, s, "get", map[string]any{"id": entry.ID, "offset": offset}, nil); !strings.Contains(msg, "offset") {
			t.Errorf("offset %d: %q", offset, msg)
		}
	}

	files, err := e.store.Create(store.Entry{Type: "files"}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"text": text, "binary": strings.Repeat("\x00\xff\xfe\xc3", 60)} {
		f, err := e.store.AddFile(files.ID, store.File{Name: name, Size: int64(len(content))}, e.now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.Upload(files.ID, f.ID, 0, f.Size, strings.NewReader(content), e.now); err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.Complete(files.ID, f.ID, e.now); err != nil {
			t.Fatal(err)
		}
		for _, size := range []int{1, 7, 64} {
			var got strings.Builder
			for offset, calls := int64(0), 0; ; calls++ {
				var out GetFileOutput
				if msg := callTool(t, s, "get_file", map[string]any{"id": files.ID, "file_id": f.ID, "offset": offset, "max_bytes": size}, &out); msg != "" || calls > len(content) {
					t.Fatalf("%s size %d offset %d: %s", name, size, offset, msg)
				}
				part := out.Content
				if out.Encoding == "base64" {
					raw, err := base64.StdEncoding.DecodeString(part)
					if err != nil {
						t.Fatal(err)
					}
					part = string(raw)
				}
				if name == "text" && size == 64 && out.Encoding != "utf-8" {
					t.Errorf("text part at %d came as %s", offset, out.Encoding)
				}
				got.WriteString(part)
				if out.NextOffset == 0 {
					break
				}
				offset = out.NextOffset
			}
			if got.String() != content {
				t.Fatalf("%s: parts of %d bytes do not add up", name, size)
			}
		}
	}
}

func TestListPagesThroughAllEntries(t *testing.T) {
	e := newEnv(t, nil)
	for i := range 25 {
		e.text("Eintrag "+strconv.Itoa(i), "x", "")
	}
	s := e.session()
	seen := map[string]bool{}
	for offset := 0; ; {
		var out ListOutput
		if msg := callTool(t, s, "search", map[string]any{"query": "eintrag", "limit": 10, "offset": offset}, &out); msg != "" {
			t.Fatal(msg)
		}
		for _, entry := range out.Entries {
			seen[entry.ID] = true
		}
		if out.TotalMatches != 25 {
			t.Fatalf("total: %d", out.TotalMatches)
		}
		if out.NextOffset == 0 {
			break
		}
		offset = out.NextOffset
	}
	if len(seen) != 25 {
		t.Fatalf("paging reached %d of 25 entries", len(seen))
	}
}
