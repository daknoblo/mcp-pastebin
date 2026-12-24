package web

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
)

// accessAllowed limits machine identities of Cloudflare Access to the start page
// and the health check, which is all a monitor needs. Access adds the assertion
// to every request it forwards; one issued for a service token names the token in
// common_name and has no subject. The signature is not checked because the header
// only ever takes rights away here: it is no login, and requests without it are
// treated as before.
func accessAllowed(r *http.Request) bool {
	assertion := r.Header.Get("Cf-Access-Jwt-Assertion")
	if assertion == "" {
		return true
	}
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && (r.URL.Path == "/" || r.URL.Path == "/healthz") {
		return true
	}
	var claims struct {
		CommonName string `json:"common_name"`
		Subject    string `json:"sub"`
	}
	parts := strings.Split(assertion, ".")
	if len(parts) != 3 {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil || json.Unmarshal(payload, &claims) != nil {
		return false
	}
	return claims.CommonName == "" && claims.Subject != ""
}
