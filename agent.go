package main

import (
	"context"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
)

const maxTurns = 15 // set explicitly; the docs quote different defaults

const systemPrompt = `You are a careful Go coding agent working inside a small project.
Explore with list_files and read_file before you change anything.
Make small, focused edits with edit_file; old_str must match the file exactly.
After changing Go code, call run_tests and fix failures.
Keep your final answer short: what you found and what you changed.`

const readOnlySystemPrompt = `You answer questions about a small Go project.
Use list_files and read_file to look at the code before answering. Be concise.`

// Decider answers an edit_file interrupt: a person at a terminal, a flag in
// an HTTP request, or a Slack button.
type Decider func(ctx context.Context, edit EditInput) Approval

type deciderKey struct{}

// withDecider lets a caller (the terminal chat) answer approvals for a flow run.
func withDecider(ctx context.Context, d Decider) context.Context {
	return context.WithValue(ctx, deciderKey{}, d)
}

func deciderFrom(ctx context.Context) (Decider, bool) {
	d, ok := ctx.Value(deciderKey{}).(Decider)
	return d, ok
}

// runAgent runs one user turn. Genkit's Generate runs the tool loop itself;
// we only step in when edit_file pauses the run for approval.
// Call it from inside a flow so tool steps (genkit.Run) are traced.
func runAgent(ctx context.Context, g *genkit.Genkit, t *Tools, history []*ai.Message, task string, decide Decider) (*ai.ModelResponse, error) {
	if len(history) == 0 {
		history = []*ai.Message{ai.NewSystemTextMessage(systemPrompt)}
	}
	msgs := append(history, ai.NewUserTextMessage(task))

	resp, err := genkit.Generate(ctx, g,
		ai.WithMessages(msgs...),
		ai.WithTools(t.All()...),
		ai.WithMaxTurns(maxTurns))

	for err == nil && resp.FinishReason == ai.FinishReasonInterrupted {
		var answers []*ai.Part
		for _, p := range resp.Interrupts() {
			if call, ok := t.EditFile.Interrupted(p); ok {
				answers = append(answers, call.Restart(decide(ctx, call.Input)))
			}
		}
		if len(answers) == 0 {
			break
		}
		resp, err = genkit.Generate(ctx, g,
			ai.WithMessages(resp.History()...),
			ai.WithTools(t.All()...),
			ai.WithMaxTurns(maxTurns),
			ai.WithResume(answers...))
	}
	return resp, err
}
