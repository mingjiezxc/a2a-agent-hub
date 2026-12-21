package lark

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

// atTagRe matches the mention markup Lark embeds in text content:
// <at user_id="ou_xxx">Name</at>.
var atTagRe = regexp.MustCompile(`(?s)<at\b[^>]*>.*?</at>`)

// MessageEventType is the only event this package consumes in v0.1.
const MessageEventType = "im.message.receive_v1"

const (
	// ChatTypeP2P is a direct (single) chat.
	ChatTypeP2P = "p2p"
	// ChatTypeGroup is a group chat.
	ChatTypeGroup = "group"

	// SenderTypeUser is a human sender.
	SenderTypeUser = "user"
	// SenderTypeBot is a bot sender and must be ignored to avoid loops.
	SenderTypeBot = "bot"
	// SenderTypeApp is the other value Feishu uses for application senders.
	SenderTypeApp = "app"

	// MessageTypeText is a plain text message.
	MessageTypeText = "text"
	// MessageTypePost is a rich-text (post) message.
	MessageTypePost = "post"
)

// ParseEvent normalizes one im.message.receive_v1 event.
func ParseEvent(ev *larkim.P2MessageReceiveV1) (InboundMessage, error) {
	if ev == nil {
		return InboundMessage{}, fmt.Errorf("lark: nil event")
	}
	msg := InboundMessage{EventType: MessageEventType}
	if ev.EventV2Base != nil && ev.EventV2Base.Header != nil {
		h := ev.EventV2Base.Header
		msg.AppID = h.AppID
		msg.EventID = h.EventID
		if h.EventType != "" {
			msg.EventType = h.EventType
		}
		if h.CreateTime != "" {
			if ms, err := strconv.ParseInt(h.CreateTime, 10, 64); err == nil {
				msg.CreateTime = ms
			}
		}
	}
	data := ev.Event
	if data == nil {
		return InboundMessage{}, fmt.Errorf("lark: event has no payload")
	}
	if data.Sender != nil {
		msg.SenderType = deref(data.Sender.SenderType)
		if data.Sender.SenderId != nil {
			msg.SenderOpenID = deref(data.Sender.SenderId.OpenId)
			msg.SenderUnionID = deref(data.Sender.SenderId.UnionId)
			msg.SenderUserID = deref(data.Sender.SenderId.UserId)
		}
	}
	m := data.Message
	if m == nil {
		return InboundMessage{}, fmt.Errorf("lark: event has no message")
	}
	msg.MessageID = deref(m.MessageId)
	msg.ChatID = deref(m.ChatId)
	msg.ChatType = deref(m.ChatType)
	msg.ThreadID = deref(m.ThreadId)
	msg.MessageType = deref(m.MessageType)
	for _, mt := range m.Mentions {
		if mt == nil {
			continue
		}
		mention := Mention{
			Key:           deref(mt.Key),
			Name:          deref(mt.Name),
			MentionedType: deref(mt.MentionedType),
		}
		if mt.Id != nil {
			mention.OpenID = deref(mt.Id.OpenId)
		}
		msg.Mentions = append(msg.Mentions, mention)
	}
	msg.Text = extractMessageText(msg.MessageType, deref(m.Content))
	return msg, nil
}

// extractMessageText returns the plain text of a supported message. Text
// messages carry {"text": "..."}; rich-text post messages are flattened to
// text (links degrade to their href when no label is set, mentions become
// <at> markup so the mention helpers keep working). Unsupported types
// (image, file, ...) yield "".
func extractMessageText(messageType, content string) string {
	if content == "" {
		return ""
	}
	switch messageType {
	case MessageTypeText:
		var payload struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(content), &payload); err != nil {
			return ""
		}
		return payload.Text
	case MessageTypePost:
		return extractPostText(content)
	default:
		return ""
	}
}

// postElement is one inline node of a rich-text post paragraph.
type postElement struct {
	Tag      string `json:"tag"`
	Text     string `json:"text"`
	Href     string `json:"href"`
	UserID   string `json:"user_id"`
	UserName string `json:"user_name"`
}

// postDocument is one locale body of a rich-text post. content_v2 is the
// newer field; older payloads only carry content.
type postDocument struct {
	Title     string          `json:"title"`
	Content   [][]postElement `json:"content"`
	ContentV2 [][]postElement `json:"content_v2"`
}

// extractPostText flattens a Feishu rich-text post body. The payload is either
// a single document ({title, content, content_v2}) or a locale map
// ({zh_cn: {...}, en_us: {...}}); the first non-empty rendering wins, with
// zh_cn / en_us preferred when both locales are present.
func extractPostText(content string) string {
	var doc postDocument
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		return ""
	}
	if text := renderPostDocument(doc); text != "" {
		return text
	}
	var locales map[string]postDocument
	if err := json.Unmarshal([]byte(content), &locales); err != nil {
		return ""
	}
	keys := make([]string, 0, len(locales))
	for key := range locales {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		rank := func(key string) int {
			switch key {
			case "zh_cn":
				return 0
			case "en_us":
				return 1
			default:
				return 2
			}
		}
		if rank(keys[i]) != rank(keys[j]) {
			return rank(keys[i]) < rank(keys[j])
		}
		return keys[i] < keys[j]
	})
	for _, key := range keys {
		if text := renderPostDocument(locales[key]); text != "" {
			return text
		}
	}
	return ""
}

// renderPostDocument turns one post document into plain text paragraphs. The
// legacy content body renders first; content_v2 is used when content yields no
// text (newer payloads carry markdown `md` nodes only in content_v2). Empty
// paragraphs (image-only or rule-only rows) are dropped.
func renderPostDocument(doc postDocument) string {
	if text := renderPostParagraphs(doc.Title, doc.Content); text != "" {
		return text
	}
	return renderPostParagraphs(doc.Title, doc.ContentV2)
}

// renderPostParagraphs joins a title and one paragraph list into plain text.
func renderPostParagraphs(title string, paragraphs [][]postElement) string {
	lines := make([]string, 0, len(paragraphs)+1)
	if trimmed := strings.TrimSpace(title); trimmed != "" {
		lines = append(lines, trimmed)
	}
	for _, paragraph := range paragraphs {
		var sb strings.Builder
		for _, element := range paragraph {
			sb.WriteString(renderPostElement(element))
		}
		if line := strings.TrimSpace(sb.String()); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// renderPostElement renders one inline post node. Links keep their label and
// fall back to the href; mentions become <at> markup so StripMentions and
// BotMentioned treat rich text exactly like plain text.
func renderPostElement(element postElement) string {
	switch element.Tag {
	case "text", "code_block", "md":
		return element.Text
	case "a":
		if element.Text != "" {
			return element.Text
		}
		return element.Href
	case "at":
		if element.UserID == "" && element.UserName == "" {
			return ""
		}
		name := element.UserName
		if name == "" {
			name = element.UserID
		}
		return fmt.Sprintf(`<at user_id=%q>%s</at>`, element.UserID, name)
	default:
		return element.Text
	}
}

// IsBotSender reports whether the message was sent by a bot. Such messages are
// ignored so two bots cannot loop.
func IsBotSender(msg InboundMessage) bool {
	// Feishu uses both "bot" and "app" for application senders; either must be
	// ignored to avoid two bots replying to each other forever.
	switch strings.ToLower(strings.TrimSpace(msg.SenderType)) {
	case SenderTypeBot, SenderTypeApp:
		return true
	default:
		return false
	}
}

// IsGroup reports whether the message came from a group chat.
func IsGroup(msg InboundMessage) bool {
	return strings.EqualFold(msg.ChatType, ChatTypeGroup)
}

// BotMentioned reports whether the bot was @-mentioned. Group chats require an
// explicit mention before the bot answers.
func BotMentioned(msg InboundMessage, botOpenID string) bool {
	if botOpenID != "" {
		for _, m := range msg.Mentions {
			if m.OpenID != "" && m.OpenID == botOpenID {
				return true
			}
		}
		if strings.Contains(msg.Text, botOpenID) {
			return true
		}
		return false
	}
	// The bot identity is not known yet (POST /test has not run): accept any
	// bot mention or mention markup.
	for _, m := range msg.Mentions {
		if strings.EqualFold(m.MentionedType, "bot") {
			return true
		}
	}
	return strings.Contains(msg.Text, "<at ")
}

// StripMentions removes @-mention markup and mention placeholders from the text
// so commands and prompts are clean.
func StripMentions(text string, mentions []Mention) string {
	if text == "" {
		return ""
	}
	cleaned := atTagRe.ReplaceAllString(text, " ")
	for _, m := range mentions {
		if m.Key == "" {
			continue
		}
		cleaned = strings.ReplaceAll(cleaned, m.Key, " ")
	}
	cleaned = strings.ReplaceAll(cleaned, "\u00a0", " ")
	return collapseSpaces(cleaned)
}

// ShouldHandle applies the inbound filters: ignore our own and other bots,
// ignore unsupported message types, and require a mention in group chats.
func ShouldHandle(msg InboundMessage, botOpenID string) bool {
	if IsBotSender(msg) {
		return false
	}
	if !isSupportedMessageType(msg.MessageType) {
		return false
	}
	// A post without any text (e.g. an image-only rich-text message) has
	// nothing to route; dropping it early avoids provisioning users for
	// messages the bot cannot answer.
	if msg.MessageType == MessageTypePost && strings.TrimSpace(msg.Text) == "" {
		return false
	}
	if msg.ChatID == "" || msg.MessageID == "" {
		return false
	}
	// open_id or union_id is required to provision the hub user (the auth
	// layer rejects user_id-only senders); a pure user_id event stays filtered.
	if strings.TrimSpace(msg.SenderOpenID) == "" &&
		strings.TrimSpace(msg.SenderUnionID) == "" {
		return false
	}
	if IsGroup(msg) && !BotMentioned(msg, botOpenID) {
		return false
	}
	return true
}

// isSupportedMessageType reports whether the bot can extract text from this
// message type.
func isSupportedMessageType(messageType string) bool {
	return messageType == MessageTypeText || messageType == MessageTypePost
}

func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
