package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"ragfy/internal/platform"

	"ragfy/internal/llmusage"
)

const (
	agentTimeout     = 3 * time.Minute
	maximumAgentLog  = 8 << 10
	maximumAgentText = 256 << 10
)

type AgentGenerator struct {
	name        string
	executable  string
	directory   string
	arguments   []string
	newOutput   func() agentOutput
	operation   string
	schemaBytes int
}

type Definition struct {
	Name     string
	Label    string
	HookPath string
	build    func(executable, directory, schemaName, schema string) (*AgentGenerator, error)
}

var definitions = []Definition{
	{Name: "codex", Label: "Codex", HookPath: ".codex/hooks.json", build: buildCodexGenerator},
	{Name: "claude", Label: "Claude Code", HookPath: ".claude/settings.json", build: buildClaudeGenerator},
}

func Definitions() []Definition {
	return slices.Clone(definitions)
}

func Lookup(name string) (Definition, bool) {
	for _, definition := range definitions {
		if definition.Name == name {
			return definition, true
		}
	}
	return Definition{}, false
}

// Factory resolves the executable once and builds generators for its schemas.
func Factory(name, directory string) (func(schemaName, schema string) (*AgentGenerator, error), error) {
	definition, ok := Lookup(name)
	if !ok {
		return nil, fmt.Errorf("unsupported generation agent %q", name)
	}
	executable, err := platform.FindExecutable(name)
	if err != nil {
		return nil, err
	}
	return func(schemaName, schema string) (*AgentGenerator, error) {
		generator, err := definition.build(executable, directory, schemaName, schema)
		if err != nil {
			return nil, err
		}
		generator.operation = schemaName
		generator.schemaBytes = len(schema)
		return generator, nil
	}, nil
}

// Each invocation gets a fresh decoder for the agent's stdout protocol.
type agentOutput interface {
	io.Writer
	finish() agentResult
}

type agentResult struct {
	text     string
	usage    *llmusage.Usage
	failure  string
	exceeded bool
	err      error
}

func (generator *AgentGenerator) Generate(ctx context.Context, prompt string) (_ string, err error) {
	var usage *llmusage.Usage
	request := llmusage.Request{Operation: generator.operation, PromptBytes: len(prompt), SchemaBytes: generator.schemaBytes}
	defer func() { llmusage.Log(generator.name, request, usage, err) }()
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, generator.executable, generator.arguments...)
	command.Dir = generator.directory
	command.Env = append(os.Environ(), "RAGFY_AGENT_EXEC=1")
	command.Stdin = strings.NewReader(prompt)
	stdout := generator.newOutput()
	stderr := newLimitedBuffer(maximumAgentLog)
	command.Stdout, command.Stderr = stdout, stderr
	started := time.Now()
	err = command.Run()
	result := stdout.finish()
	usage = result.usage
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("%s extraction timed out after %s", generator.name, time.Since(started).Round(time.Second))
	}
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if result.failure != "" {
			detail = result.failure
		}
		return "", fmt.Errorf("%s extraction failed: %w: %s", generator.name, err, detail)
	}
	if result.exceeded || len(result.text) > maximumAgentText {
		return "", fmt.Errorf("%s extraction exceeded %d bytes", generator.name, maximumAgentText)
	}
	if result.err != nil {
		return "", fmt.Errorf("parse %s extraction: %w", generator.name, result.err)
	}
	return result.text, nil
}

type agentEventOutput struct {
	line    limitedBuffer
	result  agentResult
	consume func([]byte, *agentResult)
}

func newAgentEventOutput(consume func([]byte, *agentResult)) *agentEventOutput {
	// JSON escapes can use six bytes per byte of text.
	return &agentEventOutput{line: limitedBuffer{limit: 6*maximumAgentText + maximumAgentLog}, consume: consume}
}

func (output *agentEventOutput) Write(data []byte) (int, error) {
	written := len(data)
	for len(data) > 0 {
		line, rest, complete := bytes.Cut(data, []byte("\n"))
		_, _ = output.line.Write(line)
		if complete {
			output.finishLine()
		}
		data = rest
	}
	return written, nil
}

func (output *agentEventOutput) finishLine() {
	if output.line.Exceeded() {
		output.result.exceeded = true
	} else if len(output.line.Bytes()) > 0 {
		output.consume(output.line.Bytes(), &output.result)
	}
	output.line.buffer.Reset()
	output.line.exceeded = false
}

func (output *agentEventOutput) finish() agentResult {
	output.finishLine()
	return output.result
}

type limitedBuffer struct {
	buffer   bytes.Buffer
	limit    int
	exceeded bool
}

func newLimitedBuffer(limit int) *limitedBuffer {
	return &limitedBuffer{limit: limit}
}

func (buffer *limitedBuffer) Write(data []byte) (int, error) {
	written := len(data)
	remaining := buffer.limit - buffer.buffer.Len()
	if len(data) == 0 {
		return 0, nil
	}
	if remaining <= 0 {
		buffer.exceeded = true
		return written, nil
	}
	if len(data) > remaining {
		_, _ = buffer.buffer.Write(data[:remaining])
		buffer.exceeded = true
		return written, nil
	}
	_, _ = buffer.buffer.Write(data)
	return written, nil
}

func (buffer *limitedBuffer) Bytes() []byte  { return buffer.buffer.Bytes() }
func (buffer *limitedBuffer) String() string { return buffer.buffer.String() }
func (buffer *limitedBuffer) Exceeded() bool { return buffer.exceeded }
