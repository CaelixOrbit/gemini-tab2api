package gateway

import (
	"encoding/base64"
	"encoding/json"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode"
)

const (
	maxAttachments = 10
	binaryMIME     = "application/octet-stream"
)

var (
	invalidAttachmentData    = newAPIError(http.StatusBadRequest, "invalid_attachment", "附件数据无效；附件 URL 仅支持 Base64 Data URL。")
	invalidAttachmentName    = newAPIError(http.StatusBadRequest, "invalid_attachment", "附件文件名无效。")
	unsupportedAttachmentID  = newAPIError(http.StatusBadRequest, "invalid_attachment", "不支持 file_id；附件 URL 仅支持 Base64 Data URL。")
	unsupportedAttachmentURL = newAPIError(http.StatusBadRequest, "unsupported_attachment_url", "不支持外部附件 URL；仅支持 Base64 Data URL。")
	tooManyAttachments       = newAPIError(http.StatusBadRequest, "invalid_attachment", "每轮最多支持 10 个附件。")
)

type attachment struct {
	Filename string `json:"filename"`
	MIMEType string `json:"mime_type"`
	Base64   string `json:"base64"`
}

type fileContent struct {
	Filename  *string         `json:"filename"`
	FileData  string          `json:"file_data"`
	MIMEType  string          `json:"mime_type"`
	MediaType string          `json:"media_type"`
	FileID    json.RawMessage `json:"file_id"`
	URL       string          `json:"url"`
	FileURL   string          `json:"file_url"`
}

type contentPart struct {
	Type     string  `json:"type"`
	Text     *string `json:"text"`
	ImageURL struct {
		URL    string          `json:"url"`
		FileID json.RawMessage `json:"file_id"`
	} `json:"image_url"`
	File *fileContent `json:"file"`
	fileContent
}

func present(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

func (part contentPart) attachment(upload bool) (attachment, *apiError) {
	file := part.fileContent
	if part.File != nil {
		file = *part.File
	}
	if present(part.FileID) || present(file.FileID) || present(part.ImageURL.FileID) {
		return attachment{}, unsupportedAttachmentID
	}
	if part.URL != "" || part.FileURL != "" || file.URL != "" || file.FileURL != "" {
		return attachment{}, unsupportedAttachmentURL
	}

	var name string
	image := part.Type == "image_url"
	data := file.FileData
	if image {
		data = part.ImageURL.URL
	} else if file.Filename != nil {
		name = *file.Filename
		name = strings.TrimSpace(name[strings.LastIndexAny(name, `/\`)+1:])
		if name == "" || name == "." || name == ".." {
			return attachment{}, invalidAttachmentName
		}
	}

	data = strings.TrimSpace(data)
	var mimeType string
	if len(data) >= 5 && strings.EqualFold(data[:5], "data:") {
		header, payload, ok := strings.Cut(data[5:], ",")
		const marker = ";base64"
		if !ok || len(header) < len(marker) || !strings.EqualFold(header[len(header)-len(marker):], marker) {
			return attachment{}, invalidAttachmentData
		}
		mimeType = normalizeAttachmentMIME(header[:len(header)-len(marker)])
		data = payload
	} else {
		if image || strings.Contains(data, "://") {
			return attachment{}, unsupportedAttachmentURL
		}
		mimeType = normalizeAttachmentMIME(file.MIMEType)
		if mimeType == "" {
			mimeType = normalizeAttachmentMIME(file.MediaType)
		}
		if mimeType == "" && name != "" {
			mimeType = normalizeAttachmentMIME(mime.TypeByExtension(path.Ext(name)))
		}
	}

	data = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, data)
	bytes, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(bytes) == 0 {
		return attachment{}, invalidAttachmentData
	}
	if mimeType == "" {
		mimeType = binaryMIME
	}
	if name == "" {
		name = defaultAttachmentName(mimeType, image)
	}
	result := attachment{Filename: name, MIMEType: mimeType}
	if upload {
		result.Base64 = base64.StdEncoding.EncodeToString(bytes)
	}
	return result, nil
}

func normalizeAttachmentMIME(value string) string {
	media, _, _ := strings.Cut(value, ";")
	media = strings.ToLower(strings.TrimSpace(media))
	if media == "image/jpg" {
		return "image/jpeg"
	}
	return media
}

func defaultAttachmentName(mimeType string, image bool) string {
	ext := ".bin"
	switch mimeType {
	case "image/png":
		ext = ".png"
	case "image/jpeg":
		ext = ".jpg"
	case "image/webp":
		ext = ".webp"
	case "image/gif":
		ext = ".gif"
	}
	if image {
		return "image" + ext
	}
	if ext != ".bin" {
		return "file" + ext
	}
	switch mimeType {
	case "application/pdf":
		ext = ".pdf"
	case "text/plain":
		ext = ".txt"
	case "application/json":
		ext = ".json"
	case binaryMIME:
	default:
		if extensions, _ := mime.ExtensionsByType(mimeType); len(extensions) != 0 {
			ext = extensions[0]
		}
	}
	return "file" + ext
}

type attachmentNames map[string]int

func (names attachmentNames) unique(filename string) string {
	key := strings.ToLower(filename)
	if names[key] == 0 {
		names[key] = 2
		return filename
	}
	ext := path.Ext(filename)
	stem := strings.TrimSuffix(filename, ext)
	for n := names[key]; ; n++ {
		candidate := stem + "-" + strconv.Itoa(n) + ext
		candidateKey := strings.ToLower(candidate)
		if names[candidateKey] == 0 {
			names[key], names[candidateKey] = n+1, 2
			return candidate
		}
	}
}
