package gateway

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

var (
	callTag = regexp.MustCompile(`^<call\s+name\s*=\s*"([^"<]*)"\s*>`)
	argTag  = regexp.MustCompile(`^<arg\s+name\s*=\s*"([^"<]*)"(?:\s+type\s*=\s*"([^"<]*)")?\s*>`)
)

func invalidToolCall(message string) *apiError {
	return newAPIError(http.StatusBadGateway, "invalid_tool_call", message).withDiagnostic(message)
}

func decodeXMLAttribute(value string) (string, bool) {
	var decoded strings.Builder
	for {
		text, rest, found := strings.Cut(value, "&")
		if !found && decoded.Len() == 0 {
			return text, true
		}
		decoded.WriteString(text)
		if !found {
			return decoded.String(), true
		}
		entity, tail, found := strings.Cut(rest, ";")
		if !found {
			return "", false
		}
		switch entity {
		case "amp":
			decoded.WriteByte('&')
		case "lt":
			decoded.WriteByte('<')
		case "gt":
			decoded.WriteByte('>')
		case "quot":
			decoded.WriteByte('"')
		case "apos":
			decoded.WriteByte('\'')
		default:
			return "", false
		}
		value = tail
	}
}

func parseToolBlock(body string, p *toolProtocol) ([]toolCall, *apiError) {
	body = strings.TrimSpace(body)
	if header := fenceTag.FindStringSubmatch(body); header != nil {
		body = body[len(header[0]):]
		lastLine := strings.LastIndexByte(body, '\n') + 1
		closer := strings.TrimSpace(body[lastLine:])
		if len(closer) < len(header[1]) || strings.Trim(closer, header[1][:1]) != "" {
			return nil, invalidToolCall("The tool call block has an unclosed inner Markdown fence.")
		}
		body = strings.TrimSpace(body[:lastLine])
	}
	var calls []toolCall
	for body != "" {
		call := callTag.FindStringSubmatch(body)
		if call == nil {
			return nil, invalidToolCall("Expected a <call name=\"...\"> tag in the tool call block.")
		}
		name, ok := decodeXMLAttribute(call[1])
		if !ok {
			return nil, invalidToolCall("A tool name has an invalid XML entity.")
		}
		if _, ok := p.allowed[name]; !ok {
			return nil, invalidToolCall("Gemini called a function that is not allowed in this turn.")
		}
		if !p.parallel && len(calls) > 0 {
			return nil, invalidToolCall("This turn allows at most one tool call.")
		}
		body = strings.TrimSpace(body[len(call[0]):])
		args := make(map[string]json.RawMessage)
		for !strings.HasPrefix(body, "</call>") {
			arg := argTag.FindStringSubmatch(body)
			if arg == nil {
				return nil, invalidToolCall("Expected an <arg name=\"...\"> tag (optionally with a type attribute) or a </call> closing tag.")
			}
			key, ok := decodeXMLAttribute(arg[1])
			if !ok {
				return nil, invalidToolCall("A tool argument name has an invalid XML entity.")
			}
			if _, dup := args[key]; dup {
				return nil, invalidToolCall("A tool call contains a duplicate argument name.")
			}
			cdata, ok := strings.CutPrefix(strings.TrimSpace(body[len(arg[0]):]), cdataOpen)
			if !ok {
				return nil, invalidToolCall("Tool arguments must start with <![CDATA[.")
			}
			value, rest, ok := strings.Cut(cdata, toolArgClose)
			if !ok {
				return nil, invalidToolCall("A tool argument is missing the ]]></arg> closing boundary.")
			}
			value = strings.ReplaceAll(value, cdataSplit, cdataClose)
			typ := strings.ToLower(strings.TrimSpace(arg[2]))
			switch typ {
			case "", "string", "text":
				args[key], _ = json.Marshal(value)
			default:
				var decoded any
				if err := json.Unmarshal([]byte(value), &decoded); err != nil {
					return nil, invalidToolCall("A tool argument contains invalid JSON.")
				}
				args[key], _ = json.Marshal(decoded)
			}
			body = strings.TrimSpace(rest)
		}
		body = strings.TrimSpace(body[len("</call>"):])
		encoded, err := json.Marshal(args)
		if err != nil {
			return nil, invalidToolCall("Could not encode tool arguments as JSON.")
		}
		arguments := string(encoded)
		calls = append(calls, toolCall{
			ID: "call_" + strings.ReplaceAll(uuidV4(), "-", ""), Type: "function",
			Function: toolCallFunction{Name: name, Arguments: &arguments},
		})
	}
	if len(calls) == 0 {
		return nil, invalidToolCall("The tool call block must not be empty.")
	}
	return calls, nil
}
