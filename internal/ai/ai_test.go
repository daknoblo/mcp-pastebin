package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func chatServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body map[string]any)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		handler(w, r, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func reply(w http.ResponseWriter, content string) {
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
}

func TestChatURLPerProvider(t *testing.T) {
	for _, tc := range []struct {
		s    Settings
		want string
	}{
		{Settings{Provider: ProviderOpenAI, Endpoint: "https://api.example.com/v1/", Model: "m"}, "https://api.example.com/v1/chat/completions"},
		{Settings{Provider: ProviderOpenAI, Endpoint: "http://localhost:11434/v1/chat/completions", Model: "m"}, "http://localhost:11434/v1/chat/completions"},
		{Settings{Provider: ProviderAzure, Endpoint: "https://res.openai.azure.com", Model: "dep"}, "https://res.openai.azure.com/openai/deployments/dep/chat/completions?api-version=2024-10-21"},
		{Settings{Provider: ProviderFoundry, Endpoint: "https://res.services.ai.azure.com", Model: "dep"}, "https://res.services.ai.azure.com/openai/v1/chat/completions"},
		{Settings{Provider: ProviderFoundry, Endpoint: "https://res.openai.azure.com/openai/v1", Model: "dep"}, "https://res.openai.azure.com/openai/v1/chat/completions"},
	} {
		n, err := tc.s.Normalize()
		if err != nil {
			t.Fatalf("%+v: %v", tc.s, err)
		}
		if got, err := n.chatURL(); err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.s.Provider, got, err, tc.want)
		}
	}
}

func TestNormalizeRejectsUnsafeSettings(t *testing.T) {
	for name, s := range map[string]Settings{
		"credentials in URL": {Provider: ProviderOpenAI, Endpoint: "https://user:pw@example.com/v1", Model: "m"},
		"query":              {Provider: ProviderOpenAI, Endpoint: "https://example.com/v1?key=1", Model: "m"},
		"scheme":             {Provider: ProviderOpenAI, Endpoint: "file:///etc/passwd", Model: "m"},
		"missing model":      {Provider: ProviderOpenAI, Endpoint: "https://example.com/v1"},
		"provider":           {Provider: "x", Endpoint: "https://example.com", Model: "m"},
		"azure path":         {Provider: ProviderAzure, Endpoint: "https://r.openai.azure.com/openai", Model: "m"},
		"azure deployment":   {Provider: ProviderAzure, Endpoint: "https://r.openai.azure.com", Model: "a/b"},
		"azure no key":       {Enabled: true, Provider: ProviderAzure, Endpoint: "https://r.openai.azure.com", Model: "m"},
		"key newline":        {Provider: ProviderOpenAI, Endpoint: "https://example.com", Model: "m", APIKey: "a\nb"},
	} {
		if _, err := s.Normalize(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, err := (Settings{}).Normalize(); err != nil {
		t.Fatalf("empty disabled settings must be valid: %v", err)
	}
}

func TestTitleFromEndpointUsesProviderAuthAndTruncatesContent(t *testing.T) {
	var sent map[string]any
	var gotAuth, gotKey, gotPath string
	srv := chatServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		sent, gotAuth, gotKey, gotPath = body, r.Header.Get("Authorization"), r.Header.Get("api-key"), r.URL.Path
		reply(w, "\"Rechnung Webhosting 2026.\"\nZweite Zeile")
	})
	c := NewClient()
	title, fromAI, err := c.Title(context.Background(), Settings{Enabled: true, Provider: ProviderOpenAI, Endpoint: srv.URL + "/v1", Model: "m", APIKey: "sk-test"}, strings.Repeat("ä", 6000))
	if err != nil || !fromAI || title != "Rechnung Webhosting 2026" {
		t.Fatalf("got %q, %v, %v", title, fromAI, err)
	}
	if gotAuth != "Bearer sk-test" || gotKey != "" || gotPath != "/v1/chat/completions" || sent["model"] != "m" {
		t.Fatalf("auth=%q api-key=%q path=%q body=%v", gotAuth, gotKey, gotPath, sent)
	}
	messages := sent["messages"].([]any)
	if user := messages[1].(map[string]any)["content"].(string); len([]rune(user)) != SnippetRunes {
		t.Fatalf("snippet has %d runes", len([]rune(user)))
	}
	_, _, err = c.Title(context.Background(), Settings{Enabled: true, Provider: ProviderFoundry, Endpoint: srv.URL, Model: "dep", APIKey: "az"}, "text")
	if err != nil || gotKey != "az" || gotAuth != "" || gotPath != "/openai/v1/chat/completions" {
		t.Fatalf("foundry request: key=%q auth=%q path=%q err=%v", gotKey, gotAuth, gotPath, err)
	}
}

func TestTitleFallsBackSilently(t *testing.T) {
	content := "# Wochenplanung\n\nMontag: Backup prüfen"
	c := NewClient()
	if title, fromAI, err := c.Title(context.Background(), Settings{}, content); title != "Wochenplanung" || fromAI || err != nil {
		t.Fatalf("not configured: %q %v %v", title, fromAI, err)
	}
	failing := chatServer(t, func(w http.ResponseWriter, _ *http.Request, _ map[string]any) { http.Error(w, "kaputt", 500) })
	s := Settings{Enabled: true, Provider: ProviderOpenAI, Endpoint: failing.URL, Model: "m"}
	if title, fromAI, err := c.Title(context.Background(), s, content); title != "Wochenplanung" || fromAI || err == nil {
		t.Fatalf("HTTP 500: %q %v %v", title, fromAI, err)
	}
	slow := chatServer(t, func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	})
	old := Timeout
	Timeout = 100 * time.Millisecond
	t.Cleanup(func() { Timeout = old })
	s.Endpoint = slow.URL
	start := time.Now()
	if title, fromAI, err := c.Title(context.Background(), s, content); title != "Wochenplanung" || fromAI || err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("timeout: %q %v %v after %v", title, fromAI, err, time.Since(start))
	}
	if title, _, _ := c.Title(context.Background(), Settings{}, "   \n"); title != "" {
		t.Fatalf("blank content produced %q", title)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var leaked atomic.Bool
	other := chatServer(t, func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		leaked.Store(true)
		reply(w, "x")
	})
	redirecting := chatServer(t, func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	})
	err := NewClient().Ping(context.Background(), Settings{Enabled: true, Provider: ProviderFoundry, Endpoint: redirecting.URL, Model: "m", APIKey: "secret"})
	if err == nil || leaked.Load() {
		t.Fatalf("redirect was followed or accepted: %v", err)
	}
}

func TestPing(t *testing.T) {
	ok := chatServer(t, func(w http.ResponseWriter, _ *http.Request, _ map[string]any) { reply(w, "") })
	denied := chatServer(t, func(w http.ResponseWriter, _ *http.Request, _ map[string]any) { http.Error(w, "no", 401) })
	s := Settings{Enabled: true, Provider: ProviderOpenAI, Endpoint: ok.URL, Model: "m"}
	if err := NewClient().Ping(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	s.Endpoint = denied.URL
	if err := NewClient().Ping(context.Background(), s); err == nil || err.Error() != "Endpunkt antwortete mit HTTP 401" {
		t.Fatalf("got %v", err)
	}
}

func TestCleanAndFallbackTitles(t *testing.T) {
	long := strings.Repeat("wort ", 30)
	for in, want := range map[string]string{
		"Titel: „Servermigration“": "Servermigration",
		"```\nZeile\n```":          "Zeile",
		"## Überschrift!\nrest":    "Überschrift!",
		"":                         "",
		"   \n \n":                 "",
		"'Kurz und knapp.'":        "Kurz und knapp",
		"Mit\ttabs  und\x00Steuer": "Mit tabs und Steuer",
	} {
		if got := CleanTitle(in); got != want {
			t.Errorf("CleanTitle(%q) = %q, want %q", in, got, want)
		}
	}
	if got := CleanTitle(long); len([]rune(got)) > MaxTitleRunes || !strings.HasSuffix(got, "…") {
		t.Errorf("long title not shortened: %q", got)
	}
	for in, want := range map[string]string{
		"\n\n# Projektnotiz\nText":     "Projektnotiz",
		"{\n}\n// Hilfsfunktion\ncode": "Hilfsfunktion",
		"---\n***\n42\nAbc":            "Abc",
		"<!-- Kommentar -->\n":         "Kommentar",
		"":                             "",
	} {
		if got := FallbackTitle(in); got != want {
			t.Errorf("FallbackTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLinkLocalTargetsAreRefused(t *testing.T) {
	err := NewClient().Ping(context.Background(), Settings{Enabled: true, Provider: ProviderOpenAI, Endpoint: "http://169.254.169.254/v1", Model: "m"})
	if err == nil || !strings.Contains(err.Error(), "nicht erlaubt") {
		t.Fatalf("link-local target was not refused: %v", err)
	}
}

func responsesReply(w http.ResponseWriter, status, text string) {
	_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "output": []any{
		map[string]any{"type": "reasoning", "summary": []any{}},
		map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text", "text": text}}},
	}})
}

func TestTitleUsesResponsesForGPT6AndGPT55Family(t *testing.T) {
	for model, effort := range map[string]string{"gpt-6.3-astra": "low", "gpt-6-astra": "low", "gpt-5.6-sol": "none", "gpt-5.5": "none"} {
		var sent map[string]any
		var gotPath, gotAuth string
		srv := chatServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) {
			sent, gotPath, gotAuth = body, r.URL.Path, r.Header.Get("api-key")
			responsesReply(w, "completed", "\"Serverumzug planen.\"")
		})
		s := Settings{Enabled: true, Provider: ProviderFoundry, Endpoint: srv.URL + "/openai/v1", Model: "my-deployment", ModelIdentity: model, APIKey: "az"}
		title, fromAI, err := NewClient().Title(context.Background(), s, "Inhalt")
		if err != nil || !fromAI || title != "Serverumzug planen" {
			t.Fatalf("%s: %q %v %v", model, title, fromAI, err)
		}
		reasoning, _ := sent["reasoning"].(map[string]any)
		if gotPath != "/openai/v1/responses" || gotAuth != "az" || sent["model"] != "my-deployment" || reasoning["effort"] != effort ||
			sent["input"] != "Inhalt" || sent["max_output_tokens"] != float64(1024) || sent["store"] != false || sent["messages"] != nil || sent["temperature"] != nil {
			t.Fatalf("%s: path=%q body=%v", model, gotPath, sent)
		}
	}
}

func TestChatCompletionsStayInUseForOtherFoundryModels(t *testing.T) {
	var gotPath string
	srv := chatServer(t, func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		gotPath = r.URL.Path
		reply(w, "Titel")
	})
	for _, model := range []string{"gpt-4o", "gpt-5.4", "phi-4-mini-instruct", ""} {
		s := Settings{Enabled: true, Provider: ProviderFoundry, Endpoint: srv.URL, Model: "dep", ModelIdentity: model, APIKey: "az"}
		if _, fromAI, err := NewClient().Title(context.Background(), s, "x"); err != nil || !fromAI || gotPath != "/openai/v1/chat/completions" {
			t.Fatalf("%q: path=%q fromAI=%v err=%v", model, gotPath, fromAI, err)
		}
	}
	// Manual providers are never switched to Responses, even for a matching model name.
	s := Settings{Enabled: true, Provider: ProviderOpenAI, Endpoint: srv.URL + "/v1", Model: "gpt-5.5"}
	if _, _, err := NewClient().Title(context.Background(), s, "x"); err != nil || gotPath != "/v1/chat/completions" {
		t.Fatalf("openai provider: path=%q err=%v", gotPath, err)
	}
}

func TestResponsesDeploymentNameStandsInForUnknownIdentity(t *testing.T) {
	var gotPath string
	srv := chatServer(t, func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		gotPath = r.URL.Path
		responsesReply(w, "completed", "Titel")
	})
	s := Settings{Enabled: true, Provider: ProviderFoundry, Endpoint: srv.URL, Model: "gpt-6.3-astra", APIKey: "az"}
	if _, fromAI, err := NewClient().Title(context.Background(), s, "x"); err != nil || !fromAI || gotPath != "/openai/v1/responses" {
		t.Fatalf("path=%q fromAI=%v err=%v", gotPath, fromAI, err)
	}
}

func TestResponsesRetriesRejectedEffortOnceWithLow(t *testing.T) {
	var efforts []string
	srv := chatServer(t, func(w http.ResponseWriter, _ *http.Request, body map[string]any) {
		effort := body["reasoning"].(map[string]any)["effort"].(string)
		efforts = append(efforts, effort)
		if effort == "none" {
			http.Error(w, "unsupported", http.StatusBadRequest)
			return
		}
		responsesReply(w, "completed", "Titel")
	})
	s := Settings{Enabled: true, Provider: ProviderFoundry, Endpoint: srv.URL, Model: "d", ModelIdentity: "gpt-5.6-luna", APIKey: "az"}
	if title, fromAI, err := NewClient().Title(context.Background(), s, "x"); err != nil || !fromAI || title != "Titel" || strings.Join(efforts, ",") != "none,low" {
		t.Fatalf("%q %v %v efforts=%v", title, fromAI, err, efforts)
	}
}

func TestResponsesFailuresFallBackToLocalTitle(t *testing.T) {
	content := "# Wochenplanung\n\nMontag"
	s := Settings{Enabled: true, Provider: ProviderFoundry, Model: "d", ModelIdentity: "gpt-6.3-astra", APIKey: "az"}
	for name, handler := range map[string]func(http.ResponseWriter, *http.Request, map[string]any){
		"http error": func(w http.ResponseWriter, _ *http.Request, _ map[string]any) { http.Error(w, "kaputt", 500) },
		"failed":     func(w http.ResponseWriter, _ *http.Request, _ map[string]any) { responsesReply(w, "failed", "x") },
		"no text":    func(w http.ResponseWriter, _ *http.Request, _ map[string]any) { responsesReply(w, "incomplete", "") },
		"not json":   func(w http.ResponseWriter, _ *http.Request, _ map[string]any) { _, _ = w.Write([]byte("<html>")) },
		"chat shape": func(w http.ResponseWriter, _ *http.Request, _ map[string]any) { reply(w, "x") },
	} {
		s.Endpoint = chatServer(t, handler).URL
		if title, fromAI, err := NewClient().Title(context.Background(), s, content); title != "Wochenplanung" || fromAI || err == nil {
			t.Errorf("%s: %q %v %v", name, title, fromAI, err)
		}
	}
	slow := chatServer(t, func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	})
	old := Timeout
	Timeout = 100 * time.Millisecond
	t.Cleanup(func() { Timeout = old })
	s.Endpoint = slow.URL
	start := time.Now()
	if title, fromAI, err := NewClient().Title(context.Background(), s, content); title != "Wochenplanung" || fromAI || err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("timeout: %q %v %v after %v", title, fromAI, err, time.Since(start))
	}
}

func TestPingUsesResponsesWhenRequired(t *testing.T) {
	var gotPath string
	srv := chatServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		gotPath = r.URL.Path
		responsesReply(w, "incomplete", "")
	})
	s := Settings{Enabled: true, Provider: ProviderFoundry, Endpoint: srv.URL, Model: "d", ModelIdentity: "gpt-6.2-astra", APIKey: "az"}
	if err := NewClient().Ping(context.Background(), s); err != nil || gotPath != "/openai/v1/responses" {
		t.Fatalf("path=%q err=%v", gotPath, err)
	}
	denied := chatServer(t, func(w http.ResponseWriter, _ *http.Request, _ map[string]any) { http.Error(w, "no", 403) })
	s.Endpoint = denied.URL
	if err := NewClient().Ping(context.Background(), s); err == nil || err.Error() != "Endpunkt antwortete mit HTTP 403" {
		t.Fatalf("got %v", err)
	}
}
