package lark

import (
	"encoding/json"
	"fmt"
	"regexp"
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

	// MessageTypeText is the only supported content type in v0.1.
	MessageTypeText = "text"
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

// extractMessageText returns the plain text of a text message. Non-text
// messages (post, image, file, ...) are unsupported in v0.1 and yield "".
func extractMessageText(messageType, content string) string {
	if messageType != MessageTypeText || content == "" {
		return ""
	}
	var payload struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(content), &payload); err != nil {
		return ""
	}
	return payload.Text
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
	if msg.MessageType != MessageTypeText {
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

func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
