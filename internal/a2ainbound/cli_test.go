package a2ainbound

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func runA2ACLI(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "a2a", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("a2a %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func TestOfficialA2ACLI(t *testing.T) {
	if _, err := exec.LookPath("a2a"); err != nil {
		t.Skip("a2a CLI not installed")
	}
	env := newTestEnv(t)
	cardURL := env.cardURL(env.agent.ID)
	auth := "Bearer " + userToken

	card := runA2ACLI(t, "card", "get", "-a", cardURL, "--auth", auth, "-o", "json")
	if !strings.Contains(card, env.agent.Name) {
		t.Fatalf("card output:\n%s", card)
	}

	sent := runA2ACLI(t, "send", "-a", cardURL, "--auth", auth, "-o", "json", "echo")
	var envelope struct {
		Task struct {
			ID     string `json:"id"`
			Status struct {
				State string `json:"state"`
			} `json:"status"`
		} `json:"task"`
	}
	if err := json.Unmarshal([]byte(sent), &envelope); err != nil {
		t.Fatalf("decode send output %q: %v", sent, err)
	}
	task := envelope.Task
	if task.ID == "" || task.Status.State != "TASK_STATE_COMPLETED" {
		t.Fatalf("send task = %+v; output:\n%s", task, sent)
	}
	textOut := runA2ACLI(t, "send", "-a", cardURL, "--auth", auth, "echo")
	if !strings.Contains(textOut, "hello") {
		t.Fatalf("text output:\n%s", textOut)
	}

	list := runA2ACLI(t, "task", "list", "-a", cardURL, "--auth", auth, "-o", "json")
	if !strings.Contains(list, task.ID) {
		t.Fatalf("task list missing %s:\n%s", task.ID, list)
	}

	stream := runA2ACLI(t, "send", "-a", cardURL, "--auth", auth, "--stream", "-o", "jsonl", "echo")
	if !strings.Contains(stream, "TASK_STATE_COMPLETED") || !strings.Contains(stream, "hub-answer") {
		t.Fatalf("stream output:\n%s", stream)
	}

	again := runA2ACLI(t, "task", "get", "-a", cardURL, "--auth", auth, "-o", "json", task.ID)
	if !strings.Contains(again, task.ID) {
		t.Fatalf("task get output:\n%s", again)
	}

	waiting := runA2ACLI(t, "send", "-a", cardURL, "--auth", auth, "-o", "json", "input")
	var waitingEnvelope struct {
		Task struct {
			ID     string `json:"id"`
			Status struct {
				State string `json:"state"`
			} `json:"status"`
		} `json:"task"`
	}
	if err := json.Unmarshal([]byte(waiting), &waitingEnvelope); err != nil {
		t.Fatalf("decode input-required output %q: %v", waiting, err)
	}
	if waitingEnvelope.Task.Status.State != "TASK_STATE_INPUT_REQUIRED" {
		t.Fatalf("waiting task = %+v", waitingEnvelope.Task)
	}
	resumed := runA2ACLI(t, "send", "-a", cardURL, "--auth", auth, "-o", "json",
		"--task-id", waitingEnvelope.Task.ID, "Beijing")
	if !strings.Contains(resumed, "TASK_STATE_COMPLETED") || !strings.Contains(resumed, "Beijing weather is sunny") {
		t.Fatalf("resumed output:\n%s", resumed)
	}
}
