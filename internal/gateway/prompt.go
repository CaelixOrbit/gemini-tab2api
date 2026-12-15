package gateway

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/CaelixOrbit/gemini-tab2api/internal/storage"
)

type preparedPrompt struct {
	text         string
	tools        *toolProtocol
	toolTagID    string
	toolTags     toolBlockTags
	attachments  []attachment
	logicalChars int
	toolRefresh  storage.ToolRefresh
}

type historyMessage struct {
	role      string
	callID    string
	text      string
	toolOnly  bool
	toolCalls []toolCall
}

type chatHistory struct {
	messages      []historyMessage
	messageCount  int
	lastAssistant int
	newChars      int
	prefixHash    string
	digest        hash.Hash
	previousIDs   []string
	tools         *toolProtocol
	attachments   []attachment
}

func (req *chatRequest) history() (chatHistory, *apiError) {
	var messages []chatMessage
	if json.Unmarshal(req.Messages, &messages) != nil || len(messages) == 0 {
		return chatHistory{}, invalidMessages
	}
	lastAssistant := -1
	for i, msg := range messages {
		if msg.Role == "assistant" {
			lastAssistant = i
		}
	}
	history := chatHistory{
		messages:      make([]historyMessage, len(messages)),
		messageCount:  len(messages),
		lastAssistant: lastAssistant,
		digest:        sha256.New(),
	}
	encoder := json.NewEncoder(history.digest)
	hasToolResults := false
	for i, msg := range messages {
		switch msg.Role {
		case "system", "developer", "user", "assistant", "tool":
		default:
			return chatHistory{}, invalidMessages
		}
		if len(msg.ToolCalls) > 0 && msg.Role != "assistant" {
			return chatHistory{}, invalidMessages
		}
		if msg.Role == "tool" {
			if msg.ToolCallID == "" {
				return chatHistory{}, invalidMessages
			}
			hasToolResults = hasToolResults || i > lastAssistant
		}
		toolOnly := len(msg.ToolCalls) > 0 && (len(msg.Content) == 0 || string(msg.Content) == "null")
		var text string
		if !toolOnly {
			var latest *[]attachment
			if i > lastAssistant && msg.Role == "user" {
				latest = &history.attachments
			}
			var chars *int
			if lastAssistant >= 0 && i > lastAssistant {
				chars = &history.newChars
			}
			var fault *apiError
			text, fault = msg.text(latest, chars)
			if fault != nil {
				return chatHistory{}, fault
			}
			if msg.Content[0] == '"' {
				msg.Content, _ = json.Marshal(text)
			}
		}
		if len(msg.ToolCalls) > 0 && !validToolHistory(msg.ToolCalls) {
			return chatHistory{}, invalidMessages
		}
		history.messages[i] = historyMessage{
			role:      msg.Role,
			callID:    msg.ToolCallID,
			text:      text,
			toolOnly:  toolOnly,
			toolCalls: msg.ToolCalls,
		}
		if err := encoder.Encode(msg); err != nil {
			return chatHistory{}, invalidMessages
		}
		if i == lastAssistant && i+1 < len(messages) {
			history.prefixHash = hex.EncodeToString(history.digest.Sum(nil))
		}
	}
	if history.prefixHash != "" && hasToolResults {
		for _, call := range messages[lastAssistant].ToolCalls {
			history.previousIDs = append(history.previousIDs, call.ID)
		}
	}
	tools, fault := req.toolProtocol()
	if fault != nil {
		return chatHistory{}, fault
	}
	history.tools = tools
	return history, nil
}

func (h chatHistory) replyHash(reply chatOutput) (string, error) {
	content, _ := json.Marshal(reply.Content)
	message := chatMessage{Role: reply.Role, Content: content, ToolCalls: reply.ToolCalls}
	if err := json.NewEncoder(h.digest).Encode(message); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.digest.Sum(nil)), nil
}

func (h chatHistory) renderMessages(start int, tags toolBlockTags) (string, bool) {
	var prompt strings.Builder
	prompt.WriteString("<messages>")
	for i := start; i < len(h.messages); i++ {
		msg := h.messages[i]
		if i > start {
			prompt.WriteByte('\n')
		}
		prompt.WriteString(`<message role="` + xmlAttribute(msg.role) + `"`)
		if msg.role == "tool" {
			prompt.WriteString(` call_id="` + xmlAttribute(msg.callID) + `"`)
		}
		prompt.WriteByte('>')
		if !msg.toolOnly {
			prompt.WriteString(xmlCdata(msg.text))
		}
		if len(msg.toolCalls) > 0 && !writeToolHistory(&prompt, msg.toolCalls, tags) {
			return "", false
		}
		prompt.WriteString("</message>")
	}
	prompt.WriteString("</messages>")
	return prompt.String(), true
}

func (h chatHistory) prompt(resume bool, requestID string, previous storage.ToolRefresh, existingTagID string) (preparedPrompt, *apiError) {
	var functions, rules, toolTagID string
	var tags toolBlockTags
	var refresh storage.ToolRefresh
	if h.tools != nil {
		definitions, next, err := h.tools.promptDefinitions(previous, h.newChars)
		if err != nil {
			return preparedPrompt{}, invalidTools
		}
		refresh = next
		functions = "\n\n<functions>" + xmlCdata(string(definitions)) + "</functions>"
		if !resume {
			existingTagID = ""
		}
		toolTagID, tags = turnToolBlockTags(requestID, existingTagID)
		rules = "\n\n" + h.tools.instructions(tags)
	}
	start := 0
	if resume {
		start = h.lastAssistant + 1
	}
	contextText, ok := h.renderMessages(start, tags)
	if !ok {
		return preparedPrompt{}, invalidMessages
	}
	if resume && len(h.previousIDs) > 0 {
		ids, _ := json.Marshal(h.previousIDs)
		contextText += "\n\nThe preceding reply's tool-call IDs in order are " + string(ids) + ". Match the new tool results by call_id."
	}
	contextText += functions
	ruleChars := utf8.RuneCountInString(rules)
	prepared := preparedPrompt{
		tools: h.tools, toolTagID: toolTagID, toolTags: tags, attachments: h.attachments, toolRefresh: refresh,
		logicalChars: utf8.RuneCountInString(contextText) + ruleChars,
	}
	if prepared.logicalChars <= maxInlinePromptChars {
		prepared.text = contextText + rules
		return prepared, nil
	}
	if len(h.attachments) >= maxAttachments {
		message := fmt.Sprintf("长文本转文件需要保留一个附件槽位，最多支持 %d 个用户附件。", maxAttachments-1)
		return preparedPrompt{}, newAPIError(http.StatusBadRequest, "invalid_attachment", message)
	}

	contents := []byte(contextText)
	hash := sha256.Sum256(contents)
	names := make(attachmentNames, len(h.attachments)+1)
	for _, item := range h.attachments {
		names[strings.ToLower(item.Filename)] = 2
	}
	filename := names.unique(fmt.Sprintf("gt2a_context_m%d_%x.txt", h.messageCount, hash[:3]))
	prepared.attachments = append(h.attachments, attachment{
		Filename: filename, MIMEType: "text/plain", Base64: base64.StdEncoding.EncodeToString(contents),
	})
	intro := fmt.Sprintf("The conversation history and available <functions> are provided in the attached file `%s`. Read it carefully and respond to the latest turn.", filename)
	if h.tools != nil && utf8.RuneCountInString(intro)+utf8.RuneCountInString(functions)+ruleChars <= maxInlinePromptChars {
		intro += functions
	}
	prepared.text = intro + rules
	return prepared, nil
}

func (msg chatMessage) text(attachments *[]attachment, chars *int) (string, *apiError) {
	if len(msg.Content) == 0 {
		return "", invalidMessages
	}
	switch msg.Content[0] {
	case '"':
		var text string
		if json.Unmarshal(msg.Content, &text) == nil {
			if chars != nil {
				*chars += utf8.RuneCountInString(text)
			}
			return text, nil
		}
	case '[':
		var parts []contentPart
		if json.Unmarshal(msg.Content, &parts) != nil {
			return "", invalidMessages
		}
		text := make([]string, 0, len(parts))
		var placeholders []string
		names := make(attachmentNames)
		if attachments != nil {
			for _, item := range *attachments {
				names[strings.ToLower(item.Filename)] = 2
			}
		}
		for _, part := range parts {
			switch part.Type {
			case "text":
				if part.Text == nil {
					return "", invalidMessages
				}
				text = append(text, *part.Text)
				if chars != nil {
					*chars += utf8.RuneCountInString(*part.Text)
				}
			case "image_url", "file", "input_file":
				if attachments != nil && len(*attachments) >= maxAttachments {
					return "", tooManyAttachments
				}
				item, fault := part.attachment(attachments != nil)
				if fault != nil {
					return "", fault
				}
				item.Filename = names.unique(item.Filename)
				if attachments == nil {
					placeholders = append(placeholders, "[attachment: "+item.Filename+"]")
				} else {
					*attachments = append(*attachments, item)
				}
			default:
				return "", newAPIError(http.StatusBadRequest, "invalid_attachment", "Only text, image_url, file and input_file content parts are supported.")
			}
		}
		return strings.Join(append(text, placeholders...), "\n"), nil
	}
	return "", invalidMessages
}
