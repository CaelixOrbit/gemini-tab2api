package gateway

import (
	"regexp"
	"strings"
)

var (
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
