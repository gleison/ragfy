package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"ragfy/internal/llmusage"
)

func TestAgentGeneratorsUseIsolatedNonInteractiveModes(t *testing.T) {
	codex := NewCodexGenerator("codex", "/tmp/empty", "/tmp/schema.json")
	for _, want := range []string{"exec", "--ephemeral", "--ignore-user-config", "--ignore-rules", "hooks", "read-only", "/tmp/schema.json"} {
		if !containsArgument(codex.arguments, want) {
			t.Fatalf("codex arguments missing %q: %#v", want, codex.arguments)
		}
	}
	claude := NewClaudeGenerator("claude", "/tmp/empty", `{"type":"object"}`)
	for _, want := range []string{"-p", "--safe-mode", "--restricted", "--no-session-persistence", "--json-schema"} {
		if !containsArgument(claude.arguments, want) {
			t.Fatalf("claude arguments missing %q: %#v", want, claude.arguments)
		}
	}
	toolsIndex := argumentIndex(claude.arguments, "--tools")
	if toolsIndex < 0 || toolsIndex+1 >= len(claude.arguments) || claude.arguments[toolsIndex+1] != "" {
		t.Fatalf("claude tools were not disabled: %#v", claude.arguments)
	}
}

func TestCodexGeneratorUsesCompactInstructions(t *testing.T) {
	directory := t.TempDir()
	generator, err := buildCodexGenerator("codex", directory, "digest", `{"type":"object"}`)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, codexInstructionsFile)
	instructions, err := os.ReadFile(path)
	if err != nil || string(instructions) != codexInstructions {
		t.Fatalf("instructions = %q, error = %v", instructions, err)
	}
	if !containsArgument(generator.arguments, "model_instructions_file="+strconv.Quote(path)) {
		t.Fatalf("codex does not use the extraction instructions: %#v", generator.arguments)
	}
	for _, feature := range []string{"shell_tool", "apps", "plugins", "browser_use"} {
		index := argumentIndex(generator.arguments, feature)
		if index < 1 || generator.arguments[index-1] != "--disable" {
			t.Fatalf("codex did not disable %q: %#v", feature, generator.arguments)
		}
	}
}

func TestAgentOutputParsers(t *testing.T) {
	structured := `{"problems":[],"facts":[],"preferences":[],"decisions":[]}`
	envelope, _ := json.Marshal(map[string]any{"is_error": false, "result": "ignored", "structured_output": json.RawMessage(structured)})
	got, err := parseClaudeOutput(envelope)
	if err != nil || got != structured {
		t.Fatalf("claude output = %q, err=%v", got, err)
	}
	if _, err := parseClaudeOutput([]byte(`{"result":"","structured_output":null}`)); err == nil {
		t.Fatal("claude parser accepted an empty structured result")
	}
}

func TestLimitedBufferCapsOutputWithoutBreakingWriter(t *testing.T) {
	buffer := newLimitedBuffer(4)
	if written, err := buffer.Write([]byte("abcdef")); err != nil || written != 6 {
		t.Fatalf("write = %d, err=%v", written, err)
	}
	if buffer.String() != "abcd" || !buffer.Exceeded() {
		t.Fatalf("unexpected limited buffer: %q exceeded=%v", buffer.String(), buffer.Exceeded())
	}
}

func containsArgument(arguments []string, target string) bool {
	return argumentIndex(arguments, target) >= 0
}

func argumentIndex(arguments []string, target string) int {
	for index, argument := range arguments {
		if strings.TrimSpace(argument) == target {
			return index
		}
	}
	return -1
}

func TestCodexOutputKeepsFinalAnswerAndUsage(t *testing.T) {
	output := NewCodexGenerator("codex", "", "").newOutput()
	for _, chunk := range []string{
		`{"type":"item.completed","item":{"type":"agent_message","text":"Working"}}` + "\n",
		`{"type":"item.completed","item":{"type":"agent_message","text":"{}"}}` + "\n" + `{"type":"turn.com`,
		`pleted","usage":{"input_tokens":100,"cached_input_tokens":50,"output_tokens":20,"reasoning_output_tokens":10}}`,
	} {
		if n, err := output.Write([]byte(chunk)); err != nil || n != len(chunk) {
			t.Fatalf("write = %d, err=%v", n, err)
		}
	}
	result := output.finish()
	want := llmusage.Usage{Input: 100, Output: 20, CacheRead: 50, Reasoning: 10}
	if result.text != "{}" || result.usage == nil || *result.usage != want {
		t.Fatalf("text = %q, usage = %+v", result.text, result.usage)
	}
}

func TestClaudeUsageIncludesCacheInInputTotal(t *testing.T) {
	got := parseClaudeUsage([]byte(`{"usage":{"input_tokens":10,"cache_creation_input_tokens":20,"cache_read_input_tokens":30,"output_tokens":40}}`))
	want := llmusage.Usage{Input: 60, Output: 40, CacheRead: 30, CacheWrite: 20}
	if got == nil || *got != want {
		t.Fatalf("usage = %+v, want %+v", got, want)
	}
	if got := parseClaudeUsage([]byte(`{"result":"ok","usage":{}}`)); got != nil {
		t.Fatalf("missing usage = %+v", got)
	}
}
