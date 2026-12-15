package gateway

import (
	"encoding/json"
	"regexp"
)

const (
	resumeCapability = "resumeConversations"
	geminiAppURL     = "https://gemini.google.com/app"
)

var geminiConversationURL = regexp.MustCompile(`^https://gemini\.google\.com/app/[A-Za-z0-9_-]+$`)

type extensionHello struct {
	Type         string   `json:"type"`
	Protocol     int      `json:"protocol"`
	Env          string   `json:"env"`
	InstanceID   string   `json:"instanceId"`
	PairingKey   string   `json:"pairingKey"`
	Capabilities []string `json:"capabilities"`
}

type prepareTask struct {
	Type            string `json:"type"`
	RequestID       string `json:"requestId"`
	ConversationURL string `json:"conversationUrl,omitempty"`
}

type chatTask struct {
	CaptureFailures bool         `json:"captureFailures"`
	Type            string       `json:"type"`
	RequestID       string       `json:"requestId"`
	Model           string       `json:"model"`
	ReasoningEffort string       `json:"reasoningEffort"`
	Stream          bool         `json:"stream"`
	Prompt          string       `json:"prompt"`
	Attachments     []attachment `json:"attachments,omitempty"`
	ConversationURL string       `json:"conversationUrl"`
}

type quotaStatus struct {
	Reached *bool `json:"reached"`
	ResetAt int64 `json:"resetAt"`
}

type extensionMessage struct {
	Timing          json.RawMessage `json:"timing"`
	StreamID        uint64          `json:"streamId"`
	Transport       string          `json:"transport"`
	Kind            string          `json:"kind"`
	Data            string          `json:"data"`
	Recycle         string          `json:"recycle"`
	Network         json.RawMessage `json:"network"`
	Type            string          `json:"type"`
	Nonce           *uint64         `json:"nonce"`
	Access          string          `json:"access"`
	Quota           *quotaStatus    `json:"quota"`
	AvailableModels []string        `json:"availableModels"`
	RequestID       string          `json:"requestId"`
	ConversationURL string          `json:"conversationUrl"`
	Stage           string          `json:"stage"`
	Visibility      string          `json:"visibility"`
	Focused         *bool           `json:"focused"`
	Channel         string          `json:"channel"`
	Delta           string          `json:"delta"`
	Code            string          `json:"code"`
	Message         string          `json:"message"`
	HTTPStatus      int             `json:"httpStatus"`
	RetryAfterSec   int             `json:"retryAfterSec"`
}
