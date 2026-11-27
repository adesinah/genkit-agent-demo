# Genkit agent demo

Demo code for the talk **Building effective agent apps in Go**: the same
code-editing agent built twice.

| Path | What it is |
| --- | --- |
| `scratch/` | The agent with no framework: an LLM, a loop and three tools, after Thorsten Ball's [How to Build an Agent](https://ampcode.com/notes/how-to-build-an-agent). Anthropic Go SDK. |
| `main.go`, `agent.go`, `tools.go` | The same agent on [Genkit Go](https://genkit.dev/docs/go): typed tools, an approval interrupt on `edit_file`, flows over HTTP, tracing. |
| `internal/sandbox/` | Keeps every file operation inside `playground/`. |
| `playground/` | A tiny Go module with two seeded bugs (`calc.Average`, `calc.Max`) for the agent to work on. |

## Setup

```sh
git clone https://github.com/adesinah/genkit-agent-demo
cd genkit-agent-demo
```

- Go 1.25+ (with `GOTOOLCHAIN=auto`, an older `go` downloads it for you)
- Genkit CLI for the Developer UI: `curl -sL cli.genkit.dev | bash`
- An API key:
  - `GEMINI_API_KEY` for Google AI (default model `googleai/gemini-flash-latest`)
  - or `ANTHROPIC_API_KEY` for Anthropic (default model `anthropic/claude-sonnet-5-5`)
  - `MODEL=provider/model` overrides the model

`scratch/` always uses `ANTHROPIC_API_KEY` (`ANTHROPIC_MODEL` overrides the model).

## Demo script

**1. Plain Go agent**

```sh
go run ./scratch
# you: what's in secret-file.txt? solve the riddle
# you: fix the bugs in calc
```

**2. Genkit agent in the terminal, with approvals**

```sh
go run . chat
# you: find and fix the bugs in calc, add table-driven tests
# The agent wants to edit calc/calc.go … Approve? [y/N]
```

**3. Developer UI and traces**

```sh
genkit start -- go run .
# open http://localhost:4000 → Flows → codeAgent
# input: {"task": "fix the bugs in calc", "approveEdits": true}
# then open the trace: generate turns, tool calls, apply-edit and go-test steps
```

**4. Over HTTP, with streaming**

```sh
go run .   # serves on 127.0.0.1:8080

curl -X POST localhost:8080/codeAgent -H 'Content-Type: application/json' \
  -d '{"data": {"task": "fix the bugs in calc and add tests", "approveEdits": true}}'

curl -N -X POST localhost:8080/askRepo -H 'Content-Type: application/json' \
  -H 'Accept: text/event-stream' -d '{"data": "What does the calc package do?"}'
```

Without `"approveEdits": true` the HTTP flow rejects every edit and lists
them under `rejected`, so a request alone can never change files.

Reset between rehearsals: `git restore playground && git clean -fd playground`
(after an initial commit).

## Optional: Google Cloud monitoring

```sh
export GOOGLE_CLOUD_PROJECT=my-project ENABLE_GCP_TELEMETRY=1
go run .
```

Exports traces, metrics and logs to Cloud Trace, Cloud Monitoring and Cloud
Logging, with prompt and response text left out (`DisableLoggingInputAndOutput`).

## Tests

`go test ./...` runs the approval flow end to end against a scripted fake
model, so it needs no API key.

## Safety

The agent edits files and runs `go test`. It only touches `playground/`
(`WORKDIR` changes this), the HTTP server listens on loopback only, and edits
need approval. Don't point it at a directory you care about.
