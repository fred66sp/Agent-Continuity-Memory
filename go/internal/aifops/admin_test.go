package aifops

import (
	"context"
	"strings"
	"testing"

	"github.com/fred66sp/agent-continuity-memory/internal/memory"
	interaction "github.com/fred66sp/agent-interaction-forms"
)

func testExecutor() *interaction.Executor {
	return New(context.Background(), memory.New("mem", "test", nil))
}

func TestDiscoveryIncludesAdministration(t *testing.T) {
	response := testExecutor().Handle([]byte(`{"aif":"0.2"}`))
	if response.Discovery == nil {
		t.Fatalf("discovery: got result %q", response.Result)
	}
	ids := map[string]bool{}
	for _, operation := range response.Discovery.Operations {
		ids[operation.ID] = true
		if operation.ID == "inspect" &&
			(!strings.Contains(operation.Description, "next") ||
				!strings.Contains(operation.Description, "after")) {
			t.Errorf("inspect discovery description must say to copy next into after: %q",
				operation.Description)
		}
	}
	if len(response.Discovery.Operations) != 13 {
		t.Errorf("operations: got %d, want 13", len(response.Discovery.Operations))
	}
	for _, want := range []string{"inspect", "correct", "deactivate"} {
		if !ids[want] {
			t.Errorf("discovery misses %q: %v", want, ids)
		}
	}
}

func TestInspectRejectsUnusedFilter(t *testing.T) {
	response := testExecutor().Handle([]byte(
		`{"aif":"0.2","operation":"inspect","input":{"resource":"sessions","topic":"x"}}`))
	if response.Result != interaction.ResultInvalid {
		t.Fatalf("result: got %q, want invalid", response.Result)
	}
	if response.Invalid["topic"].Reason == "" {
		t.Errorf("topic: got %v, want a reason", response.Invalid)
	}
}

func TestInspectRejectsStatusOutsideVocabulary(t *testing.T) {
	response := testExecutor().Handle([]byte(
		`{"aif":"0.2","operation":"inspect","input":{"resource":"sessions","status":"active"}}`))
	if response.Result != interaction.ResultInvalid {
		t.Fatalf("result: got %q, want invalid", response.Result)
	}
	if response.Invalid["status"].Reason == "" {
		t.Errorf("status: got %v, want a reason", response.Invalid)
	}
}

func TestInspectSingularNeedsID(t *testing.T) {
	for _, resource := range []string{"session", "confidence_history"} {
		response := testExecutor().Handle([]byte(
			`{"aif":"0.2","operation":"inspect","input":{"resource":"` + resource + `"}}`))
		if response.Result != interaction.ResultFailed || response.Code != "E_USAGE" {
			t.Errorf("%s: got result %q code=%q, want failed/E_USAGE",
				resource, response.Result, response.Code)
		}
	}
}

func TestInspectAfterIsListOnly(t *testing.T) {
	response := testExecutor().Handle([]byte(
		`{"aif":"0.2","operation":"inspect","input":{"resource":"session","id":"x","after":"y"}}`))
	if response.Result != interaction.ResultInvalid {
		t.Fatalf("result: got %q, want invalid", response.Result)
	}
	if response.Invalid["after"].Reason == "" {
		t.Errorf("after: got %v, want a reason", response.Invalid)
	}
}

func TestCorrectNeedsContent(t *testing.T) {
	response := testExecutor().Handle([]byte(
		`{"aif":"0.2","operation":"correct","input":{"resource":"observation","id":"x"}}`))
	if response.Result != interaction.ResultInputNeeded {
		t.Fatalf("result: got %q, want input_needed", response.Result)
	}
	for _, name := range []string{"title", "body"} {
		if !containsString(response.Missing, name) {
			t.Errorf("missing: got %v, want %q", response.Missing, name)
		}
	}
}

func TestCorrectRejectsPreference(t *testing.T) {
	response := testExecutor().Handle([]byte(
		`{"aif":"0.2","operation":"correct","input":{"resource":"preference",` +
			`"id":"x","title":"t","body":"b"}}`))
	if response.Result != interaction.ResultInvalid {
		t.Fatalf("result: got %q, want invalid", response.Result)
	}
	if response.Invalid["resource"].Reason == "" {
		t.Errorf("resource: got %v, want a reason", response.Invalid)
	}
}

func TestDeactivateRejectsContent(t *testing.T) {
	response := testExecutor().Handle([]byte(
		`{"aif":"0.2","operation":"deactivate","input":{"resource":"observation",` +
			`"id":"x","title":"t"}}`))
	if response.Result != interaction.ResultInvalid {
		t.Fatalf("result: got %q, want invalid", response.Result)
	}
	if response.Invalid["title"].Reason == "" {
		t.Errorf("title: got %v, want a reason", response.Invalid)
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
