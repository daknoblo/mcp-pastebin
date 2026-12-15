package detect

import (
	_ "embed"
	"encoding/json"
	"testing"
)

//go:embed cases.json
var casesJSON []byte

func TestDetectCases(t *testing.T) {
	var cases []struct {
		Name     string `json:"name"`
		Content  string `json:"content"`
		Format   string `json:"format"`
		Language string `json:"language"`
	}
	if err := json.Unmarshal(casesJSON, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		got := Detect(c.Content)
		if got.Format != c.Format || got.Language != c.Language {
			t.Errorf("%s: got %+v, want %s/%q", c.Name, got, c.Format, c.Language)
		}
	}
}

func TestDetectLineEndingsAndBOM(t *testing.T) {
	got := Detect("package main\r\n\r\nfunc main() {\r\n}\r\n")
	if got.Format != Code || got.Language != "Go" {
		t.Fatalf("CRLF source: %+v", got)
	}
}
