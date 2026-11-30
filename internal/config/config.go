package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"ragfy/internal/agent"
)

const (
	CurrentVersion           = 1
	LocalGenerationBatchSize = 2048
	DefaultEmbeddingURI      = "hf://Qwen/Qwen3-Embedding-0.6B-GGUF/Qwen3-Embedding-0.6B-Q8_0.gguf"
	DefaultEmbeddingSHA256   = "06507c7b42688469c4e7298b0a1e16deff06caf291cf0a5b278c308249c3e439"
	DefaultEmbeddingPooling  = "last"
	DefaultQueryInstruction  = "Instruct: Given a coding assistant prompt, retrieve relevant passages from the user's knowledge base that help answer the prompt.\nQuery: "
	DefaultGenerationModel   = "qwen3:4b-instruct-2507-q8_0"
	DefaultGenerationURI     = "hf://ggml-org/Qwen3-4B-Instruct-2507-Q8_0-GGUF/qwen3-4b-instruct-2507-q8_0.gguf"
	DefaultGenerationSHA256  = "ae916ede1c010a26955ee8ae2e908bf8815a3f135ec860439ab924701c69d5f1"
)

var ErrNotConfigured = errors.New("Ragfy has not been configured; run `ragfy setup` to get started")

type EmbeddingConfig struct {
	URI              string `json:"uri"`
	SHA256           string `json:"sha256,omitempty"`
	Pooling          string `json:"pooling,omitempty"`
	QueryInstruction string `json:"query_instruction,omitempty"`
}

type Config struct {
	Version      int               `json:"version"`
	Embedding    EmbeddingConfig   `json:"embedding"`
	Integrations []string          `json:"integrations"`
	Generation   *GenerationConfig `json:"generation,omitempty"`
}

type GenerationConfig struct {
	URI               string `json:"uri"`
	SHA256            string `json:"sha256,omitempty"`
	Threads           int32  `json:"threads,omitempty"`
	GPULayers         *int32 `json:"gpu_layers,omitempty"`
	MicroBatchSize    uint32 `json:"microbatch_size,omitempty"`
	AdaptiveResources bool   `json:"adaptive_resources,omitempty"`
}

func DefaultGenerationConfig() GenerationConfig {
	return GenerationConfig{URI: DefaultGenerationURI, SHA256: DefaultGenerationSHA256}
}

func (config GenerationConfig) Name() string {
	return modelName(config.URI)
}

func Default() Config {
	definitions := agent.Definitions()
	integrations := make([]string, 0, len(definitions))
	for _, definition := range definitions {
		integrations = append(integrations, definition.Name)
	}
	return Config{Version: CurrentVersion, Embedding: DefaultEmbeddingConfig(), Integrations: integrations}
}

func DefaultEmbeddingConfig() EmbeddingConfig {
	return EmbeddingConfig{URI: DefaultEmbeddingURI, SHA256: DefaultEmbeddingSHA256, Pooling: DefaultEmbeddingPooling, QueryInstruction: DefaultQueryInstruction}
}

func CustomEmbeddingConfig(uri string) EmbeddingConfig {
	return EmbeddingConfig{URI: strings.TrimSpace(uri), Pooling: "auto"}
}

func (config EmbeddingConfig) Validate() error {
	if err := validateGGUF(config.URI, config.SHA256); err != nil {
		return fmt.Errorf("embedding model: %w", err)
	}
	switch config.Pooling {
	case "", "auto", "none", "mean", "cls", "last", "rank":
	default:
		return fmt.Errorf("unsupported embedding pooling %q", config.Pooling)
	}
	return nil
}

func (config EmbeddingConfig) Name() string {
	return modelName(config.URI)
}

func validateGGUF(uri, sha string) error {
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "hf" && parsed.Scheme != "https") {
		return errors.New("URI must use hf:// or https://")
	}
	if !strings.HasSuffix(strings.ToLower(parsed.Path), ".gguf") {
		return errors.New("URI must point to a .gguf file")
	}
	if sha != "" {
		if _, err := hex.DecodeString(sha); len(sha) != 64 || err != nil {
			return errors.New("SHA-256 must contain 64 hexadecimal characters")
		}
	}
	return nil
}

func modelName(uri string) string {
	parsed, err := url.Parse(uri)
	if err == nil {
		return path.Base(parsed.Path)
	}
	return path.Base(uri)
}

func (config EmbeddingConfig) ModelVersion() string {
	return config.SHA256 + ":" + config.Pooling + ":" + fmt.Sprintf("%x", sha256.Sum256([]byte(config.QueryInstruction)))
}

func Load(path string) (Config, error) {
	contents, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Default(), nil
	}
	if err != nil {
		return Config{}, err
	}
	var result Config
	if err := json.Unmarshal(contents, &result); err != nil {
		return Config{}, err
	}
	if err := result.Validate(); err != nil {
		return Config{}, err
	}
	return result, nil
}

func LoadRequired(path string) (Config, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return Config{}, ErrNotConfigured
	} else if err != nil {
		return Config{}, err
	}
	return Load(path)
}

func Save(path string, value Config) error {
	if err := value.Validate(); err != nil {
		return err
	}
	contents, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".config-*.json")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0600); err != nil {
		temporary.Close()
		return err
	}
	if _, err := temporary.Write(append(contents, '\n')); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}

func (value Config) Validate() error {
	if value.Version != CurrentVersion {
		return errors.New("unsupported configuration version")
	}
	if err := value.Embedding.Validate(); err != nil {
		return err
	}
	if value.Generation != nil {
		if err := validateGGUF(value.Generation.URI, value.Generation.SHA256); err != nil {
			return fmt.Errorf("local generation model: %w", err)
		}
		if value.Generation.Threads < 0 {
			return errors.New("local generation threads must be nonnegative")
		}
		if value.Generation.GPULayers != nil && *value.Generation.GPULayers < -1 {
			return errors.New("local generation gpu_layers must be -1 or greater")
		}
		if value.Generation.MicroBatchSize > LocalGenerationBatchSize {
			return fmt.Errorf("local generation microbatch_size must be at most %d", LocalGenerationBatchSize)
		}
		if strings.EqualFold(value.Generation.Name(), value.Embedding.Name()) {
			return errors.New("embedding and generation models must have distinct GGUF filenames")
		}
	}
	if len(value.Integrations) == 0 {
		return errors.New("select at least one integration")
	}
	for _, integration := range value.Integrations {
		if _, ok := agent.Lookup(integration); !ok {
			return errors.New("unknown integration: " + integration)
		}
	}
	seen := map[string]bool{}
	for _, integration := range value.Integrations {
		if seen[integration] {
			return errors.New("duplicate integration")
		}
		seen[integration] = true
	}
	return nil
}

func (value Config) Enabled(name string) bool {
	return slices.Contains(value.Integrations, name)
}
