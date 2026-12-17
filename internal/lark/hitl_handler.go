package lark

import (
	"context"
	"net/url"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// sendInputRequestCard sends the interactive confirmation card and records its
// message id on the request. Any failure falls back to a Web link; it never
// leaves the user with controls that cannot be answered.
func (h *Handler) sendInputRequestCard(ctx context.Context, rt *AppRuntime, target larkTurnTarget, pending *turn.InputRequest, agentName, webURL string) error {
	if h.opts.Inputs == nil || rt.Cards == nil || pending == nil || pending.RecordID == "" {
		return nil
	}
	cardJSON, err := BuildInputRequestCard(InputCardSpec{
		Request:   pending,
		AgentName: agentName,
		WebURL:    webURL,
	})
	if err != nil {
		h.sendInputFallback(ctx, rt, target, pending, webURL)
		return err
	}
	cardID, err := rt.Cards.CreateCard(ctx, cardJSON)
	if err != nil {
		h.sendInputFallback(ctx, rt, target, pending, webURL)
		return err
	}
	messageID, err := rt.Cards.SendCard(ctx, target.ChatID, target.ReplyTo, target.ThreadID, cardID)
	if err != nil {
		h.sendInputFallback(ctx, rt, target, pending, webURL)
		return err
	}
	if err := h.opts.Inputs.AttachLarkMessage(ctx, pending.RecordID, rt.App.ID, target.ChatID, target.ThreadID, messageID); err != nil {
		h.opts.Logger.Warn("lark: attach confirmation card failed",
			"record_id", pending.RecordID, "chat_id", target.ChatID, "message_id", messageID, "err", err)
		h.sendInputFallback(ctx, rt, target, pending, webURL)
		return err
	}
	return nil
}

// sendInputFallback sends prose + Web link without any approval buttons.
func (h *Handler) sendInputFallback(ctx context.Context, rt *AppRuntime, target larkTurnTarget, pending *turn.InputRequest, webURL string) {
	if rt.Cards == nil {
		return
	}
	summary := strings.TrimSpace(pending.Hint)
	if summary == "" {
		summary = strings.TrimSpace(pending.Text)
	}
	if len([]rune(summary)) > 500 {
		summary = string([]rune(summary)[:500]) + "…"
	}
	var b strings.Builder
	b.WriteString("**需要你确认**\n")
	if summary != "" {
		b.WriteString(summary)
		b.WriteString("\n")
	}
	if webURL != "" {
		b.WriteString("由于卡片暂时不可用，请在网页控制台查看完整内容并提交决定：\n")
		b.WriteString(webURL)
	} else {
		b.WriteString("由于卡片暂时不可用，请稍后在网页控制台处理该确认。")
	}
	if _, err := rt.Cards.SendText(ctx, target.ChatID, target.ReplyTo, target.ThreadID, b.String()); err != nil {
		h.opts.Logger.Warn("lark: send hitl fallback failed", "chat_id", target.ChatID, "err", err)
	}
}

func (h *Handler) isHitlCardAction(action CardAction) bool {
	if h.opts.Inputs == nil {
		return false
	}
	if action.Action == hitlCardActionCancel || action.Name == hitlCardActionSubmit {
		return true
	}
	return action.MessageID != "" && len(action.FormValue) > 0
}

func (h *Handler) handleHitlCardAction(ctx context.Context, rt *AppRuntime, action CardAction) (*CardActionResponse, error) {
	user, err := h.opts.Users.UpsertBotUser(ctx, action.OpenID, "", action.UserID, "")
	if err != nil {
		return &CardActionResponse{ToastType: "error", Toast: "无法识别你的账号，请稍后重试"}, nil
	}
	rec, err := h.opts.Inputs.PendingInputByLarkMessage(ctx, rt.App.ID, action.ChatID, action.MessageID)
	if err != nil {
		return &CardActionResponse{ToastType: "error", Toast: "读取确认请求失败，请稍后重试"}, nil
	}
	if rec == nil {
		return &CardActionResponse{ToastType: "error", Toast: "该确认请求不存在或已失效"}, nil
	}
	if rec.UserID != user.ID {
		return &CardActionResponse{ToastType: "error", Toast: "仅发起本次请求的用户可以操作"}, nil
	}
	if rec.Status != turn.InputStatusOpen {
		return &CardActionResponse{ToastType: "info", Toast: "该确认已处理或已过期"}, nil
	}
	if action.Action == hitlCardActionCancel {
		return h.cancelHitlCard(ctx, rt, user, rec, action)
	}
	if action.Name != hitlCardActionSubmit && len(action.FormValue) == 0 {
		return &CardActionResponse{ToastType: "error", Toast: "不支持的卡片操作"}, nil
	}
	return h.submitHitlCard(ctx, rt, user, rec, action)
}

func (h *Handler) cancelHitlCard(ctx context.Context, rt *AppRuntime, user domain.User, rec *turn.InputRecord, action CardAction) (*CardActionResponse, error) {
	cardJSON := ""
	if raw, err := BuildCard(CardSpec{
		Title:   commandCardTitle(rt.App),
		Summary: "已取消等待",
		Answer:  "**已取消等待**\n\n已关闭这次确认，Agent 任务不会继续执行。",
	}); err == nil {
		cardJSON = raw
	}
	go func() {
		bg := context.Background()
		if err := h.opts.Inputs.CancelInputRequest(bg, user.ID, rec.ID); err != nil {
			h.opts.Logger.Warn("lark: cancel hitl request failed", "record_id", rec.ID, "err", err)
			if rt.Cards != nil {
				_, _ = rt.Cards.SendText(bg, action.ChatID, "", rec.LarkThreadID, "取消失败："+apperr.From(err).Message)
			}
		}
	}()
	return &CardActionResponse{
		ToastType: "success",
		Toast:     "正在取消该确认",
		CardJSON:  cardJSON,
	}, nil
}

func (h *Handler) submitHitlCard(ctx context.Context, rt *AppRuntime, user domain.User, rec *turn.InputRecord, action CardAction) (*CardActionResponse, error) {
	decision, err := DecisionFromCardForm(&rec.Request, action.FormValue)
	if err != nil {
		return &CardActionResponse{ToastType: "error", Toast: err.Error()}, nil
	}
	agent, err := h.opts.Agents.Get(ctx, rec.AgentID)
	if err != nil {
		return &CardActionResponse{ToastType: "error", Toast: "该 Agent 当前不可用"}, nil
	}
	in, err := h.opts.Inputs.ClaimInputRequest(ctx, user.ID, turn.SourceLark, rec.ID, decision)
	if err != nil {
		return &CardActionResponse{ToastType: "error", Toast: apperr.From(err).Message}, nil
	}
	summary := turn.DecisionSummary(&rec.Request, &decision)
	answer := "**已提交你的决定**\n\n" + summary + "\n\nAgent 正在继续处理，结果会出现在新的消息卡片中。"
	cardJSON := ""
	if raw, err := BuildCard(CardSpec{
		Title:   displayAgentName(agent),
		Summary: "已提交，正在继续",
		Answer:  answer,
	}); err == nil {
		cardJSON = raw
	}
	target := larkTurnTarget{
		ChatID:    action.ChatID,
		ThreadID:  rec.LarkThreadID,
		MessageID: action.MessageID,
	}
	if in.LarkMessageID == "" {
		in.LarkMessageID = action.MessageID
	}
	webURL := ""
	if h.opts.BaseURL != "" && in.ConversationID != "" {
		webURL = strings.TrimRight(h.opts.BaseURL, "/") + "/?conversation=" + url.QueryEscape(in.ConversationID)
	}
	go func() {
		if err := h.runInputTurn(context.Background(), rt, target, user, agent, in, webURL); err != nil {
			h.opts.Logger.Warn("lark: resume hitl task failed",
				"record_id", rec.ID, "conversation_id", in.ConversationID, "err", err)
		}
	}()
	return &CardActionResponse{
		ToastType: "success",
		Toast:     "已提交，Agent 正在继续",
		CardJSON:  cardJSON,
	}, nil
}
