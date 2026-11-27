// Command genkit-agent-demo is the same code-editing agent as ./scratch,
// built with Genkit Go: typed tools, a human-approval interrupt, flows served
// over HTTP, and tracing you can inspect in the Developer UI.
//
//	go run . chat                  # terminal chat with edit approvals
//	go run .                       # serve flows on 127.0.0.1:8080
//	genkit start -- go run .       # same, plus the Developer UI
package main

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/core"
	"github.com/firebase/genkit/go/core/api"
	"github.com/firebase/genkit/go/core/logger"
	"github.com/firebase/genkit/go/genkit"
	"github.com/firebase/genkit/go/plugins/anthropic"
	"github.com/firebase/genkit/go/plugins/googlecloud"
	"github.com/firebase/genkit/go/plugins/googlegenai"
	"github.com/firebase/genkit/go/plugins/server"

	"github.com/adesinah/genkit-agent-demo/internal/sandbox"
)

func main() {
	ctx := context.Background()

	box, err := sandbox.New(envOr("WORKDIR", "playground"))
	if err != nil {
		log.Fatal(err)
	}

	g := initGenkit(ctx)
	tools := defineTools(g, box)
	flows := defineFlows(g, tools)

	mode := "serve"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	switch mode {
	case "chat":
		runChat(ctx, flows)
	case "serve":
		mux := http.NewServeMux()
		mux.HandleFunc("POST /codeAgent", genkit.Handler(flows.CodeAgent))
		mux.HandleFunc("POST /askRepo", genkit.Handler(flows.AskRepo))
		// Loopback only: this agent can edit files.
		addr := "127.0.0.1:" + envOr("PORT", "8080")
		log.Fatal(server.Start(ctx, addr, mux))
	default:
		log.Fatalf("unknown mode %q; use chat or serve", mode)
	}
}

// initGenkit picks a model provider from the environment. Switching
// providers is a plugin and a model string; nothing else changes.
func initGenkit(ctx context.Context) *genkit.Genkit {
	model := os.Getenv("MODEL")
	var plugin api.Plugin
	switch {
	case os.Getenv("GEMINI_API_KEY") != "" || os.Getenv("GOOGLE_API_KEY") != "":
		plugin = &googlegenai.GoogleAI{}
		if model == "" {
			model = "googleai/gemini-flash-latest"
		}
	case os.Getenv("ANTHROPIC_API_KEY") != "":
		plugin = &anthropic.Anthropic{}
		if model == "" {
			model = "anthropic/claude-sonnet-5-5"
		}
	default:
		log.Fatal("set GEMINI_API_KEY (Google AI) or ANTHROPIC_API_KEY (Anthropic)")
	}

	// Optional: export traces, metrics and logs to Google Cloud.
	if project := os.Getenv("GOOGLE_CLOUD_PROJECT"); project != "" && os.Getenv("ENABLE_GCP_TELEMETRY") == "1" {
		googlecloud.EnableGoogleCloudTelemetry(&googlecloud.GoogleCloudTelemetryOptions{
			ProjectID:                    project,
			DisableLoggingInputAndOutput: true, // keep prompts and file contents out of Cloud Logging
		})
	}

	return genkit.Init(ctx, genkit.WithPlugins(plugin), genkit.WithDefaultModel(model))
}

type AgentInput struct {
	Task         string `json:"task" jsonschema_description:"What the agent should do"`
	ApproveEdits bool   `json:"approveEdits,omitempty" jsonschema_description:"Approve every edit automatically. When false, edits are rejected and listed."`
}

type AgentOutput struct {
	Answer   string        `json:"answer"`
	Applied  []string      `json:"applied,omitempty"`
	Rejected []string      `json:"rejected,omitempty"`
	History  []*ai.Message `json:"-"` // used by the terminal chat to keep context
}

type Flows struct {
	CodeAgent *core.Flow[AgentInput, AgentOutput, struct{}]
	AskRepo   *core.Flow[string, string, string]
}

func defineFlows(g *genkit.Genkit, t *Tools) *Flows {
	// codeAgent: the full agent as a typed, traced, deployable unit.
	codeAgent := genkit.DefineFlow(g, "codeAgent", func(ctx context.Context, in AgentInput) (AgentOutput, error) {
		logger.Info(ctx, "codeAgent started", "approveEdits", in.ApproveEdits)
		var out AgentOutput
		human, hasHuman := deciderFrom(ctx)
		decide := func(ctx context.Context, e EditInput) Approval {
			var a Approval
			switch {
			case hasHuman:
				a = human(ctx, e)
			case in.ApproveEdits:
				a = Approval{Approved: true}
			default:
				a = Approval{Approved: false, Reason: "edits need approval; rerun with approveEdits=true"}
			}
			if a.Approved {
				out.Applied = append(out.Applied, e.Path)
			} else {
				out.Rejected = append(out.Rejected, e.Path)
			}
			return a
		}
		history, _ := ctx.Value(historyKey{}).([]*ai.Message)
		resp, err := runAgent(ctx, g, t, history, in.Task, decide)
		if err != nil {
			return out, err
		}
		out.Answer = resp.Text()
		out.History = resp.History()
		logger.Info(ctx, "codeAgent finished", "applied", len(out.Applied), "rejected", len(out.Rejected))
		return out, nil
	})

	// askRepo: read-only questions about the code, streamed token by token.
	askRepo := genkit.DefineStreamingFlow(g, "askRepo", func(ctx context.Context, question string, send core.StreamCallback[string]) (string, error) {
		var final *ai.ModelResponse
		for v, err := range genkit.GenerateStream(ctx, g,
			ai.WithSystem(readOnlySystemPrompt),
			ai.WithPrompt(question),
			ai.WithTools(t.ReadOnly()...),
			ai.WithMaxTurns(maxTurns)) {
			if err != nil {
				return "", err
			}
			if v.Done {
				final = v.Response
				break
			}
			if text := v.Chunk.Text(); text != "" && send != nil {
				if err := send(ctx, text); err != nil {
					return "", err
				}
			}
		}
		if final == nil {
			return "", fmt.Errorf("stream ended without a response")
		}
		return final.Text(), nil
	})

	return &Flows{CodeAgent: codeAgent, AskRepo: askRepo}
}

type historyKey struct{}

// runChat is a terminal chat where a person approves each edit. Each turn
// runs the codeAgent flow, so it is traced like any other run.
func runChat(ctx context.Context, f *Flows) {
	sc := bufio.NewScanner(os.Stdin)
	var history []*ai.Message

	decide := func(ctx context.Context, e EditInput) Approval {
		fmt.Printf("\n\u001b[93mThe agent wants to edit %s\u001b[0m\n", e.Path)
		if e.OldStr != "" {
			fmt.Printf("\u001b[91m--- replace\u001b[0m\n%s\n", e.OldStr)
		}
		fmt.Printf("\u001b[92m+++ with\u001b[0m\n%s\n", e.NewStr)
		fmt.Print("Approve? [y/N] ")
		if !sc.Scan() {
			return Approval{Approved: false, Reason: "no answer"}
		}
		switch strings.ToLower(strings.TrimSpace(sc.Text())) {
		case "y", "yes":
			return Approval{Approved: true}
		default:
			return Approval{Approved: false, Reason: "rejected by the user"}
		}
	}

	fmt.Println("Chat with the Genkit agent (ctrl-c to quit)")
	for {
		fmt.Print("\n\u001b[94myou\u001b[0m: ")
		if !sc.Scan() {
			return
		}
		text := strings.TrimSpace(sc.Text())
		if text == "" {
			continue
		}
		turnCtx := context.WithValue(withDecider(ctx, decide), historyKey{}, history)
		out, err := f.CodeAgent.Run(turnCtx, AgentInput{Task: text})
		if err != nil {
			fmt.Println("error:", err)
			continue
		}
		history = out.History
		fmt.Printf("\u001b[93magent\u001b[0m: %s\n", out.Answer)
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
