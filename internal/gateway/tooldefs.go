package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/CaelixOrbit/gemini-tab2api/internal/storage"
)

const (
	maxCompactToolTurns = 16
	maxCompactToolChars = 196_000
)

type promptToolDefinition struct {
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	Parameters  any     `json:"parameters"`
}

func (p *toolProtocol) promptDefinitions(previous storage.ToolRefresh, newChars int) ([]byte, storage.ToolRefresh, error) {
	definitions := make([]promptToolDefinition, len(p.functions))
	for i, fn := range p.functions {
		var parameters any
		decoder := json.NewDecoder(bytes.NewReader(fn.Parameters))
		decoder.UseNumber()
		if err := decoder.Decode(&parameters); err != nil {
			return nil, storage.ToolRefresh{}, err
		}
		definitions[i] = promptToolDefinition{Name: fn.Name, Description: &fn.Description, Parameters: parameters}
	}
	canonical, err := json.Marshal(definitions)
	if err != nil {
		return nil, storage.ToolRefresh{}, err
	}
	digest := sha256.Sum256(canonical)
	next := storage.ToolRefresh{Fingerprint: hex.EncodeToString(digest[:])}
	if previous.Fingerprint != next.Fingerprint || previous.CompactTurns < 0 || previous.CompactTurns >= maxCompactToolTurns ||
		previous.Chars < 0 || newChars > maxCompactToolChars-previous.Chars {
		full, err := json.Marshal(p.functions)
		return full, next, err
	}
	for i := range definitions {
		definitions[i].Description = nil
		stripSchemaDescriptions(definitions[i].Parameters)
	}
	next.CompactTurns = previous.CompactTurns + 1
	next.Chars = previous.Chars + newChars
	compact, err := json.Marshal(definitions)
	return compact, next, err
}

func stripSchemaDescriptions(value any) {
	schema, ok := value.(map[string]any)
	if !ok {
		return
	}
	delete(schema, "description")
	for keyword, value := range schema {
		switch keyword {
		case "additionalProperties", "propertyNames", "not", "if", "then", "else", "contains",
			"unevaluatedProperties", "unevaluatedItems", "additionalItems", "contentSchema":
			stripSchemaDescriptions(value)
		case "allOf", "anyOf", "oneOf", "prefixItems", "items":
			if children, ok := value.([]any); ok {
				for _, child := range children {
					stripSchemaDescriptions(child)
				}
			} else if keyword == "items" {
				stripSchemaDescriptions(value)
			}
		case "properties", "patternProperties", "$defs", "definitions", "dependentSchemas", "dependencies":
			if children, ok := value.(map[string]any); ok {
				for _, child := range children {
					stripSchemaDescriptions(child)
				}
			}
		}
	}
}
