package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"ragfy/internal/llmusage"
)

func buildClaudeGenerator(executable, directory, _ string, schema string) (*AgentGenerator, error) {
	return NewClaudeGenerator(executable, directory, schema), nil
}

func NewClaudeGenerator(executable, directory, schema string) *AgentGenerator {
	return &AgentGenerator{
		name:       "claude",
		executable: executable,
		directory:  directory,
		newOutput:  func() agentOutput { return &claudeOutput{newLimitedBuffer(maximumAgentText)} },
		arguments: []string{
			"-p", "--safe-mode", "--restricted", "--tools", "", "--permission-mode", "dontAsk",
			"--permission-prompts", "none", "--no-session-persistence", "--output-format", "json",
			"--json-schema", schema,
		},
	}
}

type claudeOutput struct {
	*limitedBuffer
}

func (output *claudeOutput) finish() agentResult {
	result := agentResult{exceeded: output.Exceeded(), usage: parseClaudeUsage(output.Bytes())}
	if !result.exceeded {
		result.text, result.err = parseClaudeOutput(output.Bytes())
	}
	return result
}

func parseClaudeUsage(data []byte) *llmusage.Usage {
	var response struct {
		Usage struct {
			Input      *int64 `json:"input_tokens"`
			Output     *int64 `json:"output_tokens"`
			CacheRead  int64  `json:"cache_read_input_tokens"`
			CacheWrite int64  `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(data, &response) != nil || response.Usage.Input == nil || response.Usage.Output == nil {
		return nil
	}
	usage := response.Usage
	return &llmusage.Usage{
		Input: *usage.Input + usage.CacheRead + usage.CacheWrite, Output: *usage.Output,
		CacheRead: usage.CacheRead, CacheWrite: usage.CacheWrite,
	}
}

func parseClaudeOutput(output []byte) (string, error) {
	var response struct {
		IsError          bool            `json:"is_error"`
		Result           string          `json:"result"`
		StructuredOutput json.RawMessage `json:"structured_output"`
	}
	if err := json.Unmarshal(output, &response); err != nil {
		return "", fmt.Errorf("invalid JSON envelope: %w", err)
	}
	if response.IsError {
		return "", fmt.Errorf("agent returned an error: %s", strings.TrimSpace(response.Result))
	}
	if len(response.StructuredOutput) > 0 && string(response.StructuredOutput) != "null" {
		return string(response.StructuredOutput), nil
	}
	if strings.TrimSpace(response.Result) == "" {
		return "", errors.New("missing structured_output")
	}
	return response.Result, nil
}
