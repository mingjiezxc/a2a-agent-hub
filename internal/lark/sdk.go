package lark

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkcardkit "github.com/larksuite/oapi-sdk-go/v3/service/cardkit/v1"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

// newSDKClient builds an SDK client. Token caching is on so one client reuse
// keeps the tenant token warm across messages.
func newSDKClient(appID, appSecret, openBaseURL string, level larkcore.LogLevel) (*sdkClient, error) {
	if appID == "" || appSecret == "" {
		return nil, fmt.Errorf("lark: app id and app secret are required")
	}
	if level == 0 {
		level = larkcore.LogLevelError
	}
	opts := []lark.ClientOptionFunc{
		lark.WithEnableTokenCache(true),
		lark.WithLogLevel(level),
		lark.WithReqTimeout(defaultAPITimeout),
	}
	if openBaseURL != "" {
		opts = append(opts, lark.WithOpenBaseUrl(strings.TrimRight(openBaseURL, "/")))
	}
	return lark.NewClient(appID, appSecret, opts...), nil
}

// OpenAPI calls the Lark OpenAPI on behalf of one app. It implements CardAPI.
type OpenAPI struct {
	client *sdkClient
}

// NewOpenAPI wraps an SDK client.
func NewOpenAPI(client *sdkClient) *OpenAPI { return &OpenAPI{client: client} }

func larkAPIError(op string, code int, msg, detail string) error {
	msg = strings.TrimSpace(msg)
	if detail != "" {
		detail = strings.TrimSpace(detail)
		if len(detail) > 300 {
			detail = detail[:300] + "..."
		}
	}
	if detail != "" {
		return fmt.Errorf("lark %s: code=%d msg=%s detail=%s", op, code, msg, detail)
	}
	return fmt.Errorf("lark %s: code=%d msg=%s", op, code, msg)
}

// CreateCard creates a CardKit entity from card JSON 2.0.
func (o *OpenAPI) CreateCard(ctx context.Context, cardJSON string) (string, error) {
	if o == nil || o.client == nil {
		return "", fmt.Errorf("lark cardkit.create: no client")
	}
	req := larkcardkit.NewCreateCardReqBuilder().
		Body(&larkcardkit.CreateCardReqBody{
			Type: larkcore.StringPtr("card_json"),
			Data: larkcore.StringPtr(cardJSON),
		}).Build()
	resp, err := o.client.Cardkit.V1.Card.Create(ctx, req)
	if err != nil {
		return "", fmt.Errorf("lark cardkit.create: %w", err)
	}
	if resp == nil || !resp.Success() {
		if resp == nil {
			return "", fmt.Errorf("lark cardkit.create: empty response")
		}
		return "", larkAPIError("cardkit.create", resp.Code, resp.Msg, "")
	}
	if resp.Data == nil || resp.Data.CardId == nil || *resp.Data.CardId == "" {
		return "", fmt.Errorf("lark cardkit.create: response has no card_id")
	}
	return *resp.Data.CardId, nil
}

// cardMessageContent is the interactive message body for a card entity.
func cardMessageContent(cardID string) string {
	payload := map[string]any{
		"type": "card",
		"data": map[string]string{"card_id": cardID},
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

// textMessageContent is the text message body.
func textMessageContent(text string) string {
	raw, _ := json.Marshal(map[string]string{"text": text})
	return string(raw)
}

// SendCard sends or replies with a card entity.
func (o *OpenAPI) SendCard(ctx context.Context, chatID, replyTo, threadID, cardID string) (string, error) {
	return o.send(ctx, "card", chatID, replyTo, threadID, "interactive", cardMessageContent(cardID))
}

// SendText sends or replies with plain text.
func (o *OpenAPI) SendText(ctx context.Context, chatID, replyTo, threadID, text string) (string, error) {
	return o.send(ctx, "text", chatID, replyTo, threadID, "text", textMessageContent(text))
}

func (o *OpenAPI) send(ctx context.Context, kind, chatID, replyTo, threadID, msgType, content string) (string, error) {
	if o == nil || o.client == nil {
		return "", fmt.Errorf("lark im.send.%s: no client", kind)
	}
	if replyTo != "" {
		body := &larkim.ReplyMessageReqBody{
			Content: larkcore.StringPtr(content),
			MsgType: larkcore.StringPtr(msgType),
		}
		if threadID != "" {
			body.ReplyInThread = larkcore.BoolPtr(true)
		}
		req := larkim.NewReplyMessageReqBuilder().
			MessageId(replyTo).
			Body(body).Build()
		resp, err := o.client.Im.V1.Message.Reply(ctx, req)
		if err != nil {
			return "", fmt.Errorf("lark im.reply.%s: %w", kind, err)
		}
		if resp == nil || !resp.Success() {
			if resp == nil {
				return "", fmt.Errorf("lark im.reply.%s: empty response", kind)
			}
			return "", larkAPIError("im.reply."+kind, resp.Code, resp.Msg, "")
		}
		return replyMessageID(resp.Data), nil
	}

	if chatID == "" {
		return "", fmt.Errorf("lark im.send.%s: empty chat id", kind)
	}
	req := larkim.NewCreateMessageReqBuilder().
		ReceiveIdType("chat_id").
		Body(&larkim.CreateMessageReqBody{
			ReceiveId: larkcore.StringPtr(chatID),
			MsgType:   larkcore.StringPtr(msgType),
			Content:   larkcore.StringPtr(content),
		}).Build()
	resp, err := o.client.Im.V1.Message.Create(ctx, req)
	if err != nil {
		return "", fmt.Errorf("lark im.send.%s: %w", kind, err)
	}
	if resp == nil || !resp.Success() {
		if resp == nil {
			return "", fmt.Errorf("lark im.send.%s: empty response", kind)
		}
		return "", larkAPIError("im.send."+kind, resp.Code, resp.Msg, "")
	}
	return createMessageID(resp.Data), nil
}

func createMessageID(data *larkim.CreateMessageRespData) string {
	if data == nil || data.MessageId == nil {
		return ""
	}
	return *data.MessageId
}

func replyMessageID(data *larkim.ReplyMessageRespData) string {
	if data == nil || data.MessageId == nil {
		return ""
	}
	return *data.MessageId
}

// UpdateElement streams new cumulative text into one card element.
func (o *OpenAPI) UpdateElement(ctx context.Context, cardID, elementID, content string, seq int) error {
	if o == nil || o.client == nil {
		return fmt.Errorf("lark cardkit.content: no client")
	}
	req := larkcardkit.NewContentCardElementReqBuilder().
		CardId(cardID).
		ElementId(elementID).
		Body(&larkcardkit.ContentCardElementReqBody{
			Content:  larkcore.StringPtr(content),
			Sequence: larkcore.IntPtr(seq),
		}).Build()
	resp, err := o.client.Cardkit.V1.CardElement.Content(ctx, req)
	if err != nil {
		return fmt.Errorf("lark cardkit.content: %w", err)
	}
	if resp == nil || !resp.Success() {
		if resp == nil {
			return fmt.Errorf("lark cardkit.content: empty response")
		}
		return larkAPIError("cardkit.content", resp.Code, resp.Msg, "")
	}
	return nil
}

// UpdateCardElement replaces a whole element (for example a collapsible panel).
func (o *OpenAPI) UpdateCardElement(ctx context.Context, cardID, elementID, elementJSON string, seq int) error {
	if o == nil || o.client == nil {
		return fmt.Errorf("lark cardkit.element.update: no client")
	}
	req := larkcardkit.NewUpdateCardElementReqBuilder().
		CardId(cardID).
		ElementId(elementID).
		Body(&larkcardkit.UpdateCardElementReqBody{
			Element:  larkcore.StringPtr(elementJSON),
			Sequence: larkcore.IntPtr(seq),
		}).Build()
	resp, err := o.client.Cardkit.V1.CardElement.Update(ctx, req)
	if err != nil {
		return fmt.Errorf("lark cardkit.element.update: %w", err)
	}
	if resp == nil || !resp.Success() {
		if resp == nil {
			return fmt.Errorf("lark cardkit.element.update: empty response")
		}
		return larkAPIError("cardkit.element.update", resp.Code, resp.Msg, "")
	}
	return nil
}

// BatchUpdateCard applies add/delete/update component actions in one call.
func (o *OpenAPI) BatchUpdateCard(ctx context.Context, cardID, actionsJSON string, seq int) error {
	if o == nil || o.client == nil {
		return fmt.Errorf("lark cardkit.batch_update: no client")
	}
	req := larkcardkit.NewBatchUpdateCardReqBuilder().
		CardId(cardID).
		Body(&larkcardkit.BatchUpdateCardReqBody{
			Actions:  larkcore.StringPtr(actionsJSON),
			Sequence: larkcore.IntPtr(seq),
		}).Build()
	resp, err := o.client.Cardkit.V1.Card.BatchUpdate(ctx, req)
	if err != nil {
		return fmt.Errorf("lark cardkit.batch_update: %w", err)
	}
	if resp == nil || !resp.Success() {
		if resp == nil {
			return fmt.Errorf("lark cardkit.batch_update: empty response")
		}
		return larkAPIError("cardkit.batch_update", resp.Code, resp.Msg, "")
	}
	return nil
}

// UpdateSettings patches card settings such as streaming_mode and summary.
func (o *OpenAPI) UpdateSettings(ctx context.Context, cardID, settings string, seq int) error {
	if o == nil || o.client == nil {
		return fmt.Errorf("lark cardkit.settings: no client")
	}
	req := larkcardkit.NewSettingsCardReqBuilder().
		CardId(cardID).
		Body(&larkcardkit.SettingsCardReqBody{
			Settings: larkcore.StringPtr(settings),
			Sequence: larkcore.IntPtr(seq),
		}).Build()
	resp, err := o.client.Cardkit.V1.Card.Settings(ctx, req)
	if err != nil {
		return fmt.Errorf("lark cardkit.settings: %w", err)
	}
	if resp == nil || !resp.Success() {
		if resp == nil {
			return fmt.Errorf("lark cardkit.settings: empty response")
		}
		return larkAPIError("cardkit.settings", resp.Code, resp.Msg, "")
	}
	return nil
}

// BotInfo is the bot identity reported by /open-apis/bot/v3/info.
type BotInfo struct {
	Name           string
	OpenID         string
	AvatarURL      string
	ActivateStatus int
}

// BotInfo fetches the bot identity, which also proves the app credentials and
// tenant token work.
func (o *OpenAPI) BotInfo(ctx context.Context) (BotInfo, error) {
	if o == nil || o.client == nil {
		return BotInfo{}, fmt.Errorf("lark bot.info: no client")
	}
	resp, err := o.client.Get(ctx, "/open-apis/bot/v3/info", nil, larkcore.AccessTokenTypeTenant)
	if err != nil {
		return BotInfo{}, fmt.Errorf("lark bot.info: %w", err)
	}
	if resp == nil {
		return BotInfo{}, fmt.Errorf("lark bot.info: empty response")
	}
	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		// The live /open-apis/bot/v3/info endpoint returns the bot object at
		// the top level; older responses and fakes wrapped it in data.bot. Both
		// shapes are accepted, preferring whichever carries the identity.
		Bot struct {
			ActivateStatus int    `json:"activate_status"`
			AppName        string `json:"app_name"`
			OpenID         string `json:"open_id"`
			AvatarURL      string `json:"avatar_url"`
		} `json:"bot"`
		Data struct {
			Bot struct {
				ActivateStatus int    `json:"activate_status"`
				AppName        string `json:"app_name"`
				OpenID         string `json:"open_id"`
				AvatarURL      string `json:"avatar_url"`
			} `json:"bot"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.RawBody, &payload); err != nil {
		return BotInfo{}, fmt.Errorf("lark bot.info: decode response: %w", err)
	}
	if payload.Code != 0 {
		return BotInfo{}, larkAPIError("bot.info", payload.Code, payload.Msg, string(resp.RawBody))
	}
	// Merge per field so a partial legacy data.bot never hides top-level fields.
	info := BotInfo{
		Name:           botInfoString(payload.Bot.AppName, payload.Data.Bot.AppName),
		OpenID:         botInfoString(payload.Bot.OpenID, payload.Data.Bot.OpenID),
		AvatarURL:      botInfoString(payload.Bot.AvatarURL, payload.Data.Bot.AvatarURL),
		ActivateStatus: payload.Data.Bot.ActivateStatus,
	}
	if payload.Bot.ActivateStatus != 0 {
		info.ActivateStatus = payload.Bot.ActivateStatus
	}
	return info, nil
}

// botInfoString returns a when non-blank, otherwise b.
func botInfoString(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// UserProfile is one contact-directory user resolved through the OpenAPI.
// Name falls back to EnName when the tenant has no localized name.
type UserProfile struct {
	Name      string
	EnName    string
	AvatarURL string
	OpenID    string
	UnionID   string
	UserID    string
}

// UserProfile fetches one contact user by open_id, union_id or user_id. It
// requires the contact:user.base:readonly scope.
func (o *OpenAPI) UserProfile(ctx context.Context, idType, id string) (UserProfile, error) {
	idType = strings.ToLower(strings.TrimSpace(idType))
	id = strings.TrimSpace(id)
	switch idType {
	case "open_id", "union_id", "user_id":
	default:
		return UserProfile{}, fmt.Errorf("lark contact.user: unsupported user_id_type %q", idType)
	}
	if id == "" {
		return UserProfile{}, fmt.Errorf("lark contact.user: empty user id")
	}
	if o == nil || o.client == nil {
		return UserProfile{}, fmt.Errorf("lark contact.user: no client")
	}
	path := "/open-apis/contact/v3/users/" + url.PathEscape(id) +
		"?user_id_type=" + url.QueryEscape(idType)
	resp, err := o.client.Get(ctx, path, nil, larkcore.AccessTokenTypeTenant)
	if err != nil {
		return UserProfile{}, fmt.Errorf("lark contact.user: %w", err)
	}
	if resp == nil {
		return UserProfile{}, fmt.Errorf("lark contact.user: empty response")
	}
	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			User *struct {
				Name      string `json:"name"`
				EnName    string `json:"en_name"`
				AvatarURL string `json:"avatar_url"`
				OpenID    string `json:"open_id"`
				UnionID   string `json:"union_id"`
				UserID    string `json:"user_id"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.RawBody, &payload); err != nil {
		return UserProfile{}, fmt.Errorf("lark contact.user: decode response: %w", err)
	}
	if payload.Code != 0 {
		return UserProfile{}, larkAPIError("contact.user", payload.Code, payload.Msg, string(resp.RawBody))
	}
	if payload.Data.User == nil {
		return UserProfile{}, fmt.Errorf("lark contact.user: response has no user")
	}
	u := payload.Data.User
	profile := UserProfile{
		Name:      strings.TrimSpace(u.Name),
		EnName:    strings.TrimSpace(u.EnName),
		AvatarURL: u.AvatarURL,
		OpenID:    u.OpenID,
		UnionID:   u.UnionID,
		UserID:    u.UserID,
	}
	if profile.Name == "" {
		profile.Name = profile.EnName
	}
	return profile, nil
}
