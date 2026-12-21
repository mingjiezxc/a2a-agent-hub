package lark

import (
	"encoding/json"
	"testing"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

const groupMessageJSON = `{
  "schema": "2.0",
  "header": {
    "event_id": "ev_1",
    "event_type": "im.message.receive_v1",
    "app_id": "cli_test",
    "tenant_key": "tk_1",
    "create_time": "1765238400000"
  },
  "event": {
    "sender": {
      "sender_id": {"open_id": "ou_user_1", "union_id": "on_user_1", "user_id": "uid_1"},
      "sender_type": "user",
      "tenant_key": "tk_1"
    },
    "message": {
      "message_id": "om_1",
      "chat_id": "oc_group_1",
      "chat_type": "group",
      "message_type": "text",
      "thread_id": "omt_1",
      "content": "{\"text\":\"<at user_id=\\\"ou_bot\\\">A2A</at> 帮我查一下天气\"}",
      "mentions": [
        {"key": "@_user_1", "id": {"open_id": "ou_bot"}, "mentioned_type": "bot", "name": "A2A", "tenant_key": "tk_1"}
      ]
    }
  }
}`

const p2pMessageJSON = `{
  "schema": "2.0",
  "header": {"event_id": "ev_2", "event_type": "im.message.receive_v1", "app_id": "cli_test"},
  "event": {
    "sender": {"sender_id": {"open_id": "ou_user_2"}, "sender_type": "user"},
    "message": {
      "message_id": "om_2",
      "chat_id": "oc_p2p_2",
      "chat_type": "p2p",
      "message_type": "text",
      "content": "{\"text\":\"你好\"}"
    }
  }
}`

func parseTestEvent(t *testing.T, raw string) InboundMessage {
	t.Helper()
	var ev larkim.P2MessageReceiveV1
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatalf("unmarshal event: %v", err)
	}
	msg, err := ParseEvent(&ev)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	return msg
}

func TestParseEventGroup(t *testing.T) {
	msg := parseTestEvent(t, groupMessageJSON)
	if msg.AppID != "cli_test" || msg.EventID != "ev_1" || msg.EventType != MessageEventType {
		t.Errorf("header fields = %+v", msg)
	}
	if msg.MessageID != "om_1" || msg.ChatID != "oc_group_1" || msg.ChatType != ChatTypeGroup {
		t.Errorf("message fields = %+v", msg)
	}
	if msg.ThreadID != "omt_1" {
		t.Errorf("thread id = %q", msg.ThreadID)
	}
	if msg.SenderOpenID != "ou_user_1" || msg.SenderUnionID != "on_user_1" || msg.SenderUserID != "uid_1" {
		t.Errorf("sender ids = open %q union %q user %q", msg.SenderOpenID, msg.SenderUnionID, msg.SenderUserID)
	}
	if msg.SenderType != SenderTypeUser {
		t.Errorf("sender type = %q", msg.SenderType)
	}
	if msg.MessageType != MessageTypeText {
		t.Errorf("message type = %q", msg.MessageType)
	}
	if msg.CreateTime != 1765238400000 {
		t.Errorf("create time = %d", msg.CreateTime)
	}
	if len(msg.Mentions) != 1 || msg.Mentions[0].OpenID != "ou_bot" || msg.Mentions[0].MentionedType != "bot" {
		t.Fatalf("mentions = %+v", msg.Mentions)
	}
	if !BotMentioned(msg, "ou_bot") {
		t.Error("bot mention must be detected by open id")
	}
	if BotMentioned(msg, "ou_other_bot") {
		t.Error("foreign mention must not count as a bot mention")
	}
	if got := StripMentions(msg.Text, msg.Mentions); got != "帮我查一下天气" {
		t.Errorf("StripMentions = %q", got)
	}
	if !ShouldHandle(msg, "ou_bot") {
		t.Error("group message with a bot mention must be handled")
	}
	if ShouldHandle(msg, "ou_other_bot") {
		t.Error("group message without a bot mention must be ignored")
	}
}

func TestParseEventP2P(t *testing.T) {
	msg := parseTestEvent(t, p2pMessageJSON)
	if msg.ChatType != ChatTypeP2P {
		t.Fatalf("chat type = %q", msg.ChatType)
	}
	// Only open_id is present in the event; the other ids stay empty.
	if msg.SenderOpenID != "ou_user_2" || msg.SenderUnionID != "" || msg.SenderUserID != "" {
		t.Errorf("sender ids = open %q union %q user %q", msg.SenderOpenID, msg.SenderUnionID, msg.SenderUserID)
	}
	if !ShouldHandle(msg, "ou_bot") {
		t.Error("p2p text message must be handled without a mention")
	}
	if got := StripMentions(msg.Text, nil); got != "你好" {
		t.Errorf("StripMentions = %q", got)
	}
}

func TestParseEventMergesSenderIDs(t *testing.T) {
	// Some tenants send union_id without user_id; both are optional.
	raw := `{
	  "schema": "2.0",
	  "header": {"event_id": "ev_3", "event_type": "im.message.receive_v1", "app_id": "cli_test"},
	  "event": {
	    "sender": {
	      "sender_id": {"open_id": "ou_user_3", "union_id": "on_user_3"},
	      "sender_type": "user"
	    },
	    "message": {
	      "message_id": "om_3",
	      "chat_id": "oc_p2p_3",
	      "chat_type": "p2p",
	      "message_type": "text",
	      "content": "{\"text\":\"hi\"}"
	    }
	  }
	}`
	msg := parseTestEvent(t, raw)
	if msg.SenderOpenID != "ou_user_3" || msg.SenderUnionID != "on_user_3" {
		t.Errorf("sender ids = open %q union %q", msg.SenderOpenID, msg.SenderUnionID)
	}
	if msg.SenderUserID != "" {
		t.Errorf("user id = %q, want empty", msg.SenderUserID)
	}
}

func TestParseEventRejectsIncomplete(t *testing.T) {
	if _, err := ParseEvent(nil); err == nil {
		t.Error("nil event must fail")
	}
	var empty larkim.P2MessageReceiveV1
	if _, err := ParseEvent(&empty); err == nil {
		t.Error("event without payload must fail")
	}
	ev := &larkim.P2MessageReceiveV1{}
	ev.Event = &larkim.P2MessageReceiveV1Data{}
	if _, err := ParseEvent(ev); err == nil {
		t.Error("event without message must fail")
	}
}

func TestShouldHandleRequiresOpenOrUnionID(t *testing.T) {
	base := InboundMessage{
		MessageID: "om_1", ChatID: "oc_1", ChatType: ChatTypeP2P,
		SenderType: SenderTypeUser, MessageType: MessageTypeText,
	}
	if ShouldHandle(base, "ou_bot") {
		t.Error("a sender without any lark id must be ignored")
	}

	unionOnly := base
	unionOnly.SenderUnionID = "on_1"
	if !ShouldHandle(unionOnly, "ou_bot") {
		t.Error("a union_id-only sender must be handled")
	}

	openOnly := base
	openOnly.SenderOpenID = "ou_1"
	if !ShouldHandle(openOnly, "ou_bot") {
		t.Error("an open_id sender must still be handled")
	}

	// user_id is stored for display, but auth requires open_id or union_id to
	// provision the hub user, so a user_id-only event must stay filtered.
	userOnly := base
	userOnly.SenderUserID = "uid_1"
	if ShouldHandle(userOnly, "ou_bot") {
		t.Error("a user_id-only sender must be ignored until it has open_id or union_id")
	}
}

func TestShouldHandleFilters(t *testing.T) {
	base := InboundMessage{
		MessageID: "om_1", ChatID: "oc_1", ChatType: ChatTypeP2P,
		SenderOpenID: "ou_user", SenderType: SenderTypeUser, MessageType: MessageTypeText,
	}
	if !ShouldHandle(base, "ou_bot") {
		t.Fatal("baseline message must be handled")
	}

	bot := base
	bot.SenderType = SenderTypeBot
	if ShouldHandle(bot, "ou_bot") {
		t.Error("bot senders must be ignored to avoid loops")
	}

	image := base
	image.MessageType = "image"
	if ShouldHandle(image, "ou_bot") {
		t.Error("non-text messages must be ignored")
	}

	noChat := base
	noChat.ChatID = ""
	if ShouldHandle(noChat, "ou_bot") {
		t.Error("messages without a chat id must be ignored")
	}

	groupNoMention := base
	groupNoMention.ChatType = ChatTypeGroup
	groupNoMention.Text = "大家好"
	if ShouldHandle(groupNoMention, "ou_bot") {
		t.Error("group messages without a mention must be ignored")
	}

	// Unknown bot identity: any bot mention is accepted.
	unknown := groupNoMention
	unknown.Mentions = []Mention{{MentionedType: "bot", OpenID: "ou_x"}}
	if !ShouldHandle(unknown, "") {
		t.Error("bot mention must be accepted when the bot identity is unknown")
	}
}

func TestStripMentionsVariants(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		mentions []Mention
		want     string
	}{
		{
			name: "at tag",
			text: `<at user_id="ou_bot">A2A</at>   /help `,
			want: "/help",
		},
		{
			name:     "mention key",
			text:     "@_user_1 帮我总结",
			mentions: []Mention{{Key: "@_user_1"}},
			want:     "帮我总结",
		},
		{
			name: "multiple at tags keep order",
			text: `<at user_id="ou_1">甲</at> 和 <at user_id="ou_2">乙</at> 都看下`,
			want: "和 都看下",
		},
		{
			name: "newlines preserved",
			text: "<at user_id=\"ou_bot\">A</at>\n第一行\n第二行",
			want: "第一行\n第二行",
		},
		{
			name: "empty",
			text: "",
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := StripMentions(tc.text, tc.mentions); got != tc.want {
				t.Errorf("StripMentions = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestExtractMessageText(t *testing.T) {
	if got := extractMessageText(MessageTypeText, `{"text":"hi"}`); got != "hi" {
		t.Errorf("text = %q", got)
	}
	if got := extractMessageText("image", `{"image_key":"img_1"}`); got != "" {
		t.Errorf("non-text must be empty, got %q", got)
	}
	if got := extractMessageText(MessageTypeText, "not-json"); got != "" {
		t.Errorf("invalid content must be empty, got %q", got)
	}
}

func TestIsBotSenderCoversAppSenders(t *testing.T) {
	for _, typ := range []string{"bot", "app", "BOT", " App "} {
		if !IsBotSender(InboundMessage{SenderType: typ}) {
			t.Errorf("sender_type %q should be treated as a bot", typ)
		}
	}
	if IsBotSender(InboundMessage{SenderType: "user"}) {
		t.Error("human sender treated as bot")
	}
}

func TestExtractMessageTextPost(t *testing.T) {
	linkPost := `{"title":"","content":[[{"tag":"text","text":"根据 集群现状， 更新 与 精简  deploy | "},{"tag":"a","href":"https://example.com/secrets","text":"secrets"},{"tag":"text","text":" 的 README.md"}]],"content_v2":[[{"tag":"text","text":"忽略 content_v2 当 content 存在"}]]}`
	if got, want := extractMessageText(MessageTypePost, linkPost), "根据 集群现状， 更新 与 精简  deploy | secrets 的 README.md"; got != want {
		t.Errorf("link post = %q, want %q", got, want)
	}

	multiPara := `{"title":"标题","content":[[{"tag":"text","text":"第一段"}],[{"tag":"a","href":"https://example.com"},{"tag":"text","text":" 结尾"}],[{"tag":"img","image_key":"img_1"}],[{"tag":"code_block","text":"echo hi"}]]}`
	if got, want := extractMessageText(MessageTypePost, multiPara), "标题\n第一段\nhttps://example.com 结尾\necho hi"; got != want {
		t.Errorf("multi paragraph = %q, want %q", got, want)
	}

	localized := `{"zh_cn":{"title":"","content":[[{"tag":"text","text":"你好"}]]},"en_us":{"title":"","content":[[{"tag":"text","text":"hello"}]]}}`
	if got, want := extractMessageText(MessageTypePost, localized), "你好"; got != want {
		t.Errorf("localized = %q, want %q", got, want)
	}

	v2Only := `{"content_v2":[[{"tag":"text","text":"仅 content_v2"}]]}`
	if got, want := extractMessageText(MessageTypePost, v2Only), "仅 content_v2"; got != want {
		t.Errorf("content_v2 only = %q, want %q", got, want)
	}

	// A legacy content made only of media/emotion nodes must fall back to a
	// content_v2 body that carries the actual text.
	v2Fallback := `{"content":[[{"tag":"img","image_key":"img_1"},{"tag":"emotion","emoji_type":"SMILE"}]],"content_v2":[[{"tag":"md","text":"**更新** README"}]]}`
	if got, want := extractMessageText(MessageTypePost, v2Fallback), "**更新** README"; got != want {
		t.Errorf("content_v2 fallback = %q, want %q", got, want)
	}

	// A preferred locale with media only falls through to the next locale.
	localizedFallback := `{"zh_cn":{"content":[[{"tag":"img","image_key":"img_1"}]]},"en_us":{"content":[[{"tag":"text","text":"fallback text"}]]}}`
	if got, want := extractMessageText(MessageTypePost, localizedFallback), "fallback text"; got != want {
		t.Errorf("locale fallback = %q, want %q", got, want)
	}

	atMention := `{"content":[[{"tag":"at","user_id":"ou_bot","user_name":"A2A"},{"tag":"text","text":" 帮我看下"}]]}`
	if got, want := extractMessageText(MessageTypePost, atMention), `<at user_id="ou_bot">A2A</at> 帮我看下`; got != want {
		t.Errorf("at mention = %q, want %q", got, want)
	}

	emptyAt := `{"content":[[{"tag":"at","user_id":"ou_bot"},{"tag":"at","user_id":"","user_name":""}]]}`
	if got, want := extractMessageText(MessageTypePost, emptyAt), `<at user_id="ou_bot">ou_bot</at>`; got != want {
		t.Errorf("empty at = %q, want %q", got, want)
	}

	titleOnly := `{"title":"只有标题","content":[[{"tag":"img","image_key":"img_1"}]]}`
	if got, want := extractMessageText(MessageTypePost, titleOnly), "只有标题"; got != want {
		t.Errorf("title only = %q, want %q", got, want)
	}

	if got := extractMessageText(MessageTypePost, `{"title":"","content":[[{"tag":"img","image_key":"img_1"}]]}`); got != "" {
		t.Errorf("image-only post = %q, want empty", got)
	}
	if got := extractMessageText(MessageTypePost, "not-json"); got != "" {
		t.Errorf("invalid post json = %q, want empty", got)
	}
}

func TestParseEventPost(t *testing.T) {
	raw := `{
	  "schema": "2.0",
	  "header": {"event_id": "ev_post", "event_type": "im.message.receive_v1", "app_id": "cli_test"},
	  "event": {
	    "sender": {"sender_id": {"open_id": "ou_user_post"}, "sender_type": "user"},
	    "message": {
	      "message_id": "om_post",
	      "chat_id": "oc_p2p_post",
	      "chat_type": "p2p",
	      "message_type": "post",
	      "content": "{\"title\":\"\",\"content\":[[{\"tag\":\"text\",\"text\":\"更新 README\"}]]}"
	    }
	  }
	}`
	msg := parseTestEvent(t, raw)
	if msg.MessageType != MessageTypePost {
		t.Fatalf("message type = %q, want post", msg.MessageType)
	}
	if msg.Text != "更新 README" {
		t.Errorf("text = %q", msg.Text)
	}
	if !ShouldHandle(msg, "ou_bot") {
		t.Error("post message with text must be handled")
	}

	emptyPost := msg
	emptyPost.Text = ""
	if ShouldHandle(emptyPost, "ou_bot") {
		t.Error("post message without any text must be ignored")
	}
}

func TestShouldHandleAllowsPost(t *testing.T) {
	msg := InboundMessage{
		MessageID: "om_post_1", ChatID: "oc_post_1", ChatType: ChatTypeP2P,
		SenderOpenID: "ou_user", SenderType: SenderTypeUser,
		MessageType: MessageTypePost, Text: "你好",
	}
	if !ShouldHandle(msg, "ou_bot") {
		t.Error("p2p post message must be handled")
	}

	groupPost := InboundMessage{
		MessageID: "om_post_2", ChatID: "oc_group_post", ChatType: ChatTypeGroup,
		SenderOpenID: "ou_user", SenderType: SenderTypeUser,
		MessageType: MessageTypePost, Text: `<at user_id="ou_bot">A2A</at> 帮我看下`,
		Mentions: []Mention{{Key: "@_user_1", OpenID: "ou_bot", MentionedType: "bot", Name: "A2A"}},
	}
	if !ShouldHandle(groupPost, "ou_bot") {
		t.Error("group post message mentioning the bot must be handled")
	}

	groupNoMention := groupPost
	groupNoMention.Mentions = nil
	groupNoMention.Text = " 帮我看下"
	if ShouldHandle(groupNoMention, "ou_bot") {
		t.Error("group post message without a bot mention must be ignored")
	}
}
