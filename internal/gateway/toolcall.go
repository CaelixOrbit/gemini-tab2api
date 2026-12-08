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

func turnToolBlockTags(requestID string) toolBlockTags {
	shortID, _, _ := strings.Cut(requestID, "-")
	name := toolBlockName + "_" + shortID
	return toolBlockTags{open: "<" + name + ">", close: "</" + name + ">"}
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
When calling tools, output one block with one <call> per invocation. You may write normal text before the block. Use the exact tags ` + tags.open + ` and ` + tags.close + `, each on its own line starting at the beginning of the line. Do not use the fixed history tags, invent a different tag, or add call IDs or Markdown fences. If no call is needed and calls are optional, reply normally without a block.
Use one <arg> per argument. Set type to exactly "string" or "json"; no other type values are allowed. For type="string", put the raw string in CDATA: preserve real newlines, quotes and backslashes without JSON escaping. For type="json", put a valid JSON value in CDATA. Replace literal ]]> with ]]]]><![CDATA[> and use XML entities for special characters in parameter names.

Example:
` + tags.open + `
<call name="FUNCTION_NAME">
<arg name="STRING_PARAMETER" type="string"><![CDATA[first line
second line]]></arg>
<arg name="JSON_PARAMETER" type="json"><![CDATA[{"enabled":true,"items":[1,2]}]]></arg>
</call>
` + tags.close
}

func xmlAttribute(value string) string {
	return attributeEscaper.Replace(value)
}

func xmlCdata(value string) string {
	return cdataOpen + strings.ReplaceAll(value, cdataClose, cdataSplit) + cdataClose
}

func writeToolHistory(prompt *strings.Builder, calls []toolCall) bool {
	prompt.WriteString(historyToolBlockOpen)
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
	prompt.WriteString(historyToolBlockClose)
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

var (
	callTag     = regexp.MustCompile(`^<call\s+name\s*=\s*"([^"<]*)"\s*>`)
	argTag      = regexp.MustCompile(`^<arg\s+name\s*=\s*"([^"<]*)"(?:\s+type\s*=\s*"([^"<]*)")?\s*>`)
	fenceTag    = regexp.MustCompile("^(`{3,}|~{3,})[ \t]*(?:xml|text)?[ \t]*\r?\n")
	outerFences = func() map[string]string {
		fences := make(map[string]string)
		for _, fence := range []string{"```", "~~~~~~~~"} {
			for _, language := range []string{"", "xml", "text"} {
				for _, newline := range []string{"\n", "\r\n"} {
					fences[fence+language+newline] = fence
				}
			}
		}
		return fences
	}()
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

type toolCallParser struct {
	protocol *toolProtocol
	tags     toolBlockTags
	pending  string
	midLine  bool
	calls    []toolCall

	block       *strings.Builder
	blockOffset int
	inCdata     bool

	outerFence string
	fenceLine  bool
	fenceWidth int
	fenceSpace bool
}

func (p *toolCallParser) push(delta string) (string, *apiError) {
	text := p.pending + delta
	p.pending = ""
	var plain string
	for {
		if p.block != nil {
			var fault *apiError
			text, fault = p.readBlock(text)
			if fault != nil || p.block != nil {
				return plain, fault
			}
		}
		if p.outerFence != "" {
			var fault *apiError
			text, fault = p.readClosingFence(text)
			if fault != nil || p.outerFence != "" {
				return plain, fault
			}
		}

		start, end := p.findTagAtLineStart(text, p.tags.open), p.findTagAtLineStart(text, p.tags.close)
		if end >= 0 && (start < 0 || end < start) {
			return plain + text[:end], invalidToolCall("The tool call block has an unexpected closing tag.")
		}
		if start < 0 {
			return plain + p.safeText(text), nil
		}
		cut, fence := start, ""
		for header, marker := range outerFences {
			i := start - len(header)
			if i >= 0 && p.lineStart(text, i) && text[i:start] == header {
				cut, fence = i, marker
				break
			}
		}
		plain += text[:cut]
		if len(p.calls) > 0 {
			return plain, invalidToolCall("Only one tool call block is allowed per turn.")
		}
		p.block = new(strings.Builder)
		p.outerFence = fence
		text = text[start+len(p.tags.open):]
	}
}

func (p *toolCallParser) findTagAtLineStart(text, tag string) int {
	if p.lineStart(text, 0) && strings.HasPrefix(text, tag) {
		return 0
	}
	if i := strings.Index(text, "\n"+tag); i >= 0 {
		return i + 1
	}
	return -1
}

func (p *toolCallParser) lineStart(text string, i int) bool {
	if i == 0 {
		return !p.midLine
	}
	return text[i-1] == '\n'
}

func (p *toolCallParser) safeText(text string) string {
	safe := len(text)
	if i := strings.LastIndexByte(text, '<'); i >= 0 && p.lineStart(text, i) &&
		(strings.HasPrefix(p.tags.open, text[i:]) || strings.HasPrefix(p.tags.close, text[i:])) {
		safe = i
	}
	lastBreak := strings.LastIndexByte(text, '\n')
	lastLine, previousLine := lastBreak+1, -1
	if lastBreak >= 0 {
		previousLine = strings.LastIndexByte(text[:lastBreak], '\n') + 1
	}
	for _, i := range [...]int{previousLine, lastLine} {
		if i < 0 || i >= safe || !p.lineStart(text, i) {
			continue
		}
		for header := range outerFences {
			if strings.HasPrefix(header+p.tags.open, text[i:]) {
				safe = i
				break
			}
		}
	}
	p.pending = strings.Clone(text[safe:])
	if safe > 0 {
		p.midLine = text[safe-1] != '\n'
	}
	return text[:safe]
}

func (p *toolCallParser) readBlock(text string) (string, *apiError) {
	p.block.WriteString(text)
	body := p.block.String()
	for p.blockOffset < len(body) {
		tail := body[p.blockOffset:]
		if p.inCdata {
			end := strings.Index(tail, toolArgClose)
			if end < 0 {
				p.blockOffset = max(p.blockOffset, len(body)-len(toolArgClose)+1)
				break
			}
			p.blockOffset += end + len(toolArgClose)
			p.inCdata = false
			continue
		}
		i := strings.IndexByte(tail, '<')
		if i < 0 {
			p.blockOffset = len(body)
			break
		}
		p.blockOffset += i
		tail = tail[i:]
		switch {
		case strings.HasPrefix(tail, cdataOpen):
			p.blockOffset += len(cdataOpen)
			p.inCdata = true
		case strings.HasPrefix(tail, p.tags.close):
			calls, fault := parseToolBlock(body[:p.blockOffset], p.protocol)
			p.calls, p.block = calls, nil
			p.midLine = false
			return tail[len(p.tags.close):], fault
		case strings.HasPrefix(tail, p.tags.open):
			return "", invalidToolCall("Only one tool call block is allowed per turn.")
		case strings.HasPrefix(cdataOpen, tail), strings.HasPrefix(p.tags.close, tail), strings.HasPrefix(p.tags.open, tail):
			return "", nil
		default:
			p.blockOffset++
		}
	}
	return "", nil
}

func (p *toolCallParser) readClosingFence(text string) (string, *apiError) {
	for i := 0; i < len(text); i++ {
		switch ch := text[i]; {
		case ch == '\n':
			if p.fenceWidth == 0 {
				p.fenceLine = true
				continue
			}
			if p.fenceWidth >= len(p.outerFence) {
				p.outerFence, p.midLine = "", false
				return text[i+1:], nil
			}
		case ch == ' ' || ch == '\t' || ch == '\r':
			p.fenceSpace = p.fenceWidth > 0
			continue
		case p.fenceLine && !p.fenceSpace && ch == p.outerFence[0]:
			p.fenceWidth++
			continue
		}
		return "", invalidToolCall("The tool call block has an unclosed outer Markdown fence.")
	}
	return "", nil
}

func (p *toolCallParser) finish() (string, *apiError) {
	switch {
	case p.inCdata:
		return "", invalidToolCall("A tool argument is missing the ]]></arg> closing boundary.")
	case p.block != nil:
		return "", invalidToolCall("The tool call block is missing its closing tag.")
	case p.outerFence != "" && p.fenceWidth < len(p.outerFence):
		return "", invalidToolCall("The tool call block has an unclosed outer Markdown fence.")
	case p.protocol.required && len(p.calls) == 0:
		return "", toolCallRequired
	}
	return p.pending, nil
}
