package foundry

import (
	"errors"
	"net/url"
	"sort"
	"strings"
)

type accountProperties struct {
	Endpoint            string            `json:"endpoint"`
	Endpoints           map[string]string `json:"endpoints"`
	CustomSubDomainName string            `json:"customSubDomainName"`
}

// NormalizeEndpoint turns a resource root or an explicit …/openai/v1 URL into
// the OpenAI-compatible base URL.
func NormalizeEndpoint(raw string, allowHTTP bool) (string, error) {
	u, err := parseEndpoint(raw, allowHTTP)
	if err != nil {
		return "", err
	}
	if strings.HasSuffix(u.Path, "/openai/v1") {
		return u.String(), nil
	}
	if u.Path == "" {
		if _, domain := azureResourceHost(u.Hostname()); domain == "openai" || domain == "services" {
			u.Path = "/openai/v1"
			return u.String(), nil
		}
	}
	return "", errors.New("erwartet wird die Ressourcen-URL (https://NAME.openai.azure.com oder https://NAME.services.ai.azure.com) oder eine URL mit /openai/v1")
}

func parseEndpoint(raw string, allowHTTP bool) (*url.URL, error) {
	invalid := errors.New("Endpunkt muss eine absolute HTTPS-URL ohne Zugangsdaten, Query, Fragment oder mehrdeutige Pfadsegmente sein")
	if raw != strings.TrimSpace(raw) || len(raw) > 2048 {
		return nil, invalid
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		(u.Scheme != "https" && (!allowHTTP || u.Scheme != "http")) || strings.Contains(u.EscapedPath(), "%") {
		return nil, invalid
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return nil, invalid
		}
	}
	for strings.Contains(u.Path, "//") {
		u.Path = strings.ReplaceAll(u.Path, "//", "/")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.Host = strings.ToLower(u.Host)
	return u, nil
}

func azureResourceHost(host string) (name, domain string) {
	host = strings.ToLower(host)
	for _, entry := range []struct{ suffix, domain string }{
		{".openai.azure.com", "openai"},
		{".services.ai.azure.com", "services"},
		{".cognitiveservices.azure.com", "cognitive"},
	} {
		if !strings.HasSuffix(host, entry.suffix) {
			continue
		}
		name = strings.TrimSuffix(strings.TrimSuffix(host, entry.suffix), ".privatelink")
		if validName(name, "-") {
			return name, entry.domain
		}
	}
	return "", ""
}

// selectEndpoint picks the inference endpoint from the account metadata. An
// override must match that metadata, so the bearer token can only go to a host
// the resource itself advertises.
func selectEndpoint(p accountProperties, override string, allowHTTP bool) (string, error) {
	if override != "" {
		endpoint, err := NormalizeEndpoint(override, allowHTTP)
		if err != nil {
			return "", errors.New("AZURE_ENDPOINT ist ungültig: " + err.Error())
		}
		target, _ := url.Parse(endpoint)
		if !matchesAccount(target, p, allowHTTP) {
			return "", errors.New("AZURE_ENDPOINT passt nicht zu den Endpunkten, die Azure für die Ressource meldet. Wert prüfen oder entfernen.")
		}
		return endpoint, nil
	}
	const legacy = "Azure OpenAI Legacy API - Latest moniker"
	for _, raw := range []string{p.Endpoints[legacy], p.Endpoint} {
		if endpoint, err := NormalizeEndpoint(raw, allowHTTP); err == nil {
			return endpoint, nil
		}
	}
	candidates := map[string]bool{}
	for _, raw := range p.Endpoints {
		if endpoint, err := NormalizeEndpoint(raw, allowHTTP); err == nil {
			candidates[endpoint] = true
		}
	}
	if len(candidates) == 1 {
		for candidate := range candidates {
			return candidate, nil
		}
	}
	if len(candidates) > 1 {
		return "", errors.New("Die Ressource meldet mehrere passende Endpunkte. AZURE_ENDPOINT setzen (…/openai/v1).")
	}
	return "", errors.New("Die Ressource meldet keinen passenden OpenAI-Endpunkt. AZURE_ENDPOINT setzen (…/openai/v1).")
}

func matchesAccount(target *url.URL, p accountProperties, allowHTTP bool) bool {
	targetName, _ := azureResourceHost(target.Hostname())
	port := func(u *url.URL) string {
		if u.Port() == "" {
			return "443"
		}
		return u.Port()
	}
	metadata := []string{p.Endpoint}
	keys := make([]string, 0, len(p.Endpoints))
	for key := range p.Endpoints {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		metadata = append(metadata, p.Endpoints[key])
	}
	for _, raw := range metadata {
		other, err := parseEndpoint(raw, allowHTTP)
		if err != nil {
			continue
		}
		if strings.EqualFold(target.Hostname(), other.Hostname()) && port(target) == port(other) {
			if targetName != "" && target.Path == "/openai/v1" {
				return true
			}
			if targetName == "" {
				expected := other.Path
				if !strings.HasSuffix(expected, "/openai/v1") {
					expected += "/openai/v1"
				}
				if target.Path == expected {
					return true
				}
			}
			continue
		}
		otherName, _ := azureResourceHost(other.Hostname())
		if targetName != "" && targetName == otherName && target.Path == "/openai/v1" && port(target) == "443" && port(other) == "443" {
			return true
		}
	}
	return targetName != "" && target.Path == "/openai/v1" && port(target) == "443" && strings.EqualFold(targetName, p.CustomSubDomainName)
}
