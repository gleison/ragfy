package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"ragfy/internal/llmusage"
)

const codexInstructionsFile = "extraction-instructions.md"

const codexInstructions = "You are a structured data extractor. Use only the supplied input. Do not use tools. Return only the requested JSON matching the output schema.\n"

func buildCodexGenerator(executable, directory, schemaName, schema string) (*AgentGenerator, error) {
	path := filepath.Join(directory, schemaName+".schema.json")
	if err := os.WriteFile(path, []byte(schema+"\n"), 0600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(directory, codexInstructionsFile), []byte(codexInstructions), 0600); err != nil {
		return nil, err
	}
	return NewCodexGenerator(executable, directory, path), nil
}

func NewCodexGenerator(executable, directory, schemaPath string) *AgentGenerator {
	return &AgentGenerator{
		name:       "codex",
		executable: executable,
		directory:  directory,
		newOutput:  func() agentOutput { return &codexOutput{newAgentEventOutput(consumeCodexEvent)} },
		arguments: []string{
			"exec", "--ephemeral", "--ignore-user-config", "--ignore-rules", "--disable", "hooks",
			"--sandbox", "read-only", "--skip-git-repo-check", "--output-schema", schemaPath,
			"-c", "model_instructions_file=" + strconv.Quote(filepath.Join(directory, codexInstructionsFile)),
			"-c", "web_search=\"disabled\"", "-c", "agents.enabled=false",
			"--disable", "shell_tool", "--disable", "unified_exec", "--disable", "view_image",
			"--disable", "apps", "--disable", "plugins", "--disable", "computer_use",
			"--disable", "image_generation", "--disable", "goals", "--disable", "skill_search",
			"--disable", "browser_use", "--disable", "browser_use_external",
			"--disable", "in_app_browser", "--disable", "sleep_tool",
			"--json", "--color", "never", "-C", directory, "-",
		},
	}
}

type codexOutput struct {
	*agentEventOutput
}

func (output *codexOutput) finish() agentResult {
	result := output.agentEventOutput.finish()
	result.exceeded = result.exceeded || len(result.text) > maximumAgentText
	result.text = strings.TrimSpace(result.text)
	if result.failure != "" {
		result.err = errors.New(result.failure)
	} else if result.text == "" {
		result.err = errors.New("empty output")
	}
	return result
}

func consumeCodexEvent(line []byte, result *agentResult) {
	var event struct {
		Type string `json:"type"`
		Item struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"item"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Usage json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(line, &event) != nil {
		return
	}
	switch event.Type {
	case "item.completed":
		if event.Item.Type == "agent_message" {
			result.text = event.Item.Text
		}
	case "turn.completed":
		var usage struct {
			Input      *int64 `json:"input_tokens"`
			Output     *int64 `json:"output_tokens"`
			CacheRead  int64  `json:"cached_input_tokens"`
			CacheWrite int64  `json:"cache_write_input_tokens"`
			Reasoning  int64  `json:"reasoning_output_tokens"`
		}
		if json.Unmarshal(event.Usage, &usage) == nil && usage.Input != nil && usage.Output != nil {
			result.usage = &llmusage.Usage{Input: *usage.Input, Output: *usage.Output, CacheRead: usage.CacheRead, CacheWrite: usage.CacheWrite, Reasoning: usage.Reasoning}
		}
	case "turn.failed":
		message := event.Error.Message
		if len(message) > maximumAgentLog {
			end := maximumAgentLog
			for end > 0 && !utf8.RuneStart(message[end]) {
				end--
			}
			message = message[:end]
		}
		result.failure = message
	}
}
