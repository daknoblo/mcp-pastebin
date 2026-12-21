package foundry

import (
	"fmt"
	"strings"
	"time"
)

// The classification follows ai-ui (internal/foundry/catalog.go): ARM leaves
// capability metadata out or reports it incompletely for new models, so an
// explicit profile table decides first and the capabilities are only an extra
// hint. mcp-pastebin only needs chat; everything else is listed with a reason.
// New models must be added to modelProfiles, as in ai-ui.

type operationSet uint8

const (
	chatBit operationSet = 1 << iota
	embeddingsBit
	imagesBit
	visionBit
)

type modelProfile struct {
	format     string
	operations operationSet
}

// armDeployment is the part of an ARM deployment the classification needs.
type armDeployment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	SKU  struct {
		Name string `json:"name"`
	} `json:"sku"`
	Properties struct {
		Model struct {
			Name    string `json:"name"`
			Version string `json:"version"`
			Format  string `json:"format"`
		} `json:"model"`
		ProvisioningState string            `json:"provisioningState"`
		Capabilities      map[string]string `json:"capabilities"`
	} `json:"properties"`
}

// capabilityKeys are the recognized boolean ARM hints. Explicit restrictions
// override the profiles.
var (
	chatKeys   = []string{"chatcompletion", "chatcompletions"}
	visionKeys = []string{"vision", "imageinput"}
)

func capabilityKey(value string) string {
	return strings.NewReplacer("-", "", "_", "", " ", "").Replace(strings.ToLower(strings.TrimSpace(value)))
}

// capability reads recognized keys: present, enabled (true value) and valid (only "true"/"false").
func (d armDeployment) capability(keys ...string) (present, enabled, valid bool) {
	enabled, valid = true, true
	for key, value := range d.Properties.Capabilities {
		for _, recognized := range keys {
			if capabilityKey(key) != recognized {
				continue
			}
			present = true
			switch strings.ToLower(strings.TrimSpace(value)) {
			case "true":
			case "false":
				enabled = false
			default:
				valid, enabled = false, false
			}
		}
	}
	return present, present && enabled, present && valid
}

// CanonicalModel strips a trailing date version (gpt-4o-2024-08-06 → gpt-4o).
func CanonicalModel(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if len(name) > 11 && name[len(name)-11] == '-' {
		if _, err := time.Parse("2006-01-02", name[len(name)-10:]); err == nil {
			return name[:len(name)-11]
		}
	}
	return name
}

func matchesFormat(actual, expected string) bool {
	return actual == expected || (expected == "mistral" && actual == "mistralai")
}

// classify decides whether a deployment can answer chat requests. The reason is
// German and user-facing.
func classify(d armDeployment) (bool, string) {
	if !strings.EqualFold(d.Properties.ProvisioningState, "Succeeded") {
		return false, "Bereitstellung nicht abgeschlossen"
	}
	if strings.Contains(strings.ToLower(d.SKU.Name), "batch") {
		return false, "Batch-Deployment, kein synchroner Chat"
	}
	if present, enabled, valid := d.capability("batchonly"); present && (!valid || enabled) {
		return false, "Deployment ist nur für Batch-Aufträge nutzbar"
	}
	for key, value := range d.Properties.Capabilities {
		switch capabilityKey(key) {
		case "inferenceprotocol", "protocol":
			switch strings.ToLower(strings.TrimSpace(value)) {
			case "openai", "openai-compatible", "openai_v1", "openai-v1":
			default:
				return false, "Deployment verlangt ein nicht unterstütztes Inferenzprotokoll"
			}
		}
	}
	model := CanonicalModel(d.Properties.Model.Name)
	format := capabilityKey(d.Properties.Model.Format)
	if format == "anthropic" || strings.HasPrefix(model, "claude-") {
		return false, "Anthropic-Modell (native Messages-API wird nicht unterstützt)"
	}
	if model == "dall-e-3" || strings.HasPrefix(model, "dall-e") {
		return false, "Bildmodell, kein Chat-Modell"
	}
	if format == "cohere" && strings.Contains(model, "embed") {
		return false, "Embedding-Modell, kein Chat-Modell"
	}
	if (strings.HasPrefix(model, "gpt-") && (strings.HasSuffix(model, "-pro") || strings.Contains(model, "-codex"))) ||
		strings.HasPrefix(model, "codex-") || model == "computer-use-preview" {
		return false, "Pro-/Codex-Modell, das nur über die Responses-API läuft; für Titel nicht vorgesehen"
	}
	if model == "gpt-35-turbo-instruct" || model == "gpt-3.5-turbo-instruct" {
		return false, "Legacy-Text-Completion-Modell, kein Chat-Modell"
	}
	tokens := strings.FieldsFunc(model+"-"+strings.ToLower(d.Properties.Model.Version), func(r rune) bool { return r == '-' || r == '_' })
	for _, excluded := range []string{"realtime", "audio", "transcribe", "whisper", "tts", "sora", "batch"} {
		for _, token := range tokens {
			if token == excluded {
				return false, "Audio-, Realtime-, Video- oder Batch-Modell, kein Chat-Modell"
			}
		}
	}
	profile, known := modelProfiles[model]
	if !known {
		if reason := kindReason(tokens); reason != "" {
			return false, reason
		}
		profile, known = d.advertisedChatProfile(format)
	}
	if !known || !matchesFormat(format, profile.format) {
		return false, fmt.Sprintf("unbekanntes Modell „%s“ (Format „%s“) ohne Chat-Metadaten; es muss in die Profil-Tabelle (internal/foundry/catalog.go) eingetragen werden", d.Properties.Model.Name, d.Properties.Model.Format)
	}
	if profile.operations&chatBit == 0 {
		switch {
		case profile.operations&embeddingsBit != 0:
			return false, "Embedding-Modell, kein Chat-Modell"
		case profile.operations&imagesBit != 0:
			return false, "Bildmodell, kein Chat-Modell"
		}
		return false, "kein Chat-Modell"
	}
	if present, enabled, valid := d.capability(chatKeys...); present {
		if !valid {
			return false, "Deployment meldet einen unbekannten Wert für chatCompletion"
		}
		if !enabled {
			return false, "Deployment meldet chatCompletion=false"
		}
	}
	return true, ""
}

func kindReason(tokens []string) string {
	for _, token := range tokens {
		switch token {
		case "embedding", "embeddings", "embed":
			return "Embedding-Modell, kein Chat-Modell"
		case "image", "dall", "flux":
			return "Bildmodell, kein Chat-Modell"
		}
	}
	return ""
}

// advertisedChatProfile accepts a new model name that advertises chat support
// on a format already known here. Model-kind exclusions run before it.
func (d armDeployment) advertisedChatProfile(format string) (modelProfile, bool) {
	if _, enabled, valid := d.capability(chatKeys...); !enabled || !valid {
		return modelProfile{}, false
	}
	for _, profile := range modelProfiles {
		if profile.operations&chatBit != 0 && matchesFormat(format, profile.format) {
			operations := chatBit
			if _, enabled, valid := d.capability(visionKeys...); enabled && valid {
				operations |= visionBit
			}
			return modelProfile{format: format, operations: operations}, true
		}
	}
	return modelProfile{}, false
}

// UsesResponses reports whether a model is addressed through the Responses API
// instead of Chat Completions (same rule as ai-ui's useResponses).
func UsesResponses(model string) bool {
	model = CanonicalModel(model)
	return strings.HasPrefix(model, "gpt-6-") || model == "gpt-6.2-astra" || model == "gpt-6.3-astra" ||
		strings.HasPrefix(model, "gpt-5.6-") || model == "gpt-5.5" || strings.HasPrefix(model, "gpt-5.5-")
}

// LowestReasoningEffort is the smallest reasoning effort a Responses model
// accepts (ai-ui: GPT-6 knows low…xhigh, GPT-5.x adds none); short titles need no reasoning.
func LowestReasoningEffort(model string) string {
	if strings.HasPrefix(CanonicalModel(model), "gpt-6") {
		return "low"
	}
	return "none"
}

// Profiles provide defaults when ARM omits capability metadata. They are keyed
// by canonical model names, never customer deployment aliases. Keep in sync
// with ai-ui.
var modelProfiles = map[string]modelProfile{
	"model-router":                           {"openai", chatBit},
	"gpt-35-turbo":                           {"openai", chatBit},
	"gpt-3.5-turbo":                          {"openai", chatBit},
	"gpt-4":                                  {"openai", chatBit},
	"gpt-4-32k":                              {"openai", chatBit},
	"gpt-4-turbo":                            {"openai", chatBit | visionBit},
	"gpt-4-turbo-preview":                    {"openai", chatBit},
	"gpt-4o":                                 {"openai", chatBit | visionBit},
	"gpt-4o-mini":                            {"openai", chatBit | visionBit},
	"gpt-4.1":                                {"openai", chatBit | visionBit},
	"gpt-4.1-mini":                           {"openai", chatBit | visionBit},
	"gpt-4.1-nano":                           {"openai", chatBit | visionBit},
	"gpt-4.5-preview":                        {"openai", chatBit | visionBit},
	"gpt-5":                                  {"openai", chatBit | visionBit},
	"gpt-5-mini":                             {"openai", chatBit | visionBit},
	"gpt-5-nano":                             {"openai", chatBit | visionBit},
	"gpt-5-chat":                             {"openai", chatBit | visionBit},
	"gpt-5-chat-latest":                      {"openai", chatBit | visionBit},
	"gpt-5.1":                                {"openai", chatBit | visionBit},
	"gpt-5.1-chat":                           {"openai", chatBit | visionBit},
	"gpt-5.2":                                {"openai", chatBit | visionBit},
	"gpt-5.2-chat":                           {"openai", chatBit | visionBit},
	"gpt-5.4":                                {"openai", chatBit | visionBit},
	"gpt-5.4-mini":                           {"openai", chatBit | visionBit},
	"gpt-5.4-nano":                           {"openai", chatBit | visionBit},
	"gpt-5.5":                                {"openai", chatBit | visionBit},
	"gpt-5.6-sol":                            {"openai", chatBit | visionBit},
	"gpt-5.6-terra":                          {"openai", chatBit | visionBit},
	"gpt-5.6-luna":                           {"openai", chatBit | visionBit},
	"gpt-6-astra":                            {"openai", chatBit | visionBit},
	"gpt-6.2-astra":                          {"openai", chatBit | visionBit},
	"gpt-6.3-astra":                          {"openai", chatBit | visionBit},
	"gpt-chat-latest":                        {"openai", chatBit},
	"o1":                                     {"openai", chatBit | visionBit},
	"o1-preview":                             {"openai", chatBit},
	"o1-mini":                                {"openai", chatBit},
	"o3":                                     {"openai", chatBit | visionBit},
	"o3-mini":                                {"openai", chatBit},
	"o4-mini":                                {"openai", chatBit | visionBit},
	"text-embedding-ada-002":                 {"openai", embeddingsBit},
	"text-embedding-3-small":                 {"openai", embeddingsBit},
	"text-embedding-3-large":                 {"openai", embeddingsBit},
	"gpt-image-1":                            {"openai", imagesBit},
	"gpt-image-1-mini":                       {"openai", imagesBit},
	"gpt-image-1.5":                          {"openai", imagesBit},
	"gpt-image-2":                            {"openai", imagesBit},
	"gpt-image-2.5-sunburst":                 {"openai", imagesBit},
	"flux.2-pro":                             {"blackforestlabs", imagesBit},
	"flux.2-flex":                            {"blackforestlabs", imagesBit},
	"deepseek-r1":                            {"deepseek", chatBit},
	"deepseek-r1-0528":                       {"deepseek", chatBit},
	"deepseek-v3":                            {"deepseek", chatBit},
	"deepseek-v3-0324":                       {"deepseek", chatBit},
	"deepseek-v3.1":                          {"deepseek", chatBit},
	"deepseek-v3.2":                          {"deepseek", chatBit},
	"phi-4":                                  {"microsoft", chatBit},
	"phi-4-mini-instruct":                    {"microsoft", chatBit},
	"phi-4-reasoning":                        {"microsoft", chatBit},
	"phi-4-mini-reasoning":                   {"microsoft", chatBit},
	"phi-4-multimodal-instruct":              {"microsoft", chatBit | visionBit},
	"phi-3.5-mini-instruct":                  {"microsoft", chatBit},
	"phi-3.5-moe-instruct":                   {"microsoft", chatBit},
	"phi-3.5-vision-instruct":                {"microsoft", chatBit | visionBit},
	"meta-llama-3.1-8b-instruct":             {"meta", chatBit},
	"meta-llama-3.1-70b-instruct":            {"meta", chatBit},
	"meta-llama-3.1-405b-instruct":           {"meta", chatBit},
	"llama-3.3-70b-instruct":                 {"meta", chatBit},
	"llama-3.2-11b-vision-instruct":          {"meta", chatBit | visionBit},
	"llama-3.2-90b-vision-instruct":          {"meta", chatBit | visionBit},
	"llama-4-scout-17b-16e-instruct":         {"meta", chatBit | visionBit},
	"llama-4-maverick-17b-128e-instruct-fp8": {"meta", chatBit | visionBit},
	"mistral-large":                          {"mistral", chatBit},
	"mistral-large-2407":                     {"mistral", chatBit},
	"mistral-large-2411":                     {"mistral", chatBit},
	"mistral-small":                          {"mistral", chatBit},
	"mistral-small-2503":                     {"mistral", chatBit | visionBit},
	"mistral-medium-2505":                    {"mistral", chatBit | visionBit},
	"mistral-nemo":                           {"mistral", chatBit},
	"codestral-2501":                         {"mistral", chatBit},
	"pixtral-large-2411":                     {"mistral", chatBit | visionBit},
	"command-r":                              {"cohere", chatBit},
	"command-r-plus":                         {"cohere", chatBit},
	"command-r-08-2024":                      {"cohere", chatBit},
	"command-r-plus-08-2024":                 {"cohere", chatBit},
	"command-a-03-2025":                      {"cohere", chatBit},
	"cohere-command-r":                       {"cohere", chatBit},
	"cohere-command-r-plus":                  {"cohere", chatBit},
	"cohere-command-a":                       {"cohere", chatBit},
	"grok-3":                                 {"xai", chatBit},
	"grok-3-mini":                            {"xai", chatBit},
	"grok-4":                                 {"xai", chatBit},
	"grok-4.3":                               {"xai", chatBit},
	"grok-4-fast-reasoning":                  {"xai", chatBit | visionBit},
	"grok-4-fast-non-reasoning":              {"xai", chatBit | visionBit},
}
