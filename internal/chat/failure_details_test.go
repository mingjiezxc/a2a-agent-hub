package chat

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

func TestFailureDetailsIncludesUpstreamDetail(t *testing.T) {
	code, message := failureDetails(fmt.Errorf("%w: boom", a2a.ErrTaskFailed), turn.StateFailed)
	if code != int(apperr.CodeUpstream) {
		t.Fatalf("code = %d, want %d", code, apperr.CodeUpstream)
	}
	if !strings.Contains(message, "上游服务调用失败") || !strings.Contains(message, "boom") {
		t.Fatalf("message = %q, want upstream message plus detail", message)
	}
}

func TestFailureDetailsHidesTransportDetail(t *testing.T) {
	raw := errors.New("dial tcp 10.0.0.5:8080: i/o timeout")
	code, message := failureDetails(raw, turn.StateFailed)
	if code != int(apperr.CodeUpstream) {
		t.Fatalf("code = %d, want %d", code, apperr.CodeUpstream)
	}
	if message != "上游服务调用失败" {
		t.Fatalf("message = %q, want the generic upstream message", message)
	}
	if wrappedCode, wrappedMessage := failureDetails(apperr.Upstream(raw), turn.StateFailed); wrappedCode != int(apperr.CodeUpstream) || wrappedMessage != "上游服务调用失败" {
		t.Fatalf("wrapped code/message = %d/%q", wrappedCode, wrappedMessage)
	}
}

func TestFailureDetailsKeepsInternalErrorsGeneric(t *testing.T) {
	code, message := failureDetails(apperr.Internal(errors.New("pq: password=secret")), turn.StateFailed)
	if code != int(apperr.CodeInternal) {
		t.Fatalf("code = %d, want %d", code, apperr.CodeInternal)
	}
	if message != "服务内部错误" {
		t.Fatalf("message = %q, want the generic internal message", message)
	}
}

func TestFailureDetailsFailedStateWithoutError(t *testing.T) {
	code, message := failureDetails(nil, turn.StateFailed)
	if code != int(apperr.CodeInternal) || message != "Agent 执行失败" {
		t.Fatalf("code/message = %d/%q", code, message)
	}
	if code, message := failureDetails(nil, turn.StateCanceled); code != 0 || message != "" {
		t.Fatalf("canceled turn got code/message = %d/%q", code, message)
	}
}

func TestTruncateErrorMessageBoundsRunes(t *testing.T) {
	long := strings.Repeat("错", maxErrorMessageRunes+10)
	got := truncateErrorMessage("  a\n b  " + long)
	if !strings.HasPrefix(got, "a b ") {
		t.Fatalf("message not whitespace-normalized: %q", got[:16])
	}
	if runes := []rune(got); len(runes) != maxErrorMessageRunes+1 {
		t.Fatalf("len = %d, want %d (cap + ellipsis)", len(runes), maxErrorMessageRunes+1)
	}
}
