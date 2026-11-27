package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"

	"github.com/adesinah/genkit-agent-demo/internal/sandbox"
)

// scriptedModel stands in for an LLM: on the first turn it asks to create
// notes.txt with edit_file; once it sees the tool's result it answers with
// that result. This exercises the real tool loop and the approval interrupt
// without an API key.
func scriptedModel(ctx context.Context, req *ai.ModelRequest, _ func(context.Context, *ai.ModelResponseChunk) error) (*ai.ModelResponse, error) {
	last := req.Messages[len(req.Messages)-1]
	for _, p := range last.Content {
		if p.IsToolResponse() {
			return &ai.ModelResponse{
				Message:      ai.NewModelTextMessage(fmt.Sprintf("done: %v", p.ToolResponse.Output)),
				FinishReason: ai.FinishReasonStop,
			}, nil
		}
	}
	return &ai.ModelResponse{
		Message: &ai.Message{Role: ai.RoleModel, Content: []*ai.Part{ai.NewToolRequestPart(&ai.ToolRequest{
			Name:  "edit_file",
			Ref:   "1",
			Input: map[string]any{"path": "notes.txt", "old_str": "", "new_str": "hello"},
		})}},
		FinishReason: ai.FinishReasonStop,
	}, nil
}

func setup(t *testing.T) (*Flows, string) {
	t.Helper()
	dir := t.TempDir()
	box, err := sandbox.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	g := genkit.Init(ctx, genkit.WithDefaultModel("test/scripted"))
	genkit.DefineModel(g, "test/scripted", &ai.ModelOptions{
		Supports: &ai.ModelSupports{Tools: true, Multiturn: true, SystemRole: true},
	}, scriptedModel)
	return defineFlows(g, defineTools(g, box)), dir
}

func TestEditApproved(t *testing.T) {
	flows, dir := setup(t)
	asked := 0
	decide := func(_ context.Context, e EditInput) Approval {
		asked++
		if e.Path != "notes.txt" || e.NewStr != "hello" {
			t.Errorf("unexpected edit %+v", e)
		}
		return Approval{Approved: true}
	}
	ctx := withDecider(context.Background(), decide)
	out, err := flows.CodeAgent.Run(ctx, AgentInput{Task: "write a note"})
	if err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Fatalf("decider called %d times, want 1", asked)
	}
	b, err := os.ReadFile(filepath.Join(dir, "notes.txt"))
	if err != nil || string(b) != "hello" {
		t.Fatalf("notes.txt = %q, %v; want hello", b, err)
	}
	if !strings.Contains(out.Answer, "created notes.txt") || len(out.Applied) != 1 {
		t.Fatalf("output %+v does not report the edit", out)
	}
}

func TestEditRejected(t *testing.T) {
	flows, dir := setup(t)
	// No human attached and approveEdits=false: the flow rejects the edit.
	out, err := flows.CodeAgent.Run(context.Background(), AgentInput{Task: "write a note"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); !os.IsNotExist(err) {
		t.Fatalf("notes.txt exists after rejection (err=%v)", err)
	}
	if !strings.Contains(out.Answer, "rejected") || len(out.Rejected) != 1 {
		t.Fatalf("output %+v does not report the rejection", out)
	}
}
