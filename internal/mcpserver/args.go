package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type handledKey struct{}

// prepareCalls accepts common harmless spellings before the schema is checked,
// and logs calls the schema rejects: those never reach a tool body.
func (s *server) prepareCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if !ok {
			return next(ctx, method, req)
		}
		call.Params.Arguments = normalizeArguments(call.Params.Arguments)
		handled := false
		result, err := next(context.WithValue(ctx, handledKey{}, &handled), method, req)
		if res, ok := result.(*mcp.CallToolResult); !handled && (err != nil || (ok && res != nil && res.IsError)) {
			// The tool name comes from the client, so it is only logged if it exists.
			name := call.Params.Name
			if !knownTools[name] {
				name = "unbekannt"
			}
			s.log.Info("MCP-Aufruf", "tool", name, "outcome", "error", "error_kind", "invalid", "reason", "schema")
		}
		return result, err
	}
}

var knownTools = map[string]bool{"search": true, "list": true, "list_groups": true, "get": true, "get_file": true, "create": true, "upload_file": true}

// normalizeArguments drops empty optional choices (models often send "" for
// "default") and unifies the spelling of the encoding.
func normalizeArguments(raw json.RawMessage) json.RawMessage {
	var args map[string]json.RawMessage
	if json.Unmarshal(raw, &args) != nil {
		return raw
	}
	changed := false
	for _, name := range []string{"type", "sort", "order", "encoding"} {
		var value string
		if len(args[name]) > 64 || json.Unmarshal(args[name], &value) != nil {
			continue
		}
		clean := strings.ToLower(strings.TrimSpace(value))
		if name == "encoding" && (clean == "utf8" || clean == "text" || clean == "plain") {
			clean = "utf-8"
		}
		switch {
		case clean == "":
			delete(args, name)
		case clean != value:
			encoded, err := json.Marshal(clean)
			if err != nil {
				return raw
			}
			args[name] = encoded
		default:
			continue
		}
		changed = true
	}
	if !changed {
		return raw
	}
	b, err := json.Marshal(args)
	if err != nil {
		return raw
	}
	return b
}

// schema derives the input schema of a tool and adds the allowed values, which
// struct tags cannot express.
func schema[In any](enums map[string][]any) *jsonschema.Schema {
	out, err := jsonschema.For[In](nil)
	if err != nil {
		panic(err) // the types are fixed at compile time
	}
	for name, values := range enums {
		out.Properties[name].Enum = values
	}
	return out
}

// decodeBase64 explains the usual mistakes instead of only refusing them.
func decodeBase64(content string) ([]byte, error) {
	data, err := base64.StdEncoding.DecodeString(content)
	if err == nil {
		return data, nil
	}
	const prefix = "content ist kein gültiges base64: "
	compact := strings.NewReplacer("\r", "", "\n", "").Replace(content)
	var position base64.CorruptInputError
	switch {
	case strings.HasPrefix(content, "data:"):
		return nil, userError{"base64_data_url", prefix + "Das Präfix „data:…;base64,“ weglassen und nur die Daten senden"}
	case strings.ContainsAny(content, "-_") && !strings.ContainsAny(content, "+/"):
		return nil, userError{"base64_url_alphabet", prefix + "Es nutzt das URL-Alphabet; „-“ durch „+“ und „_“ durch „/“ ersetzen"}
	case len(compact)%4 != 0 && !strings.Contains(compact, "="):
		return nil, userError{"base64_length", prefix + "Die Länge ist kein Vielfaches von 4. Entweder fehlt das „=“ am Ende oder der Inhalt ist abgeschnitten; vollständig neu kodieren"}
	case errors.As(err, &position):
		return nil, userError{"base64", prefix + "ungültiges Zeichen oder falsches Ende bei Position " + itoa(int64(position)) + "; vollständig neu kodieren (Standard-Alphabet, mit „=“ aufgefüllt)"}
	}
	return nil, userError{"base64", prefix + "vollständig neu kodieren (Standard-Alphabet, mit „=“ aufgefüllt)"}
}

var textExtensions = map[string]bool{".txt": true, ".b64": true, ".base64": true, ".pem": true, ".key": true, ".crt": true, ".cer": true, ".log": true, ".md": true, ".json": true, ".csv": true}

// looksLikeBase64 finds binary files sent as base64 without saying so.
func looksLikeBase64(filename, content string) bool {
	if len(content) < 64 || len(content)%4 != 0 || textExtensions[strings.ToLower(path.Ext(filename))] || strings.ContainsAny(content, " \r\n") {
		return false
	}
	_, err := base64.StdEncoding.DecodeString(content)
	return err == nil
}
