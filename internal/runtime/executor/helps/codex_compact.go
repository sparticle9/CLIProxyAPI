package helps

import (
	"errors"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

// CodexCompactRequest turns a standalone full window into one Responses turn.
// The regular Codex request builder still applies translation and payload rules.
func CodexCompactRequest(payload []byte) ([]byte, error) {
	if !ojson.ValidBytes(payload) || !HasResponsesCompactionConversationInput(payload) {
		return nil, errors.New("compaction requires a non-empty input window")
	}
	doc := ojson.NewDoc(payload)
	if doc.Get("previous_response_id").Type != ojson.Null || doc.Get("conversation").Type != ojson.Null {
		return nil, errors.New("compaction requires the full input without a stored conversation or previous_response_id")
	}
	if doc.Get("stream").Bool() || doc.Get("background").Bool() {
		return nil, errors.New("compaction requires a synchronous request")
	}
	input := doc.Get("input")
	if input.Type == ojson.String {
		message := map[string]any{
			"type": "message", "role": "user",
			"content": []map[string]string{{"type": "input_text", "text": input.String()}},
		}
		if err := doc.Set("input", []any{message}); err != nil {
			return nil, err
		}
	}
	items := doc.Get("input").Array()
	hasTrigger := false
	for i, item := range items {
		if !item.IsObject() {
			return nil, errors.New("invalid compaction input item")
		}
		switch item.Get("type").String() {
		case "configuration_update":
			return nil, errors.New("remove configuration_update items before standalone compaction")
		case "compaction_trigger":
			if i != len(items)-1 {
				return nil, errors.New("compaction_trigger must be the final input item")
			}
			hasTrigger = true
		}
	}
	if !hasTrigger {
		if err := doc.SetRaw("input.-1", `{"type":"compaction_trigger"}`); err != nil {
			return nil, err
		}
	}
	if err := doc.Set("store", false); err != nil {
		return nil, err
	}
	return doc.Bytes(), nil
}

// CodexCompactResponse preserves the complete window returned by the backend.
// Never present a normal assistant turn or a partial result as a compaction.
func CodexCompactResponse(payload []byte) ([]byte, error) {
	src := ojson.NewDoc(payload)
	id := src.Get("id")
	output := src.Get("output")
	invalid := errors.New("missing completed Codex compaction")
	if !ojson.ValidBytes(payload) || src.Get("status").String() != "completed" ||
		id.Type != ojson.String || strings.TrimSpace(id.String()) == "" || !output.IsArray() {
		return nil, invalid
	}
	hasCompaction := false
	for _, item := range output.Array() {
		if !item.IsObject() {
			return nil, invalid
		}
		if item.Get("type").String() == "compaction" {
			content := item.Get("encrypted_content")
			if content.Type != ojson.String || strings.TrimSpace(content.String()) == "" {
				return nil, invalid
			}
			hasCompaction = true
		}
	}
	if !hasCompaction {
		return nil, invalid
	}
	dst := ojson.NewDocString(`{"object":"response.compaction"}`)
	for _, key := range []string{"id", "created_at", "output", "usage"} {
		if v := src.Get(key); v.Exists() {
			if err := dst.SetRaw(key, v.Raw); err != nil {
				return nil, err
			}
		}
	}
	return dst.Bytes(), nil
}
