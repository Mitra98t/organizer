package mcp

import (
	"encoding/json"
	"strings"

	"organizer/internal/api"
)

// Resources, for the clients that use them: an item as JSON (organizer://item/SCH-042) and a document as text
// (organizer://doc/31). They are the tools item_get and doc_read under another name, with the same policy, limits
// and log; nothing is listed (the inventory may be large): the templates say how to name one.

func resourceTemplates(c *api.Ctx) []any {
	a := agentOf(c)
	out := []any{}
	if t := registry["item_get"]; visible(t, c.User, a) {
		out = append(out, map[string]any{"uriTemplate": "organizer://item/{code}", "name": "item", "title": "Inventory item",
			"description": "An inventory item by its code (e.g. organizer://item/SCH-042), as JSON: fields, documents, versions, releases.",
			"mimeType":    "application/json"})
	}
	if t := registry["doc_read"]; visible(t, c.User, a) {
		out = append(out, map[string]any{"uriTemplate": "organizer://doc/{id}", "name": "document", "title": "Document",
			"description": "A document's text by its id (e.g. organizer://doc/31); a PDF or binary file says where to download it.",
			"mimeType":    "text/plain"})
	}
	return out
}

// readResource is resources/read: the tool behind the address, its answer as the resource's contents.
func readResource(x *exchange, uri string) ([]any, *rpcError) {
	notFound := func(msg string) *rpcError {
		if x.modern {
			return fail(400, codeInvalidParams, msg, map[string]any{"uri": uri})
		}
		return fail(200, codeNoResource, msg, map[string]any{"uri": uri})
	}
	rest, ok := strings.CutPrefix(uri, "organizer://")
	kind, key, _ := strings.Cut(rest, "/")
	if !ok || key == "" {
		return nil, notFound("Resource not found: " + uri)
	}
	var tool string
	args := map[string]any{}
	mime := "application/json"
	switch kind {
	case "item":
		tool, args["code"] = "item_get", key
	case "doc":
		tool, mime = "doc_read", "text/plain"
		var n float64
		if err := json.Unmarshal([]byte(key), &n); err != nil {
			return nil, notFound("Resource not found: " + uri)
		}
		args["id"], args["max_chars"] = n, 100000
	default:
		return nil, notFound("Resource not found: " + uri)
	}
	res := x.callTool(map[string]any{"name": tool, "arguments": args})
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	if res["isError"] == true {
		var e struct {
			Error string `json:"error"`
		}
		json.Unmarshal([]byte(text), &e)
		return nil, notFound(e.Error)
	}
	if kind == "doc" {
		var d map[string]any
		json.Unmarshal([]byte(text), &d)
		if t, ok := d["text"].(string); ok {
			text = t
		} else {
			text = strings.TrimSpace(fmtNote(d))
		}
	}
	return []any{map[string]any{"uri": uri, "mimeType": mime, "text": text}}, nil
}

func fmtNote(d map[string]any) string {
	s, _ := d["note"].(string)
	if dl, ok := d["download"].(string); ok {
		s += "\nDownload: " + dl
	}
	return s
}
