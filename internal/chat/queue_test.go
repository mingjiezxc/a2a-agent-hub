package chat_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/chat"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// TestQueueDecisionJumpsAheadOfQueuedOrdinaryMessage verifies that an
// ordinary message queued behind a slow HITL-pausing turn waits through the
// pause, while the submitted decision (priority 0) jumps ahead of it.
func TestQueueDecisionJumpsAheadOfQueuedOrdinaryMessage(t *testing.T) {
	agent := newHITLFixture(t)
	env := newTestEnv(t, agent.url)
	conv := env.createConversation()
	ctx := context.Background()

	pauseDone := make(chan struct {
		res turn.Result
		err error
	}, 1)
	go func() {
		res, err := env.svc.Run(ctx, turn.Input{
			UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
			Text: "hitl_slow hitl_approval", Source: turn.SourceWeb,
		}, &collectSink{})
		pauseDone <- struct {
			res turn.Result
			err error
		}{res, err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(env.svc.RunningTurns()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}

	// Enqueue an ordinary non-interactive message while the pause turn runs.
	ordinary := make(chan turn.Result, 1)
	go func() {
		r, _ := env.svc.Run(ctx, turn.Input{
			UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
			Text: "普通消息", Source: turn.SourceMCP,
		}, turn.NoopSink{})
		ordinary <- r
	}()
	for {
		dto, _, err := env.svc.GetConversation(ctx, env.user.ID, conv.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if len(dto.QueuedTurns) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("ordinary message was not queued behind the running turn")
		}
		time.Sleep(5 * time.Millisecond)
	}

	var paused turn.Result
	select {
	case out := <-pauseDone:
		if out.err != nil || out.res.State != turn.StateInputRequired || out.res.Pending == nil {
			t.Fatalf("pause: res=%+v err=%v", out.res, out.err)
		}
		paused = out.res
	case <-time.After(5 * time.Second):
		t.Fatal("pause turn did not finish")
	}
	// The ordinary message must stay queued during the pause.
	time.Sleep(200 * time.Millisecond)
	if ids := env.svc.RunningTurns(); len(ids) != 0 {
		t.Fatalf("ordinary message ran during pause: %v", ids)
	}

	decision := turn.InputDecision{
		Kind:      turn.InputRequestToolApproval,
		Approvals: []turn.ToolApprovalDecision{{ID: "tool-1", Approved: true}},
	}
	in, err := env.svc.ClaimInputRequest(ctx, env.user.ID, turn.SourceWeb, paused.Pending.RecordID, decision)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	finalDone := make(chan turn.Result, 1)
	go func() {
		r, _ := env.svc.Run(ctx, in, turn.NoopSink{})
		finalDone <- r
	}()
	select {
	case final := <-finalDone:
		if final.State != turn.StateCompleted {
			t.Fatalf("decision result = %+v", final)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("decision turn did not run")
	}
	select {
	case ordinaryRes := <-ordinary:
		if ordinaryRes.State != turn.StateCompleted {
			t.Fatalf("ordinary result = %+v", ordinaryRes)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ordinary message did not run after decision")
	}
	texts := agent.texts()
	if len(texts) < 3 || !strings.Contains(texts[1], "已批准工具：kubectl_apply") || texts[2] != "普通消息" {
		t.Fatalf("agent received order = %v", texts)
	}
}

// TestQueueApprovedNoteFollowUp verifies that an all-approved tool decision
// with a note sends the note as an automatic follow-up turn after the decision,
// while a rejected note rides in rejection_reason.
func TestQueueApprovedNoteFollowUp(t *testing.T) {
	agent := newHITLFixture(t)
	env := newTestEnv(t, agent.url)
	conv := env.createConversation()
	ctx := context.Background()

	res, err := env.svc.Run(ctx, turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
		Text: "please hitl_approval", Source: turn.SourceWeb,
	}, &collectSink{})
	if err != nil || res.Pending == nil {
		t.Fatalf("pause: res=%+v err=%v", res, err)
	}
	decision := turn.InputDecision{
		Kind:      turn.InputRequestToolApproval,
		Approvals: []turn.ToolApprovalDecision{{ID: "tool-1", Approved: true}},
		Note:      "请先灰度\n再全量",
	}
	in, err := env.svc.ClaimInputRequest(ctx, env.user.ID, turn.SourceWeb, res.Pending.RecordID, decision)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if !strings.Contains(in.Text, "备注：请先灰度\n再全量") {
		t.Fatalf("summary note = %q", in.Text)
	}
	final, err := env.svc.Run(ctx, in, &collectSink{})
	if err != nil || final.State != turn.StateCompleted {
		t.Fatalf("decision run: %+v err=%v", final, err)
	}
	deadline := time.Now().Add(10 * time.Second)
	var followUp string
	for {
		texts := agent.texts()
		for _, text := range texts {
			if strings.HasPrefix(text, "确认备注：") {
				followUp = text
			}
		}
		if followUp != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("follow-up never reached agent: %v", texts)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if followUp != "确认备注：请先灰度\n再全量" {
		t.Fatalf("follow-up text = %q", followUp)
	}
	// The decision message itself carries the summary including the note.
	texts := agent.texts()
	if len(texts) < 2 || !strings.Contains(texts[len(texts)-2], "备注：请先灰度") {
		t.Fatalf("decision message = %v", texts)
	}
	_, messages, err := env.svc.GetConversation(ctx, env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	foundNote := false
	for _, m := range messages {
		if m.Role == "user" && strings.HasPrefix(m.Content, "确认备注：") {
			foundNote = true
		}
	}
	if !foundNote {
		t.Fatalf("follow-up user message missing: %+v", messages)
	}
}

// TestQueueSerializesSameConversation verifies that two messages queued on one
// conversation run one after another in FIFO order while their submit calls
// return only after their own turn finishes.
func TestQueueSerializesSameConversation(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	type outcome struct {
		text string
		err  error
	}
	first := make(chan outcome, 1)
	second := make(chan outcome, 1)
	go func() {
		res, err := env.svc.Run(context.Background(), turn.Input{
			UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
			Text: "delayed one", Source: turn.SourceWeb,
		}, turn.NoopSink{})
		first <- outcome{res.Text, err}
	}()
	// Wait until the first turn is actually running before queuing the second.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(env.svc.RunningTurns()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	go func() {
		res, err := env.svc.Run(context.Background(), turn.Input{
			UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
			Text: "delayed two", Source: turn.SourceWeb,
		}, turn.NoopSink{})
		second <- outcome{res.Text, err}
	}()

	// While the first is running the second must be visible as queued.
	for {
		dto, _, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
		if err != nil {
			t.Fatalf("get conversation: %v", err)
		}
		if len(dto.QueuedTurns) == 1 {
			if dto.QueuedTurns[0].QueuePosition != 1 || dto.QueuedTurns[0].Text != "delayed two" {
				t.Fatalf("queued turn = %+v", dto.QueuedTurns[0])
			}
			if dto.ActiveTurn == nil || dto.ActiveTurn.Text != "delayed one" {
				t.Fatalf("active turn = %+v", dto.ActiveTurn)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("second turn was never queued: %+v", dto)
		}
		time.Sleep(5 * time.Millisecond)
	}

	out1 := <-first
	if out1.err != nil || !strings.Contains(out1.text, "delayed answer") {
		t.Fatalf("first = %+v", out1)
	}
	out2 := <-second
	if out2.err != nil || !strings.Contains(out2.text, "delayed answer") {
		t.Fatalf("second = %+v", out2)
	}

	texts := agentSrv.receivedTexts()
	if len(texts) < 2 || texts[0] != "delayed one" || texts[1] != "delayed two" {
		t.Fatalf("agent received order = %v", texts)
	}
	// Both turns persisted in order with a single running slot overall.
	var running int
	if err := env.db.QueryRow(`SELECT COUNT(*) FROM turns WHERE conversation_id = ? AND state = 'running'`, conv.ID).Scan(&running); err != nil {
		t.Fatalf("count running: %v", err)
	}
	if running != 0 {
		t.Fatalf("running turns = %d", running)
	}
	_, messages, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	if len(messages) != 4 || messages[0].Content != "delayed one" || messages[1].Content != "delayed two" ||
		messages[2].Content != "delayed answer" || messages[3].Content != "delayed answer" {
		t.Fatalf("persisted messages = %+v", messages)
	}
}

// TestQueueCancelsQueuedTurn verifies that a queued turn can be canceled
// before it starts, the queue continues with the next entry, and ownership is
// enforced.
func TestQueueCancelsQueuedTurn(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	firstDone := make(chan turn.Result, 1)
	go func() {
		res, _ := env.svc.Run(context.Background(), turn.Input{
			UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
			Text: "slow first", Source: turn.SourceWeb,
		}, turn.NoopSink{})
		firstDone <- res
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(env.svc.RunningTurns()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}

	queuedRes := make(chan turn.Result, 1)
	go func() {
		res, _ := env.svc.Run(context.Background(), turn.Input{
			UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
			Text: "delayed queued", Source: turn.SourceWeb,
		}, turn.NoopSink{})
		queuedRes <- res
	}()
	var queuedID string
	for {
		dto, _, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if len(dto.QueuedTurns) == 1 {
			queuedID = dto.QueuedTurns[0].TurnID
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("queued turn never appeared")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if ok, err := env.svc.CancelTurn(context.Background(), env.other.ID, queuedID); err == nil || ok {
		t.Fatalf("foreign cancel = %v/%v, want not found", ok, err)
	}
	if ok, err := env.svc.CancelTurn(context.Background(), env.user.ID, queuedID); err != nil || !ok {
		t.Fatalf("cancel queued = %v/%v", ok, err)
	}
	if ok, err := env.svc.CancelTurn(context.Background(), env.user.ID, queuedID); err != nil || ok {
		t.Fatalf("repeat cancel = %v/%v", ok, err)
	}
	select {
	case res := <-queuedRes:
		if res.State != turn.StateCanceled {
			t.Fatalf("queued result = %+v", res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled queued waiter did not finish")
	}
	// The slow running turn is still controlled by its own cancel.
	running := env.svc.RunningTurns()
	if len(running) != 1 {
		t.Fatalf("running = %v", running)
	}
	if ok, err := env.svc.CancelTurn(context.Background(), env.user.ID, running[0]); err != nil || !ok {
		t.Fatalf("cancel running = %v/%v", ok, err)
	}
	select {
	case <-firstDone:
	case <-time.After(5 * time.Second):
		t.Fatal("running did not finish")
	}
	dto, _, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("get after: %v", err)
	}
	if dto.ActiveTurn != nil || len(dto.QueuedTurns) != 0 {
		t.Fatalf("queue not empty: active=%+v queued=%+v", dto.ActiveTurn, dto.QueuedTurns)
	}
}

// TestQueueRunsDifferentConversationsInParallel proves the per-conversation
// scope: two slow conversations overlap rather than serialize globally.
func TestQueueRunsDifferentConversationsInParallel(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	convA := env.createConversation()
	convB := env.createConversation()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	doneA := make(chan time.Time, 1)
	doneB := make(chan time.Time, 1)
	startA := make(chan struct{}, 1)
	startB := make(chan struct{}, 1)
	go func() {
		_, _ = env.svc.Run(ctx, turn.Input{UserID: env.user.ID, AgentID: env.agentID, ConversationID: convA.ID, Text: "slow A", Source: turn.SourceWeb}, turn.NoopSink{})
		doneA <- time.Now()
	}()
	go func() {
		_, _ = env.svc.Run(ctx, turn.Input{UserID: env.user.ID, AgentID: env.agentID, ConversationID: convB.ID, Text: "slow B", Source: turn.SourceWeb}, turn.NoopSink{})
		doneB <- time.Now()
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		ids := env.svc.RunningTurns()
		if len(ids) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("both conversations never ran in parallel: %v", ids)
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, id := range env.svc.RunningTurns() {
		_, _ = env.svc.CancelTurn(context.Background(), env.user.ID, id)
	}
	select {
	case <-doneA:
		startA <- struct{}{}
	case <-time.After(5 * time.Second):
		t.Fatal("A did not finish")
	}
	select {
	case <-doneB:
		startB <- struct{}{}
	case <-time.After(5 * time.Second):
		t.Fatal("B did not finish")
	}
}

// TestQueueDisconnectDoesNotCancelWebTurn verifies that closing the SSE
// subscription stops only streaming; the accepted turn still completes.
func TestQueueDisconnectDoesNotCancelWebTurn(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("POST", "/api/conversations/"+conv.ID+"/turns",
		strings.NewReader(`{"text":"slow disconnect"}`)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		env.withPrincipal(env.mux, env.user).ServeHTTP(rec, req)
		close(done)
	}()

	// Wait until the turn is accepted and running, then drop the connection.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(env.svc.RunningTurns()) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(env.svc.RunningTurns()) == 0 {
		t.Fatal("turn never started")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not return after client disconnect")
	}

	// The slow fixture streams one chunk and then waits until canceled, so if
	// the disconnect wrongly canceled the turn it would already be terminated.
	// Wait briefly and prove it is still registered as running.
	time.Sleep(300 * time.Millisecond)
	if ids := env.svc.RunningTurns(); len(ids) == 0 {
		t.Fatal("turn was canceled by the client disconnect")
	}
	var state string
	if err := env.db.QueryRow(`SELECT state FROM turns WHERE conversation_id = ?`, conv.ID).Scan(&state); err != nil {
		t.Fatalf("turn row: %v", err)
	}
	if state != "running" {
		t.Fatalf("turn state after disconnect = %q, want running", state)
	}
	if ok, err := env.svc.CancelTurn(context.Background(), env.user.ID, env.svc.RunningTurns()[0]); err != nil || !ok {
		t.Fatalf("explicit cancel after disconnect: %v/%v", ok, err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		if err := env.db.QueryRow(`SELECT state FROM turns WHERE conversation_id = ?`, conv.ID).Scan(&state); err == nil && state == "canceled" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("turn did not finish after explicit cancel: %q", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestQueueShutdownPersistsQueuedTurnsForRestart verifies that shutdown cancels
// the running turn but keeps queued rows in the database, and that a fresh
// service instance resumes them.
func TestQueueShutdownPersistsQueuedTurnsForRestart(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	first := make(chan turn.Result, 1)
	go func() {
		res, _ := env.svc.Run(context.Background(), turn.Input{
			UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
			Text: "slow shutdown", Source: turn.SourceWeb,
		}, turn.NoopSink{})
		first <- res
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(env.svc.RunningTurns()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	second := make(chan turn.Result, 1)
	go func() {
		res, _ := env.svc.Run(context.Background(), turn.Input{
			UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
			Text: "delayed resume", Source: turn.SourceWeb,
		}, turn.NoopSink{})
		second <- res
	}()
	var queuedTurnID string
	for {
		dto, _, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if len(dto.QueuedTurns) == 1 {
			queuedTurnID = dto.QueuedTurns[0].TurnID
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("second turn never queued")
		}
		time.Sleep(5 * time.Millisecond)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := env.svc.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("running turn did not finish on shutdown")
	}
	// The queued turn is still in the DB and a fresh service recovers it.
	var queued int
	if err := env.db.QueryRow(`SELECT COUNT(*) FROM turns WHERE conversation_id = ? AND state = 'queued'`, conv.ID).Scan(&queued); err != nil {
		t.Fatalf("count queued: %v", err)
	}
	if queued != 1 {
		t.Fatalf("queued rows after shutdown = %d", queued)
	}
	// Recover with a fresh service instance over the same DB and collaborators.
	restarted := chat.NewService(chat.Deps{
		DB: env.db, Agents: env.agents, Access: env.agents, A2A: env.factory,
		Usage: env.usage,
	})
	if err := restarted.Start(context.Background()); err != nil {
		t.Fatalf("restart service: %v", err)
	}
	deadline = time.Now().Add(10 * time.Second)
	for {
		var state string
		if err := env.db.QueryRow(`SELECT state FROM turns WHERE id = ?`, queuedTurnID).Scan(&state); err == nil && state == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("queued turn was not resumed after restart: state=%q", state)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Drain the waiter goroutine reference (old service waiter is irrelevant
	// after a process restart; the DB state is authoritative).
	_ = second
	shutdownCtx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	if err := restarted.Shutdown(shutdownCtx2); err != nil {
		t.Fatalf("restart shutdown: %v", err)
	}
}

// TestQueueRecoversInterruptedRunningTurn verifies that a running row left by a
// dead process is marked failed with a persisted interruption message on
// Start, while queued rows survive.
func TestQueueRecoversInterruptedRunningTurn(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	// Simulate a previous process that left one running turn behind.
	msgID := "msg_interrupted_user"
	if _, err := env.db.Exec(`INSERT INTO messages
		(id, conversation_id, role, content, parts_json, usage_json, tools_json, thoughts_json, created_at)
		VALUES (?,?,?,?,?,?,?,?,?)`, msgID, conv.ID, "user", "之前的问题", "[]", "", "[]", "", time.Now().UnixMilli()); err != nil {
		t.Fatalf("seed message: %v", err)
	}
	turnID := "tr_interrupted"
	if _, err := env.db.Exec(`INSERT INTO turns
		(id, conversation_id, user_id, agent_id, state, trace_id, task_id, context_id,
		 user_message_id, started_at, ended_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`, turnID, conv.ID, env.user.ID, env.agentID, "running",
		"trace-old", "task-old", "ctx-old", msgID, time.Now().UnixMilli()-1000, nil); err != nil {
		t.Fatalf("seed turn: %v", err)
	}

	restarted := chat.NewService(chat.Deps{
		DB: env.db, Agents: env.agents, Access: env.agents, A2A: env.factory, Usage: env.usage,
	})
	if err := restarted.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = restarted.Shutdown(ctx)
	})

	var state string
	if err := env.db.QueryRow(`SELECT state FROM turns WHERE id = ?`, turnID).Scan(&state); err != nil {
		t.Fatalf("turn state: %v", err)
	}
	if state != "failed" {
		t.Fatalf("interrupted turn state = %q, want failed", state)
	}
	_, messages, err := restarted.GetConversation(context.Background(), env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	found := false
	for _, m := range messages {
		if m.Role == "assistant" && strings.Contains(m.ErrorMessage, "服务重启") {
			found = true
		}
	}
	if !found {
		t.Fatalf("interruption message missing: %+v", messages)
	}
}

// TestQueueCallerCancelWhileQueued verifies that MCP/A2A-style synchronous
// callers that disconnect/expire while waiting cancel their own queued turn
// (Web SSE subscriptions do not, covered separately).
func TestQueueCallerCancelWhileQueued(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	// Hold the conversation with a slow Web turn.
	firstDone := make(chan turn.Result, 1)
	go func() {
		res, _ := env.svc.Run(context.Background(), turn.Input{
			UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
			Text: "slow holder", Source: turn.SourceWeb,
		}, turn.NoopSink{})
		firstDone <- res
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(env.svc.RunningTurns()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	ctx, cancel := context.WithCancel(context.Background())
	queuedDone := make(chan error, 1)
	go func() {
		_, err := env.svc.Run(ctx, turn.Input{
			UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
			Text: "delayed queued caller", Source: turn.SourceMCP,
		}, turn.NoopSink{})
		queuedDone <- err
	}()
	for {
		dto, _, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if len(dto.QueuedTurns) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("queued caller turn never appeared")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-queuedDone:
		if err == nil {
			t.Fatal("canceled queued caller must return an error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queued caller did not return after cancel")
	}
	dto, _, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(dto.QueuedTurns) != 0 {
		t.Fatalf("queued turn was not canceled: %+v", dto.QueuedTurns)
	}
	if ok, _ := env.svc.CancelTurn(context.Background(), env.user.ID, env.svc.RunningTurns()[0]); !ok {
		t.Fatal("holder cancel failed")
	}
	select {
	case <-firstDone:
	case <-time.After(5 * time.Second):
		t.Fatal("holder did not finish")
	}
}
