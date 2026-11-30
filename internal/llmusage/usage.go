package llmusage

import "log"

type Usage struct {
	Input, Output, CacheRead, CacheWrite, Reasoning int64
}

type Request struct {
	Operation   string
	PromptBytes int
	SchemaBytes int
}

func Log(backend string, request Request, usage *Usage, err error) {
	status := "ok"
	if err != nil {
		status = "error"
	}
	if usage == nil {
		log.Printf("llm_usage backend=%s status=%s usage=unavailable operation=%q prompt_bytes=%d schema_bytes=%d", backend, status, request.Operation, request.PromptBytes, request.SchemaBytes)
		return
	}
	log.Printf("llm_usage backend=%s status=%s input_tokens=%d output_tokens=%d total_tokens=%d cache_read_input_tokens=%d cache_write_input_tokens=%d reasoning_output_tokens=%d operation=%q prompt_bytes=%d schema_bytes=%d",
		backend, status, usage.Input, usage.Output, usage.Input+usage.Output, usage.CacheRead, usage.CacheWrite, usage.Reasoning, request.Operation, request.PromptBytes, request.SchemaBytes)
}
