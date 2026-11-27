package main

import (
	"context"
	"fmt"
	"os"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/ai/tool"
	"github.com/firebase/genkit/go/genkit"

	"github.com/adesinah/genkit-agent-demo/internal/sandbox"
)

type PathInput struct {
	Path string `json:"path" jsonschema_description:"File path relative to the project root, e.g. calc/calc.go"`
}

type ListInput struct {
	Path string `json:"path,omitempty" jsonschema_description:"Directory relative to the project root. Empty lists the whole project."`
}

type EditInput struct {
	Path   string `json:"path" jsonschema_description:"File path relative to the project root"`
	OldStr string `json:"old_str" jsonschema_description:"Exact text to replace. Must match the file exactly. Empty to create a new file."`
	NewStr string `json:"new_str" jsonschema_description:"Text to put in place of old_str"`
}

type TestInput struct {
	Package string `json:"package,omitempty" jsonschema_description:"Go package pattern such as ./... or ./calc. Defaults to ./..."`
}

// Approval is what a human sends back when edit_file pauses.
type Approval struct {
	Approved bool   `json:"approved"`
	Reason   string `json:"reason,omitempty"`
}

// Tools holds the agent's tools. edit_file is resumable: it pauses the run
// with an interrupt until a human approves or rejects the edit.
type Tools struct {
	ReadFile  *ai.ToolAction[PathInput, string]
	ListFiles *ai.ToolAction[ListInput, []string]
	EditFile  *ai.ResumableToolAction[EditInput, string, Approval]
	RunTests  *ai.ToolAction[TestInput, string]
}

func (t *Tools) All() []ai.ToolRef {
	return []ai.ToolRef{t.ReadFile, t.ListFiles, t.EditFile, t.RunTests}
}

func (t *Tools) ReadOnly() []ai.ToolRef {
	return []ai.ToolRef{t.ReadFile, t.ListFiles}
}

func defineTools(g *genkit.Genkit, box *sandbox.Dir) *Tools {
	t := &Tools{}

	t.ReadFile = genkit.DefineTool(g, "read_file",
		"Read the contents of a file. Use it to look inside a file; do not use it on directories.",
		func(ctx *ai.ToolContext, in PathInput) (string, error) {
			logTool("read_file", in.Path)
			s, err := box.ReadFile(in.Path)
			if err != nil {
				return "", tool.Fail(ctx, err) // the model sees the error and can retry
			}
			return s, nil
		})

	t.ListFiles = genkit.DefineTool(g, "list_files",
		"List files and directories in the project. Directories end with a slash.",
		func(ctx *ai.ToolContext, in ListInput) ([]string, error) {
			logTool("list_files", in.Path)
			files, err := box.ListFiles(in.Path)
			if err != nil {
				return nil, tool.Fail(ctx, err)
			}
			return files, nil
		})

	t.EditFile = genkit.DefineResumableTool(g, "edit_file",
		"Edit a text file by replacing old_str with new_str (every occurrence). "+
			"If the file does not exist and old_str is empty, the file is created. "+
			"A human must approve each edit.",
		func(ctx context.Context, in EditInput, approval *Approval) (string, error) {
			if approval == nil {
				// First call: pause the run. The caller reads the input to see the edit.
				logTool("edit_file", in.Path+" (waiting for approval)")
				return "", tool.Interrupt(ctx, nil)
			}
			if !approval.Approved {
				logTool("edit_file", in.Path+" (rejected)")
				return "The user rejected this edit (" + approval.Reason + "). Do not retry it; explain what you wanted to change.", nil
			}
			logTool("edit_file", in.Path+" (approved)")
			// genkit.Run makes the write its own step in the trace.
			out, err := genkit.Run(ctx, "apply-edit", func() (string, error) {
				return box.EditFile(in.Path, in.OldStr, in.NewStr)
			})
			if err != nil {
				return "", tool.Fail(ctx, err)
			}
			return out, nil
		})

	t.RunTests = genkit.DefineTool(g, "run_tests",
		"Run `go test` in the project and return the output. Call it after changing Go code.",
		func(ctx *ai.ToolContext, in TestInput) (string, error) {
			logTool("run_tests", in.Package)
			out, err := genkit.Run(ctx, "go-test", func() (string, error) {
				return box.RunTests(ctx, in.Package)
			})
			if err != nil {
				return "", tool.Fail(ctx, err)
			}
			return out, nil
		})

	return t
}

// logTool prints tool calls to stderr so the audience can follow along.
func logTool(name, arg string) {
	fmt.Fprintf(os.Stderr, "\u001b[92mtool\u001b[0m: %s(%s)\n", name, arg)
}
