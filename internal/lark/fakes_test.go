package lark

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
}

// ---------- card API fake ----------

type cardCall struct {
	Op        string
	CardID    string
	ElementID string
	Content   string
	Seq       int
	Settings  string
	ChatID    string
	ReplyTo   string
	ThreadID  string
	Text      string
}

type fakeCard struct {
	mu            sync.Mutex
	calls         []cardCall
	createErr     error
	sendErr       error
	updateErr     error
	updateErrOnce error
	batchErr      error
	elementErr    error
	settingsErr   error
	textErr       error
	failUpdateOn  int // fail the nth (1-based) element update; 0 disables
	cardID        string
}

func (f *fakeCard) record(c cardCall) {
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
}

func (f *fakeCard) snapshot() []cardCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]cardCall(nil), f.calls...)
}

func (f *fakeCard) callsOf(op string) []cardCall {
	var out []cardCall
	for _, c := range f.snapshot() {
		if c.Op == op {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeCard) CreateCard(_ context.Context, cardJSON string) (string, error) {
	f.record(cardCall{Op: "create", Content: cardJSON})
	if f.createErr != nil {
		return "", f.createErr
	}
	if f.cardID != "" {
		return f.cardID, nil
	}
	return "card_1", nil
}

func (f *fakeCard) SendCard(_ context.Context, chatID, replyTo, threadID, cardID string) (string, error) {
	f.record(cardCall{Op: "send_card", ChatID: chatID, ReplyTo: replyTo, ThreadID: threadID, CardID: cardID})
	if f.sendErr != nil {
		return "", f.sendErr
	}
	return "om_card_1", nil
}

func (f *fakeCard) UpdateElement(_ context.Context, cardID, elementID, content string, seq int) error {
	f.record(cardCall{Op: "update_element", CardID: cardID, ElementID: elementID, Content: content, Seq: seq})
	if f.updateErr != nil {
		return f.updateErr
	}
	if f.updateErrOnce != nil {
		err := f.updateErrOnce
		f.updateErrOnce = nil
		return err
	}
	if f.failUpdateOn > 0 && len(f.callsOf("update_element")) >= f.failUpdateOn {
		return errors.New("lark cardkit.content: code=403 msg=permission denied")
	}
	return nil
}

func (f *fakeCard) UpdateCardElement(_ context.Context, cardID, elementID, elementJSON string, seq int) error {
	f.record(cardCall{Op: "update_card_element", CardID: cardID, ElementID: elementID, Content: elementJSON, Seq: seq})
	if f.elementErr != nil {
		return f.elementErr
	}
	return nil
}

func (f *fakeCard) BatchUpdateCard(_ context.Context, cardID, actionsJSON string, seq int) error {
	f.record(cardCall{Op: "batch_update", CardID: cardID, Content: actionsJSON, Seq: seq})
	if f.batchErr != nil {
		return f.batchErr
	}
	return nil
}

func (f *fakeCard) UpdateSettings(_ context.Context, cardID, settings string, seq int) error {
	f.record(cardCall{Op: "update_settings", CardID: cardID, Settings: settings, Seq: seq})
	if f.settingsErr != nil {
		return f.settingsErr
	}
	return nil
}

func (f *fakeCard) SendText(_ context.Context, chatID, replyTo, threadID, text string) (string, error) {
	f.record(cardCall{Op: "send_text", ChatID: chatID, ReplyTo: replyTo, ThreadID: threadID, Text: text})
	if f.textErr != nil {
		return "", f.textErr
	}
	return "om_text_1", nil
}

// ---------- turn runner fake ----------

type fakeRunner struct {
	mu      sync.Mutex
	inputs  []turn.Input
	result  turn.Result
	err     error
	emit    func(ctx context.Context, sink turn.Sink)
	blocked bool // wait for ctx cancellation (for /cancel)
	gate    chan struct{}
}

func (f *fakeRunner) Run(ctx context.Context, in turn.Input, sink turn.Sink) (turn.Result, error) {
	f.mu.Lock()
	f.inputs = append(f.inputs, in)
	f.mu.Unlock()
	if f.emit != nil {
		f.emit(ctx, sink)
	}
	if gate := f.currentGate(); gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
		}
	}
	if f.blocked {
		<-ctx.Done()
		return turn.Result{
			ConversationID: in.ConversationID,
			State:          turn.StateCanceled,
			StartedAt:      time.Now(),
			FinishedAt:     time.Now(),
		}, ctx.Err()
	}
	res := f.result
	if res.ConversationID == "" {
		res.ConversationID = in.ConversationID
	}
	if res.State == "" {
		res.State = turn.StateCompleted
	}
	if res.StartedAt.IsZero() {
		res.StartedAt = time.Now()
	}
	if res.FinishedAt.IsZero() {
		res.FinishedAt = time.Now()
	}
	return res, f.err
}

func (f *fakeRunner) currentGate() chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gate
}

func (f *fakeRunner) calls() []turn.Input {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]turn.Input(nil), f.inputs...)
}

// ---------- user / agent / conversation / event fakes ----------

// userUpsert records one UpsertBotUser call so tests can prove the three Lark
// identities are passed through unchanged and the resolved name is persisted.
type userUpsert struct {
	OpenID  string
	UnionID string
	UserID  string
	Name    string
}

type fakeUsers struct {
	mu    sync.Mutex
	users map[string]domain.User
	err   error
	calls []userUpsert
}

func (f *fakeUsers) UpsertBotUser(_ context.Context, openID, unionID, userID, name string) (domain.User, error) {
	openID = strings.TrimSpace(openID)
	unionID = strings.TrimSpace(unionID)
	userID = strings.TrimSpace(userID)
	name = strings.TrimSpace(name)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, userUpsert{OpenID: openID, UnionID: unionID, UserID: userID, Name: name})
	if f.err != nil {
		return domain.User{}, f.err
	}
	key := firstNonEmpty(unionID, openID, userID)
	if f.users == nil {
		f.users = make(map[string]domain.User)
	}
	if u, ok := f.users[key]; ok {
		if name != "" {
			u.Name = name
		}
		if openID != "" {
			u.LarkOpenID = openID
		}
		if unionID != "" {
			u.LarkUnionID = unionID
		}
		if userID != "" {
			u.LarkUserID = userID
		}
		f.users[key] = u
		return u, nil
	}
	if name == "" {
		// Mirrors auth.UpsertBotUser: fall back to union id, then user id,
		// then open id.
		name = firstNonEmpty(unionID, userID, openID)
	}
	if name == "" {
		name = "Lark 用户"
	}
	u := domain.User{
		ID:          "u_" + firstNonEmpty(openID, unionID, userID),
		LarkOpenID:  openID,
		LarkUnionID: unionID,
		LarkUserID:  userID,
		Name:        name,
		Role:        domain.RoleMember,
		Source:      domain.SourceLark,
		Status:      "active",
		CreatedAt:   domain.Now(),
	}
	f.users[key] = u
	return u, nil
}

// upserts returns every recorded UpsertBotUser call in order.
func (f *fakeUsers) upserts() []userUpsert {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]userUpsert(nil), f.calls...)
}

// stored returns the user row last written for one identity.
func (f *fakeUsers) stored(key string) (domain.User, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[key]
	return u, ok
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

type fakeAgents struct {
	mu     sync.Mutex
	agents []domain.Agent
	def    string
	err    error
	gets   []string
}

func (f *fakeAgents) Get(_ context.Context, id string) (domain.Agent, error) {
	f.mu.Lock()
	f.gets = append(f.gets, id)
	f.mu.Unlock()
	if f.err != nil {
		return domain.Agent{}, f.err
	}
	for _, a := range f.agents {
		if a.ID == id {
			return a, nil
		}
	}
	return domain.Agent{}, fmt.Errorf("agent %q not found", id)
}

func (f *fakeAgents) List(context.Context) ([]domain.Agent, error) {
	if f.err != nil {
		return nil, f.err
	}
	return append([]domain.Agent(nil), f.agents...), nil
}

func (f *fakeAgents) DefaultAgent(context.Context) (domain.Agent, error) {
	if f.err != nil {
		return domain.Agent{}, f.err
	}
	if f.def != "" {
		for _, a := range f.agents {
			if a.ID == f.def {
				return a, nil
			}
		}
	}
	if len(f.agents) == 0 {
		return domain.Agent{}, errors.New("no agents configured")
	}
	return f.agents[0], nil
}

type fakeConversations struct {
	mu         sync.Mutex
	convs      []domain.Conversation
	bindings   map[string]domain.LarkChatBinding
	archived   []string
	created    []domain.Conversation
	updated    []string
	switches   []string
	activeErr  error
	createErr  error
	listErr    error
	archiveErr error
	switchErr  error
	updateErrs int
}

func conversationKey(appID, chatID string) string { return appID + "|" + chatID }

// sortConversations orders newest first, matching ActiveConversation's SQL.
func sortConversations(convs []domain.Conversation) {
	sort.SliceStable(convs, func(i, j int) bool {
		if !convs[i].UpdatedAt.Equal(convs[j].UpdatedAt) {
			return convs[i].UpdatedAt.After(convs[j].UpdatedAt)
		}
		if !convs[i].CreatedAt.Equal(convs[j].CreatedAt) {
			return convs[i].CreatedAt.After(convs[j].CreatedAt)
		}
		return convs[i].ID > convs[j].ID
	})
}

func (f *fakeConversations) ActiveConversation(_ context.Context, appID, chatID, agentID string) (domain.Conversation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.activeErr != nil {
		return domain.Conversation{}, f.activeErr
	}
	matches := make([]domain.Conversation, 0)
	for _, c := range f.convs {
		if c.LarkAppID != appID || c.LarkChatID != chatID || c.State != "active" {
			continue
		}
		if agentID != "" && c.AgentID != agentID {
			continue
		}
		matches = append(matches, c)
	}
	sortConversations(matches)
	if len(matches) > 0 {
		return matches[0], nil
	}
	return domain.Conversation{}, errors.New("not found")
}

func (f *fakeConversations) ListRecentConversations(_ context.Context, appID, chatID, agentID string, limit int) ([]domain.Conversation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]domain.Conversation, 0)
	for _, c := range f.convs {
		if c.LarkAppID != appID || c.LarkChatID != chatID {
			continue
		}
		if agentID != "" && c.AgentID != agentID {
			continue
		}
		out = append(out, c)
	}
	sortConversations(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeConversations) CreateConversation(_ context.Context, c domain.Conversation) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createErr != nil {
		return f.createErr
	}
	f.convs = append(f.convs, c)
	f.created = append(f.created, c)
	return nil
}

func (f *fakeConversations) ArchiveConversation(_ context.Context, conversationID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.archived = append(f.archived, conversationID)
	for i := range f.convs {
		if f.convs[i].ID == conversationID {
			f.convs[i].State = "archived"
			f.convs[i].UpdatedAt = domain.Now()
		}
	}
	return nil
}

func (f *fakeConversations) ArchiveActiveConversations(_ context.Context, appID, chatID, agentID string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.archiveErr != nil {
		return 0, f.archiveErr
	}
	now := domain.Now()
	n := 0
	for i := range f.convs {
		c := &f.convs[i]
		if c.LarkAppID != appID || c.LarkChatID != chatID || c.State != "active" {
			continue
		}
		if agentID != "" && c.AgentID != agentID {
			continue
		}
		c.State = "archived"
		c.UpdatedAt = now
		f.archived = append(f.archived, c.ID)
		n++
	}
	return n, nil
}

func (f *fakeConversations) ActivateConversationInChat(_ context.Context, appID, chatID, agentID, conversationID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.switchErr != nil {
		return false, f.switchErr
	}
	idx := -1
	for i := range f.convs {
		c := &f.convs[i]
		if c.ID != conversationID {
			continue
		}
		if c.LarkAppID != appID || c.LarkChatID != chatID || c.AgentID != agentID {
			return false, nil
		}
		idx = i
		break
	}
	if idx < 0 {
		return false, nil
	}
	now := domain.Now()
	for i := range f.convs {
		c := &f.convs[i]
		if i == idx || c.LarkAppID != appID || c.LarkChatID != chatID || c.AgentID != agentID || c.State != "active" {
			continue
		}
		c.State = "archived"
		c.UpdatedAt = now
		f.archived = append(f.archived, c.ID)
	}
	f.convs[idx].State = "active"
	// Mirror the repo: the target sorts strictly above just-archived siblings.
	f.convs[idx].UpdatedAt = now.Add(time.Millisecond)
	f.switches = append(f.switches, conversationID)
	return true, nil
}

func (f *fakeConversations) UpdateA2AState(_ context.Context, conversationID, _, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updated = append(f.updated, conversationID)
	return nil
}

func (f *fakeConversations) GetBinding(_ context.Context, appID, chatID string) (domain.LarkChatBinding, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b, ok := f.bindings[conversationKey(appID, chatID)]; ok {
		return b, nil
	}
	return domain.LarkChatBinding{}, errors.New("no binding")
}

func (f *fakeConversations) SetBindingAgent(_ context.Context, appID, chatID, userID, agentID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bindings == nil {
		f.bindings = make(map[string]domain.LarkChatBinding)
	}
	f.bindings[conversationKey(appID, chatID)] = domain.LarkChatBinding{
		ID: "lcb_1", LarkAppID: appID, ChatID: chatID, UserID: userID, AgentID: agentID, UpdatedAt: domain.Now(),
	}
	return nil
}

func (f *fakeConversations) DeleteBinding(_ context.Context, appID, chatID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.bindings, conversationKey(appID, chatID))
	return nil
}

type fakeEvents struct {
	mu     sync.Mutex
	seen   map[string]bool
	err    error
	keys   []string
	prunes int
}

func (f *fakeEvents) Mark(_ context.Context, key, _, _ string, _ time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return false, f.err
	}
	f.keys = append(f.keys, key)
	if f.seen == nil {
		f.seen = make(map[string]bool)
	}
	if f.seen[key] {
		return false, nil
	}
	f.seen[key] = true
	return true, nil
}

func (f *fakeEvents) Prune(context.Context) (int64, error) {
	f.mu.Lock()
	f.prunes++
	f.mu.Unlock()
	return 0, nil
}

func (f *fakeEvents) pruneCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.prunes
}

// ---------- long-connection fakes ----------

type fakeWSFactory struct {
	mu    sync.Mutex
	conns []*fakeWSConn
}

func (f *fakeWSFactory) New(appID, appSecret string, d *dispatcher.EventDispatcher) wsConn {
	c := &fakeWSConn{appID: appID, disp: d, started: make(chan struct{})}
	f.mu.Lock()
	f.conns = append(f.conns, c)
	f.mu.Unlock()
	return c
}

func (f *fakeWSFactory) last() *fakeWSConn {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.conns) == 0 {
		return nil
	}
	return f.conns[len(f.conns)-1]
}

func (f *fakeWSFactory) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.conns)
}

type fakeWSConn struct {
	appID   string
	disp    *dispatcher.EventDispatcher
	started chan struct{}
	once    sync.Once

	mu             sync.Mutex
	closed         bool
	onReady        func()
	onError        func(error)
	onDisconnected func()
	onReconnecting func()
	onReconnected  func()
}

func (c *fakeWSConn) Start(ctx context.Context) error {
	c.once.Do(func() { close(c.started) })
	<-ctx.Done()
	return ctx.Err()
}

func (c *fakeWSConn) Close() {
	c.mu.Lock()
	c.closed = true
	cb := c.onDisconnected
	c.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (c *fakeWSConn) SetOnReady(f func()) {
	c.mu.Lock()
	c.onReady = f
	c.mu.Unlock()
}

func (c *fakeWSConn) SetOnError(f func(error)) {
	c.mu.Lock()
	c.onError = f
	c.mu.Unlock()
}

func (c *fakeWSConn) SetOnDisconnected(f func()) {
	c.mu.Lock()
	c.onDisconnected = f
	c.mu.Unlock()
}

func (c *fakeWSConn) SetOnReconnecting(f func()) {
	c.mu.Lock()
	c.onReconnecting = f
	c.mu.Unlock()
}

func (c *fakeWSConn) SetOnReconnected(f func()) {
	c.mu.Lock()
	c.onReconnected = f
	c.mu.Unlock()
}

func (c *fakeWSConn) fireReady() {
	c.mu.Lock()
	f := c.onReady
	c.mu.Unlock()
	if f != nil {
		f()
	}
}

func (c *fakeWSConn) fireError(err error) {
	c.mu.Lock()
	f := c.onError
	c.mu.Unlock()
	if f != nil {
		f(err)
	}
}

func (c *fakeWSConn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// ---------- fake Lark OpenAPI server ----------

type sentMessage struct {
	ReceiveIDType string
	ReceiveID     string
	MsgType       string
	Content       string
}

type fakeLarkServer struct {
	*httptest.Server

	mu           sync.Mutex
	tokens       int
	botInfos     int
	messages     []sentMessage
	cardCreates  int
	cardContents []string
	cardElements []string
	cardSettings []string
	failToken    bool
	failBotInfo  bool
	failMessages bool
	failCard     bool
	cardID       string
}

func newFakeLarkServer(t *testing.T) *fakeLarkServer {
	t.Helper()
	f := &fakeLarkServer{cardID: "card_fake_1"}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.tokens++
		fail := f.failToken
		f.mu.Unlock()
		if fail {
			writeJSONBody(w, map[string]any{"code": 10003, "msg": "invalid app_id or app_secret"})
			return
		}
		writeJSONBody(w, map[string]any{"code": 0, "msg": "ok", "tenant_access_token": "t-fake", "expire": 7200})
	})
	mux.HandleFunc("GET /open-apis/bot/v3/info", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.botInfos++
		fail := f.failBotInfo
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer t-fake" {
			writeJSONBody(w, map[string]any{"code": 99991663, "msg": "invalid access token"})
			return
		}
		if fail {
			writeJSONBody(w, map[string]any{"code": 10003, "msg": "bot not enabled"})
			return
		}
		writeJSONBody(w, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"bot": map[string]any{
			"activate_status": 2, "app_name": "A2A Test Bot", "open_id": "ou_bot_test", "avatar_url": "",
		}}})
	})
	mux.HandleFunc("POST /open-apis/im/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ReceiveID string `json:"receive_id"`
			MsgType   string `json:"msg_type"`
			Content   string `json:"content"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.messages = append(f.messages, sentMessage{
			ReceiveIDType: r.URL.Query().Get("receive_id_type"),
			ReceiveID:     body.ReceiveID,
			MsgType:       body.MsgType,
			Content:       body.Content,
		})
		fail := f.failMessages
		f.mu.Unlock()
		if fail {
			writeJSONBody(w, map[string]any{"code": 230002, "msg": "bot is not in the chat"})
			return
		}
		writeJSONBody(w, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"message_id": "om_sent_1"}})
	})
	mux.HandleFunc("POST /open-apis/im/v1/messages/{messageID}/reply", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MsgType string `json:"msg_type"`
			Content string `json:"content"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.messages = append(f.messages, sentMessage{
			ReceiveIDType: "reply:" + r.PathValue("messageID"),
			MsgType:       body.MsgType,
			Content:       body.Content,
		})
		fail := f.failMessages
		f.mu.Unlock()
		if fail {
			writeJSONBody(w, map[string]any{"code": 230002, "msg": "bot is not in the chat"})
			return
		}
		writeJSONBody(w, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"message_id": "om_reply_1"}})
	})
	mux.HandleFunc("POST /open-apis/cardkit/v1/cards", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.cardCreates++
		fail := f.failCard
		cardID := f.cardID
		f.mu.Unlock()
		if fail {
			writeJSONBody(w, map[string]any{"code": 230099, "msg": "permission denied: cardkit:card:write"})
			return
		}
		writeJSONBody(w, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"card_id": cardID}})
	})
	mux.HandleFunc("PUT /open-apis/cardkit/v1/cards/{cardID}/elements/{elementID}/content", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Content  string `json:"content"`
			Sequence int    `json:"sequence"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.cardContents = append(f.cardContents, fmt.Sprintf("%d:%s", body.Sequence, body.Content))
		fail := f.failCard
		f.mu.Unlock()
		if fail {
			writeJSONBody(w, map[string]any{"code": 230099, "msg": "permission denied"})
			return
		}
		writeJSONBody(w, map[string]any{"code": 0, "msg": "ok"})
	})
	mux.HandleFunc("PUT /open-apis/cardkit/v1/cards/{cardID}/elements/{elementID}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Element  string `json:"element"`
			Sequence int    `json:"sequence"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.cardElements = append(f.cardElements, fmt.Sprintf("%d:%s:%s", body.Sequence, r.PathValue("elementID"), body.Element))
		fail := f.failCard
		f.mu.Unlock()
		if fail {
			writeJSONBody(w, map[string]any{"code": 230099, "msg": "permission denied"})
			return
		}
		writeJSONBody(w, map[string]any{"code": 0, "msg": "ok"})
	})
	mux.HandleFunc("PATCH /open-apis/cardkit/v1/cards/{cardID}/settings", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Settings string `json:"settings"`
			Sequence int    `json:"sequence"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.cardSettings = append(f.cardSettings, fmt.Sprintf("%d:%s", body.Sequence, body.Settings))
		fail := f.failCard
		f.mu.Unlock()
		if fail {
			writeJSONBody(w, map[string]any{"code": 230099, "msg": "permission denied"})
			return
		}
		writeJSONBody(w, map[string]any{"code": 0, "msg": "ok"})
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Server.Close)
	return f
}

func writeJSONBody(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeLarkServer) counts() (tokens, botInfos, cards int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokens, f.botInfos, f.cardCreates
}

func (f *fakeLarkServer) sent() []sentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentMessage(nil), f.messages...)
}

func (f *fakeLarkServer) contents() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cardContents...)
}

func (f *fakeLarkServer) elements() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cardElements...)
}

func (f *fakeLarkServer) settings() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cardSettings...)
}

// encryptLarkPayload mirrors the platform's AES-256-CBC event encryption so the
// webhook tests exercise signature verification and decryption for real.
func encryptLarkPayload(t *testing.T, encryptKey, plaintext string) string {
	t.Helper()
	key := sha256.Sum256([]byte(encryptKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	iv := make([]byte, aes.BlockSize)
	if _, err := rand.Read(iv); err != nil {
		t.Fatal(err)
	}
	pad := aes.BlockSize - len(plaintext)%aes.BlockSize
	padded := make([]byte, len(plaintext)+pad)
	copy(padded, plaintext)
	for i := len(plaintext); i < len(padded); i++ {
		padded[i] = byte(pad)
	}
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
	return base64.StdEncoding.EncodeToString(append(iv, out...))
}
