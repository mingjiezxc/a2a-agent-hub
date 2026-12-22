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
	// MessageTypeImage is a standalone image message.
	MessageTypeImage = "image"
	// MessageTypeFile is a standalone file message.
	MessageTypeFile = "file"
	// MessageTypeAudio is a standalone audio message.
	MessageTypeAudio = "audio"
	// MessageTypeMedia is a standalone video message (with a cover image).
	MessageTypeMedia = "media"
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
	msg.Text, msg.Attachments = parseMessageContent(msg.MessageType, deref(m.Content))
	return msg, nil
}

// extractMessageText returns the plain text of a supported message. Text
// messages carry {"text": "..."}; rich-text post messages are flattened to
// text (links degrade to their href when no label is set, mentions become
// <at> markup so the mention helpers keep working). Media-only messages yield
// ""; their resources are reported through parseMessageContent.
func extractMessageText(messageType, content string) string {
	text, _ := parseMessageContent(messageType, content)
	return text
}

// parseMessageContent extracts the plain text and downloadable resources of
// one inbound message. Supported types are text, post (rich text, including
// embedded images/media and the top-level attachment zone), image, file,
// audio and media (video). Everything else yields no text and no resources.
func parseMessageContent(messageType, content string) (string, []InboundAttachment) {
	if content == "" {
		return "", nil
	}
	switch messageType {
	case MessageTypeText:
		var payload struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(content), &payload); err != nil {
			return "", nil
		}
		return payload.Text, nil
	case MessageTypePost:
		return parsePostContent(content)
	case MessageTypeImage:
		var payload struct {
			ImageKey string `json:"image_key"`
		}
		if err := json.Unmarshal([]byte(content), &payload); err != nil {
			return "", nil
		}
		if key := strings.TrimSpace(payload.ImageKey); key != "" {
			return "", []InboundAttachment{{FileKey: key, ResourceType: "image", Kind: "image"}}
		}
		return "", nil
	case MessageTypeFile:
		var payload struct {
			FileKey  string `json:"file_key"`
			FileName string `json:"file_name"`
		}
		if err := json.Unmarshal([]byte(content), &payload); err != nil {
			return "", nil
		}
		if key := strings.TrimSpace(payload.FileKey); key != "" {
			return "", []InboundAttachment{{FileKey: key, ResourceType: "file", Kind: "file", Name: strings.TrimSpace(payload.FileName)}}
		}
		return "", nil
	case MessageTypeAudio:
		var payload struct {
			FileKey string `json:"file_key"`
		}
		if err := json.Unmarshal([]byte(content), &payload); err != nil {
			return "", nil
		}
		if key := strings.TrimSpace(payload.FileKey); key != "" {
			return "", []InboundAttachment{{FileKey: key, ResourceType: "file", Kind: "audio"}}
		}
		return "", nil
	case MessageTypeMedia:
		var payload struct {
			FileKey  string `json:"file_key"`
			ImageKey string `json:"image_key"`
			FileName string `json:"file_name"`
		}
		if err := json.Unmarshal([]byte(content), &payload); err != nil {
			return "", nil
		}
		var out []InboundAttachment
		if key := strings.TrimSpace(payload.FileKey); key != "" {
			out = append(out, InboundAttachment{FileKey: key, ResourceType: "file", Kind: "video", Name: strings.TrimSpace(payload.FileName)})
		}
		if key := strings.TrimSpace(payload.ImageKey); key != "" {
			out = append(out, InboundAttachment{FileKey: key, ResourceType: "image", Kind: "video_cover"})
		}
		return "", out
	default:
		return "", nil
	}
}

// postElement is one inline node of a rich-text post paragraph.
type postElement struct {
	Tag      string `json:"tag"`
	Text     string `json:"text"`
	Href     string `json:"href"`
	UserID   string `json:"user_id"`
	UserName string `json:"user_name"`
	ImageKey string `json:"image_key"`
	FileKey  string `json:"file_key"`
}

// postDocument is one locale body of a rich-text post. content_v2 is the
// newer field; older payloads only carry content.
type postDocument struct {
	Title     string          `json:"title"`
	Content   [][]postElement `json:"content"`
	ContentV2 [][]postElement `json:"content_v2"`
	Files     []postFile      `json:"files"`
}

// postFile is one entry of the top-level attachment zone a post carries when
// files were sent with a caption or several at once. Feishu delivers the
// identifier as file_key; key is accepted as a legacy alias.
type postFile struct {
	FileKey  string `json:"file_key"`
	Key      string `json:"key"`
	IsFolder bool   `json:"is_folder"`
	FileName string `json:"file_name"`
}

func (f postFile) identifier() string {
	if key := strings.TrimSpace(f.FileKey); key != "" {
		return key
	}
	return strings.TrimSpace(f.Key)
}

// parsePostContent returns the plain text and downloadable resources of a
// rich-text post. Text and resources are taken from the same document/locale
// so an image-only post keeps its attachments even though its text is empty.
// Embedded img / media / file nodes and the top-level files attachment zone are
// both collected; resources are de-duplicated by (resource type, file key)
// while preserving order.
func parsePostContent(content string) (string, []InboundAttachment) {
	var doc postDocument
	if err := json.Unmarshal([]byte(content), &doc); err == nil {
		text := renderPostDocument(doc)
		atts := dedupeAttachments(collectPostAttachments(doc))
		if text != "" || len(atts) > 0 {
			return text, atts
		}
	}
	var locales map[string]postDocument
	if err := json.Unmarshal([]byte(content), &locales); err != nil {
		return "", nil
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
	// Text comes from the first locale that yields any (zh_cn / en_us first);
	// attachments are merged across all locales so a text-only zh_cn body
	// cannot hide files that only another locale carries.
	var text string
	var atts []InboundAttachment
	for _, key := range keys {
		if text == "" {
			text = renderPostDocument(locales[key])
		}
		atts = append(atts, collectPostAttachments(locales[key])...)
	}
	return text, dedupeAttachments(atts)
}

// collectPostAttachments gathers media nodes (from content and content_v2)
// and the top-level files array.
func collectPostAttachments(doc postDocument) []InboundAttachment {
	var out []InboundAttachment
	for _, paragraphs := range [][][]postElement{doc.Content, doc.ContentV2} {
		for _, paragraph := range paragraphs {
			for _, element := range paragraph {
				switch element.Tag {
				case "img":
					if key := strings.TrimSpace(element.ImageKey); key != "" {
						out = append(out, InboundAttachment{FileKey: key, ResourceType: "image", Kind: "image"})
					}
				case "media":
					if key := strings.TrimSpace(element.FileKey); key != "" {
						out = append(out, InboundAttachment{FileKey: key, ResourceType: "file", Kind: "video"})
					}
					if key := strings.TrimSpace(element.ImageKey); key != "" {
						out = append(out, InboundAttachment{FileKey: key, ResourceType: "image", Kind: "video_cover"})
					}
				case "file":
					if key := strings.TrimSpace(element.FileKey); key != "" {
						out = append(out, InboundAttachment{FileKey: key, ResourceType: "file", Kind: "file"})
					}
				}
			}
		}
	}
	for _, f := range doc.Files {
		key := f.identifier()
		if key == "" && !f.IsFolder {
			continue
		}
		out = append(out, InboundAttachment{
			FileKey:      key,
			ResourceType: "file",
			Kind:         "file",
			Name:         strings.TrimSpace(f.FileName),
			IsFolder:     f.IsFolder,
		})
	}
	return out
}

// dedupeAttachments merges duplicate (resource type, file key) entries while
// preserving first-seen order. Rich-text payloads occasionally repeat an image
// in both content and content_v2 or reference one file twice; when the same
// key appears again with a file name or folder flag, the first entry inherits
// it instead of dropping the metadata. Entries without a key (for example a
// keyless folder in a post's files array) are never collapsed together.
func dedupeAttachments(in []InboundAttachment) []InboundAttachment {
	if len(in) == 0 {
		return nil
	}
	index := make(map[string]int, len(in))
	out := make([]InboundAttachment, 0, len(in))
	for _, att := range in {
		key := att.ResourceType + "\x00" + att.FileKey
		if att.FileKey == "" {
			out = append(out, att)
			continue
		}
		if pos, dup := index[key]; dup {
			existing := &out[pos]
			if existing.Name == "" && att.Name != "" {
				existing.Name = att.Name
			}
			if att.IsFolder {
				existing.IsFolder = true
			}
			if existing.Kind == "" && att.Kind != "" {
				existing.Kind = att.Kind
			}
			continue
		}
		index[key] = len(out)
		out = append(out, att)
	}
	return out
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
	// Rich-text posts and media messages with neither text nor a downloadable
	// attachment (for example an image-only post whose resource failed to
	// parse) have nothing to route; dropping them early avoids provisioning
	// users for unroutable messages. Plain text messages keep their previous
	// behavior (an empty text message is accepted here and ignored by the
	// handler).
	if strings.TrimSpace(msg.Text) == "" && len(msg.Attachments) == 0 {
		if msg.MessageType == MessageTypePost || isMediaMessageType(msg.MessageType) {
			return false
		}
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

// isSupportedMessageType reports whether the bot handles this message type
// (text, rich text, or a media message carrying downloadable resources).
func isSupportedMessageType(messageType string) bool {
	return messageType == MessageTypeText || messageType == MessageTypePost || isMediaMessageType(messageType)
}

// isMediaMessageType reports whether a message type is a standalone media
// message whose payload carries downloadable resources.
func isMediaMessageType(messageType string) bool {
	switch messageType {
	case MessageTypeImage, MessageTypeFile, MessageTypeAudio, MessageTypeMedia:
		return true
	default:
		return false
	}
}

func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
