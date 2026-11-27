// Command scratch is a code-editing agent written with no framework: an LLM,
// a loop and three tools. It follows Thorsten Ball's "How to Build an Agent"
// (ampcode.com/notes/how-to-build-an-agent), updated for the current
// Anthropic Go SDK.
//
//	export ANTHROPIC_API_KEY=...
//	go run ./scratch
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/invopop/jsonschema"

	"github.com/adesinah/genkit-agent-demo/internal/sandbox"
)

// Terminal labels, coloured blue, yellow and green.
const (
	youLabel   = "\u001b[94myou\u001b[0m"
	agentLabel = "\u001b[93magent\u001b[0m"
	toolLabel  = "\u001b[92mtool\u001b[0m"
)

// ToolDefinition is everything the model and our code need to know about a tool.
type ToolDefinition struct {
	Name        string
	Description string
	InputSchema anthropic.ToolInputSchemaParam
	Function    func(input json.RawMessage) (string, error)
}

func main() {
	box, err := sandbox.New(envOr("WORKDIR", "playground"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	model := anthropic.Model(envOr("ANTHROPIC_MODEL", string(anthropic.ModelClaudeSonnet5_5)))

	client := anthropic.NewClient() // reads ANTHROPIC_API_KEY
	scanner := bufio.NewScanner(os.Stdin)
	getUserMessage := func() (string, bool) {
		if !scanner.Scan() {
			return "", false
		}
		return scanner.Text(), true
	}

	tools := []ToolDefinition{readFileTool(box), listFilesTool(box), editFileTool(box)}
	agent := &Agent{client: &client, model: model, getUserMessage: getUserMessage, tools: tools}
	if err := agent.Run(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

type Agent struct {
	client         *anthropic.Client
	model          anthropic.Model
	getUserMessage func() (string, bool)
	tools          []ToolDefinition
}

// Run is the whole agent: a loop inside a loop.
func (a *Agent) Run(ctx context.Context) error {
	var conversation []anthropic.MessageParam
	fmt.Println("Chat with the from-scratch agent (ctrl-c to quit)")

	readUserInput := true
	for {
		if readUserInput {
			fmt.Print(youLabel + ": ")
			userInput, ok := a.getUserMessage()
			if !ok {
				return nil
			}
			conversation = append(conversation, anthropic.NewUserMessage(anthropic.NewTextBlock(userInput)))
		}

		// The API is stateless: send the whole conversation every time.
		message, err := a.runInference(ctx, conversation)
		if err != nil {
			return err
		}
		conversation = append(conversation, message.ToParam())

		var toolResults []anthropic.ContentBlockParamUnion
		for _, content := range message.Content {
			switch content.Type {
			case "text":
				fmt.Printf("%s: %s\n", agentLabel, content.Text)
			case "tool_use":
				toolResults = append(toolResults, a.executeTool(content.ID, content.Name, content.Input))
			}
		}
		if len(toolResults) == 0 {
			readUserInput = true // outer loop: wait for the human
			continue
		}
		readUserInput = false // inner loop: send results straight back
		conversation = append(conversation, anthropic.NewUserMessage(toolResults...))
	}
}

func (a *Agent) runInference(ctx context.Context, conversation []anthropic.MessageParam) (*anthropic.Message, error) {
	var tools []anthropic.ToolUnionParam
	for _, t := range a.tools {
		tools = append(tools, anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: t.InputSchema,
		}})
	}
	return a.client.Messages.New(ctx, anthropic.MessageNewParams{
		Model:     a.model,
		MaxTokens: 4096,
		Messages:  conversation,
		Tools:     tools,
	})
}

// executeTool runs a tool and wraps its output, or its error, as a tool
// result. Errors go back to the model so it can fix its call and retry.
func (a *Agent) executeTool(id, name string, input json.RawMessage) anthropic.ContentBlockParamUnion {
	var def *ToolDefinition
	for i := range a.tools {
		if a.tools[i].Name == name {
			def = &a.tools[i]
			break
		}
	}
	if def == nil {
		return anthropic.NewToolResultBlock(id, "tool not found", true)
	}
	fmt.Printf("%s: %s(%s)\n", toolLabel, name, input)
	out, err := def.Function(input)
	if err != nil {
		return anthropic.NewToolResultBlock(id, err.Error(), true)
	}
	return anthropic.NewToolResultBlock(id, out, false)
}

// --- tools ---

type ReadFileInput struct {
	Path string `json:"path" jsonschema_description:"Relative path of a file in the working directory."`
}

func readFileTool(box *sandbox.Dir) ToolDefinition {
	return ToolDefinition{
		Name:        "read_file",
		Description: "Read the contents of a given relative file path. Use this when you want to see what's inside a file. Do not use this with directory names.",
		InputSchema: GenerateSchema[ReadFileInput](),
		Function: func(input json.RawMessage) (string, error) {
			var in ReadFileInput
			if err := json.Unmarshal(input, &in); err != nil {
				return "", err
			}
			return box.ReadFile(in.Path)
		},
	}
}

type ListFilesInput struct {
	Path string `json:"path,omitempty" jsonschema_description:"Optional relative path to list files from. Defaults to the working directory."`
}

func listFilesTool(box *sandbox.Dir) ToolDefinition {
	return ToolDefinition{
		Name:        "list_files",
		Description: "List files and directories at a given path. If no path is provided, lists files in the working directory.",
		InputSchema: GenerateSchema[ListFilesInput](),
		Function: func(input json.RawMessage) (string, error) {
			var in ListFilesInput
			if err := json.Unmarshal(input, &in); err != nil {
				return "", err
			}
			files, err := box.ListFiles(in.Path)
			if err != nil {
				return "", err
			}
			b, err := json.Marshal(files)
			return string(b), err
		},
	}
}

type EditFileInput struct {
	Path   string `json:"path" jsonschema_description:"The path to the file."`
	OldStr string `json:"old_str" jsonschema_description:"Text to search for. Must match exactly. Empty to create a new file."`
	NewStr string `json:"new_str" jsonschema_description:"Text to replace old_str with."`
}

func editFileTool(box *sandbox.Dir) ToolDefinition {
	return ToolDefinition{
		Name: "edit_file",
		Description: strings.Join([]string{
			"Make edits to a text file.",
			"Replaces 'old_str' with 'new_str' in the given file. 'old_str' and 'new_str' MUST be different from each other.",
			"If the file specified with path doesn't exist and old_str is empty, it will be created.",
		}, " "),
		InputSchema: GenerateSchema[EditFileInput](),
		Function: func(input json.RawMessage) (string, error) {
			var in EditFileInput
			if err := json.Unmarshal(input, &in); err != nil {
				return "", err
			}
			return box.EditFile(in.Path, in.OldStr, in.NewStr)
		},
	}
}

// GenerateSchema builds a tool's JSON input schema from a Go struct.
func GenerateSchema[T any]() anthropic.ToolInputSchemaParam {
	reflector := jsonschema.Reflector{AllowAdditionalProperties: false, DoNotReference: true}
	var v T
	schema := reflector.Reflect(v)
	return anthropic.ToolInputSchemaParam{Properties: schema.Properties, Required: schema.Required}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
