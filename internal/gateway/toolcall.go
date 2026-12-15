package gateway

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

const (
	toolBlockName         = "gt2a_tool_calls"
	historyToolBlockOpen  = "<" + toolBlockName + ">"
	historyToolBlockClose = "</" + toolBlockName + ">"
	cdataOpen             = "<![CDATA["
	cdataClose            = "]]>"
	cdataSplit            = "]]]]><![CDATA[>"
	toolArgClose          = cdataClose + "</arg>"
)

type toolBlockTags struct {
	open, close string
}

func turnToolBlockTags(requestID, toolTagID string) (string, toolBlockTags) {
	if toolTagID == "" {
		toolTagID, _, _ = strings.Cut(requestID, "-")
	}
	name := toolBlockName + "_" + toolTagID
	return toolTagID, toolBlockTags{open: "<" + name + ">", close: "</" + name + ">"}
}

var (
	invalidTools      = newAPIError(http.StatusBadRequest, "invalid_tools", "Provide function tools with valid, unique names and JSON parameters.")
	invalidToolChoice = newAPIError(http.StatusBadRequest, "invalid_tool_choice", "tool_choice must be none, auto, required with tools, or a function from the tools list.")
	toolCallRequired  = newAPIError(http.StatusBadGateway, "tool_call_required", "Gemini did not return a tool call as required by tool_choice.")
	functionName      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	attributeEscaper  = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
)

type toolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type toolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function toolCallFunction `json:"function"`
}

type toolCallFunction struct {
	Name      string  `json:"name"`
	Arguments *string `json:"arguments"`
}

type toolProtocol struct {
	functions []toolDefinition
	allowed   map[string]int
	required  bool
	parallel  bool
	specific  string
}

func (req *chatRequest) toolProtocol() (*toolProtocol, *apiError) {
	var tools []struct {
		Type     string         `json:"type"`
		Function toolDefinition `json:"function"`
	}
	if len(req.Tools) > 0 && json.Unmarshal(req.Tools, &tools) != nil {
		return nil, invalidTools
	}
	p := &toolProtocol{
		functions: make([]toolDefinition, 0, len(tools)),
		allowed:   make(map[string]int, len(tools)),
		parallel:  req.ParallelToolCalls == nil || *req.ParallelToolCalls,
	}
	for _, tool := range tools {
		fn := tool.Function
		if _, exists := p.allowed[fn.Name]; exists || tool.Type != "function" || !functionName.MatchString(fn.Name) {
			return nil, invalidTools
		}
		if fn.Parameters == nil {
			fn.Parameters = json.RawMessage(`{}`)
		}
		p.allowed[fn.Name] = len(p.functions)
		p.functions = append(p.functions, fn)
	}

	choice := "none"
	if len(p.functions) > 0 {
		choice = "auto"
	}
	if len(req.ToolChoice) > 0 && json.Unmarshal(req.ToolChoice, &choice) != nil {
		choice = ""
	}
	switch choice {
	case "none":
		return nil, nil
	case "auto":
	case "required":
		if len(p.functions) == 0 {
			return nil, invalidToolChoice
		}
		p.required = true
	default:
		var selection struct {
			Type     string `json:"type"`
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}
		if json.Unmarshal(req.ToolChoice, &selection) != nil || selection.Type != "function" {
			return nil, invalidToolChoice
		}
		name := selection.Function.Name
		index, ok := p.allowed[name]
		if !ok {
			return nil, invalidToolChoice
		}
		p.functions = []toolDefinition{p.functions[index]}
		p.allowed = map[string]int{name: 0}
		p.required, p.parallel, p.specific = true, false, name
	}
	if len(p.functions) == 0 {
		return nil, nil
	}
	return p, nil
}

func (p *toolProtocol) instructions(tags toolBlockTags) string {
	const openFence, closeFence = "```xml", "```"
	rules := "Make zero or more function calls in this turn."
	switch {
	case p.required && !p.parallel:
		rules = "Make exactly one function call in this turn."
	case p.required:
		rules = "Make one or more function calls in this turn."
	case !p.parallel:
		rules = "Make zero or one function call in this turn."
	}
	if p.specific != "" {
		rules += ` Call only "` + p.specific + `".`
	}
	if !p.parallel {
		rules += " Use at most one <call>."
	}
	return rules + `
Emit tool calls only in the visible reply, never in thinking or reasoning content. Use only function and parameter names declared in <functions>. Do not execute the tools or invent results.
When calling tools, output one block with one <call> per invocation. Use the exact tags ` + tags.open + ` and ` + tags.close + `, each on its own line starting at the beginning of the line. Do not invent a different tag or add call IDs. Wrap the entire tool call block, including both outer tags, in one Markdown code fence. Put ` + openFence + ` on its own line immediately before the opening tag and ` + closeFence + ` on its own line immediately after the closing tag. Keep ordinary prose outside the fence. If no call is needed and calls are optional, reply normally without a block.
Use one <arg> per argument. Set type to exactly "string" or "json"; no other type values are allowed. For type="string", put the raw string in CDATA: preserve real newlines, quotes and backslashes without JSON escaping. For type="json", put a valid JSON value in CDATA. Replace literal ]]> with ]]]]><![CDATA[> and use XML entities for special characters in parameter names.
Keep URLs in URL arguments and command lines as plain URLs. Do not convert them to Markdown links. Preserve intentional Markdown in content such as document text.

Example:
` + openFence + `
` + tags.open + `
<call name="FUNCTION_NAME">
<arg name="STRING_PARAMETER" type="string"><![CDATA[first line
second line]]></arg>
<arg name="JSON_PARAMETER" type="json"><![CDATA[{"enabled":true,"items":[1,2]}]]></arg>
</call>
` + tags.close + "\n" + closeFence
}

func xmlAttribute(value string) string {
	return attributeEscaper.Replace(value)
}

func xmlCdata(value string) string {
	return cdataOpen + strings.ReplaceAll(value, cdataClose, cdataSplit) + cdataClose
}

func validToolHistory(calls []toolCall) bool {
	for _, call := range calls {
		fn := call.Function
		if call.Type != "function" || fn.Name == "" || fn.Arguments == nil {
			return false
		}
		if _, ok := historyArguments(*fn.Arguments); !ok {
			return false
		}
	}
	return true
}

func writeToolHistory(prompt *strings.Builder, calls []toolCall, tags toolBlockTags) bool {
	openTag, closeTag := tags.open, tags.close
	if openTag == "" {
		openTag, closeTag = historyToolBlockOpen, historyToolBlockClose
	}
	prompt.WriteString(openTag)
	for _, call := range calls {
		fn := call.Function
		if call.Type != "function" || fn.Name == "" || fn.Arguments == nil {
			return false
		}
		args, ok := historyArguments(*fn.Arguments)
		if !ok {
			return false
		}
		prompt.WriteString(`<call name="` + xmlAttribute(fn.Name) + `">`)
		for _, name := range slices.Sorted(maps.Keys(args)) {
			value, typ := string(args[name]), "json"
			if len(value) > 0 && value[0] == '"' {
				_ = json.Unmarshal(args[name], &value)
				typ = "string"
			}
			prompt.WriteString(`<arg name="` + xmlAttribute(name) + `" type="` + typ + `">` + xmlCdata(value) + `</arg>`)
		}
		prompt.WriteString("</call>")
	}
	prompt.WriteString(closeTag)
	return true
}

func historyArguments(arguments string) (map[string]json.RawMessage, bool) {
	if arguments == "" {
		return nil, true
	}
	dec := json.NewDecoder(strings.NewReader(arguments))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil, false
	}
	args := make(map[string]json.RawMessage)
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return nil, false
		}
		if _, dup := args[key]; dup {
			return nil, false
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil, false
		}
		args[key] = value
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') {
		return nil, false
	}
	_, err := dec.Token()
	return args, err == io.EOF
}
