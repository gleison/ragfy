package config

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestSaveAndLoadCustomConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.json")
	gpuLayers := int32(0)
	generation := DefaultGenerationConfig()
	generation.Threads = 2
	generation.GPULayers = &gpuLayers
	generation.MicroBatchSize = 256
	configuration := Config{
		Version:      CurrentVersion,
		Embedding:    EmbeddingConfig{URI: "https://example.com/model.gguf", SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Pooling: "auto"},
		Integrations: []string{"codex"},
		Generation:   &generation,
	}
	if err := Save(path, configuration); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Embedding.URI != configuration.Embedding.URI || !loaded.Enabled("codex") || loaded.Enabled("claude") {
		t.Fatalf("loaded configuration = %#v", loaded)
	}
	if config := loaded.Generation; config == nil || config.Threads != 2 || config.GPULayers == nil || *config.GPULayers != 0 || config.MicroBatchSize != 256 {
		t.Fatalf("local generation controls were lost: %#v", config)
	}
}

func TestLoadRequiredDistinguishesMissingSetup(t *testing.T) {
	_, err := LoadRequired(filepath.Join(t.TempDir(), "config.json"))
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("LoadRequired error = %v", err)
	}
}

func TestConfigurationValidationRejectsInvalidModelsAndSelections(t *testing.T) {
	tests := []Config{
		{Version: CurrentVersion, Embedding: CustomEmbeddingConfig("https://example.com/model.bin"), Integrations: []string{"codex"}},
		{Version: CurrentVersion, Embedding: DefaultEmbeddingConfig(), Integrations: nil},
		{Version: CurrentVersion, Embedding: DefaultEmbeddingConfig(), Integrations: []string{"codex", "claude", "codex"}},
	}
	for _, test := range tests {
		if err := test.Validate(); err == nil {
			t.Fatalf("invalid configuration accepted: %#v", test)
		}
	}
}
