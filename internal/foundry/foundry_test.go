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

func TestChatCapable(t *testing.T) {
	deployment := func(model, state, format string) armDeployment {
		var d armDeployment
		d.Properties.Model.Name, d.Properties.Model.Format, d.Properties.ProvisioningState = model, format, state
		return d
	}
	for model, want := range map[string]bool{
		"gpt-4o-mini": true, "gpt-5.1": true, "o4-mini": true, "model-router": true,
		"text-embedding-3-large": false, "whisper": false, "gpt-4o-realtime-preview": false, "gpt-image-1": false, "dall-e-3": false, "o1-pro": false,
	} {
		if got, _ := chatCapable(deployment(model, "Succeeded", "OpenAI")); got != want {
			t.Errorf("%s: usable=%v, want %v", model, got, want)
		}
	}
	if ok, reason := chatCapable(deployment("gpt-4o", "Creating", "OpenAI")); ok || reason == "" {
		t.Errorf("deployment still being created must not be selectable")
	}
	if ok, _ := chatCapable(deployment("claude-sonnet", "Succeeded", "Anthropic")); ok {
		t.Errorf("Anthropic-native models need another API")
	}
}

func TestNextPageStaysOnTheDeploymentsListing(t *testing.T) {
	c, err := New(Identity{ResourceID: resourceID, TenantID: "t", ClientID: "c", ClientSecret: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.nextPage("https://management.azure.com" + resourceID + "/deployments?api-version=2024-10-01&$skiptoken=2"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"https://evil.example.com" + resourceID + "/deployments?api-version=2024-10-01",
		"https://management.azure.com" + resourceID + "/other",
		"http://management.azure.com" + resourceID + "/deployments",
		"https://u:p@management.azure.com" + resourceID + "/deployments",
	} {
		if _, err := c.nextPage(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
