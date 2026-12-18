package foundry

import (
	"strings"
	"testing"
)

const resourceID = "/subscriptions/00000000-1111-2222-3333-444444444444/resourceGroups/rg/providers/Microsoft.CognitiveServices/accounts/res1"

func TestNewValidatesIdentityAndNamesMissingVariables(t *testing.T) {
	good := Identity{ResourceID: resourceID, TenantID: "t", ClientID: "c", ClientSecret: "s"}
	if _, err := New(good); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		change func(*Identity)
		want   string
	}{
		"tenant":      {func(i *Identity) { i.TenantID = "" }, "AZURE_TENANT_ID"},
		"client":      {func(i *Identity) { i.ClientID = " " }, "AZURE_CLIENT_ID"},
		"secret":      {func(i *Identity) { i.ClientSecret = "" }, "AZURE_CLIENT_SECRET"},
		"resource":    {func(i *Identity) { i.ResourceID = "/subscriptions/x" }, "AZURE_RESOURCE_ID"},
		"tenant path": {func(i *Identity) { i.TenantID = "../evil" }, "ungültige Zeichen"},
		"override":    {func(i *Identity) { i.EndpointOverride = "http://x.openai.azure.com" }, "AZURE_ENDPOINT"},
	} {
		id := good
		tc.change(&id)
		if _, err := New(id); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
}

func TestEndpointSelection(t *testing.T) {
	props := accountProperties{
		Endpoint:  "https://res1.cognitiveservices.azure.com/",
		Endpoints: map[string]string{"OpenAI Language Model Instance API": "https://res1.openai.azure.com/"},
	}
	got, err := selectEndpoint(props, "", false)
	if err != nil || got != "https://res1.openai.azure.com/openai/v1" {
		t.Fatalf("discovered %q, %v", got, err)
	}
	if got, err = selectEndpoint(props, "https://res1.openai.azure.com/openai/v1", false); err != nil || got != "https://res1.openai.azure.com/openai/v1" {
		t.Fatalf("override %q, %v", got, err)
	}
	for _, bad := range []string{"https://evil.example.com/openai/v1", "https://other.openai.azure.com", "http://res1.openai.azure.com/openai/v1", "https://res1.openai.azure.com/openai/v1?x=1", "https://u:p@res1.openai.azure.com"} {
		if _, err := selectEndpoint(props, bad, false); err == nil {
			t.Errorf("override %q accepted", bad)
		}
	}
	if _, err := selectEndpoint(accountProperties{}, "", false); err == nil || !strings.Contains(err.Error(), "AZURE_ENDPOINT") {
		t.Errorf("missing metadata must point to AZURE_ENDPOINT: %v", err)
	}
}

func armDeploymentFor(model, state, format string, capabilities map[string]string) armDeployment {
	var d armDeployment
	d.Properties.Model.Name, d.Properties.Model.Format, d.Properties.ProvisioningState = model, format, state
	d.Properties.Capabilities = capabilities
	return d
}

func TestClassifyKnownProfilesIgnoreMissingCapabilities(t *testing.T) {
	for _, model := range []string{
		"gpt-6-astra", "gpt-6.2-astra", "gpt-6.3-astra", "gpt-5.5", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna",
		"gpt-4o-mini", "gpt-5.1", "o4-mini", "model-router", "gpt-4o-2024-08-06",
	} {
		if ok, reason := classify(armDeploymentFor(model, "Succeeded", "OpenAI", nil)); !ok {
			t.Errorf("%s must be selectable without capabilities: %s", model, reason)
		}
	}
	for model, format := range map[string]string{"phi-4-mini-instruct": "Microsoft", "Meta-Llama-3.1-8B-Instruct": "Meta", "llama-3.3-70b-instruct": "Meta", "grok-4": "xAI", "mistral-small-2503": "Mistral AI", "deepseek-v3.2": "DeepSeek"} {
		if ok, reason := classify(armDeploymentFor(model, "Succeeded", format, nil)); !ok {
			t.Errorf("%s (%s) must be selectable: %s", model, format, reason)
		}
	}
}

func TestClassifyRejectsOtherModelKindsWithReason(t *testing.T) {
	for model, reason := range map[string]string{
		"text-embedding-3-large": "Embedding", "gpt-image-1": "Bildmodell", "dall-e-3": "Bildmodell", "flux.2-pro": "Bildmodell",
		"whisper": "Audio", "gpt-4o-realtime-preview": "Audio", "gpt-4o-transcribe": "Audio", "gpt-4o-mini-tts": "Audio",
		"gpt-5-pro": "Responses", "gpt-5.1-codex": "Responses", "gpt-35-turbo-instruct": "Legacy", "o1-pro": "unbekannt",
	} {
		format := "OpenAI"
		if strings.HasPrefix(model, "flux") {
			format = "BlackForestLabs"
		}
		ok, got := classify(armDeploymentFor(model, "Succeeded", format, nil))
		if ok || !strings.Contains(got, reason) {
			t.Errorf("%s: usable=%v reason=%q, want reason containing %q", model, ok, got, reason)
		}
	}
	if ok, got := classify(armDeploymentFor("claude-sonnet", "Succeeded", "Anthropic", nil)); ok || !strings.Contains(got, "Anthropic") {
		t.Errorf("Anthropic-native models need another API: %v %q", ok, got)
	}
	if ok, got := classify(armDeploymentFor("gpt-4o", "Creating", "OpenAI", nil)); ok || got == "" {
		t.Errorf("deployment still being created must not be selectable")
	}
	batch := armDeploymentFor("gpt-4o", "Succeeded", "OpenAI", nil)
	batch.SKU.Name = "GlobalBatch"
	if ok, _ := classify(batch); ok {
		t.Errorf("batch deployments are not selectable")
	}
}

func TestClassifyUnknownModelsNeedChatMetadata(t *testing.T) {
	ok, reason := classify(armDeploymentFor("gpt-9-future", "Succeeded", "OpenAI", nil))
	if ok || !strings.Contains(reason, "catalog.go") {
		t.Errorf("unknown model without metadata: %v %q", ok, reason)
	}
	if ok, reason := classify(armDeploymentFor("gpt-9-future", "Succeeded", "OpenAI", map[string]string{"chatCompletion": "true"})); !ok {
		t.Errorf("unknown model that advertises chat must be selectable: %s", reason)
	}
	if ok, _ := classify(armDeploymentFor("gpt-9-future", "Succeeded", "OpenAI", map[string]string{"chatCompletion": "false"})); ok {
		t.Errorf("unknown model with chatCompletion=false must not be selectable")
	}
	if ok, _ := classify(armDeploymentFor("new-vendor-model", "Succeeded", "NewVendor", map[string]string{"chatCompletion": "true"})); ok {
		t.Errorf("advertised chat is only trusted on formats known here")
	}
}

func TestClassifyExplicitChatCompletionFalseWinsOverProfile(t *testing.T) {
	ok, reason := classify(armDeploymentFor("gpt-6.3-astra", "Succeeded", "OpenAI", map[string]string{"chatCompletion": "false"}))
	if ok || !strings.Contains(reason, "chatCompletion=false") {
		t.Errorf("got %v %q", ok, reason)
	}
	if ok, _ := classify(armDeploymentFor("gpt-6.3-astra", "Succeeded", "OpenAI", map[string]string{"chatCompletion": "true", "vision": "true"})); !ok {
		t.Errorf("explicit chatCompletion=true must stay selectable")
	}
}

func TestUsesResponsesLikeAIUI(t *testing.T) {
	for model, want := range map[string]bool{
		"gpt-6-astra": true, "gpt-6.2-astra": true, "gpt-6.3-astra": true, "GPT-6.3-Astra-2026-09-01": true,
		"gpt-5.5": true, "gpt-5.5-mini": true, "gpt-5.6-sol": true, "gpt-5.6-luna": true,
		"gpt-5.4": false, "gpt-5.1": false, "gpt-4o": false, "o4-mini": false, "phi-4-mini-instruct": false, "": false,
	} {
		if got := UsesResponses(model); got != want {
			t.Errorf("%q: %v, want %v", model, got, want)
		}
	}
	if LowestReasoningEffort("gpt-6.3-astra") != "low" || LowestReasoningEffort("gpt-5.6-sol") != "none" {
		t.Errorf("lowest reasoning effort per family")
	}
}

func TestNextPageStaysOnTheSameListing(t *testing.T) {
	c, err := New(Identity{ResourceID: resourceID, TenantID: "t", ClientID: "c", ClientSecret: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.nextPage("https://management.azure.com"+resourceID+"/deployments?api-version=2024-10-01&$skiptoken=2", resourceID+"/deployments"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"https://evil.example.com" + resourceID + "/deployments?api-version=2024-10-01",
		"https://management.azure.com" + resourceID + "/other",
		"http://management.azure.com" + resourceID + "/deployments",
		"https://u:p@management.azure.com" + resourceID + "/deployments",
	} {
		if _, err := c.nextPage(bad, resourceID+"/deployments"); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
