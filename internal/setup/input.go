package setup

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"

	"ragfy/internal/agent"

	appconfig "ragfy/internal/config"
)

func askConfiguration(input io.Reader, output io.Writer, current appconfig.Config) (appconfig.Config, error) {
	reader := bufio.NewReader(input)
	fmt.Fprintln(output, "Ragfy setup")
	fmt.Fprintln(output)
	fmt.Fprintf(output, "Embedding model URI [%s]: ", current.Embedding.URI)
	uri, err := readLine(reader)
	if err != nil {
		return appconfig.Config{}, err
	}
	if uri == "" {
		uri = current.Embedding.URI
	}
	embedding := current.Embedding
	if uri != current.Embedding.URI {
		if uri == appconfig.DefaultEmbeddingURI {
			embedding = appconfig.DefaultEmbeddingConfig()
		} else {
			embedding = appconfig.CustomEmbeddingConfig(uri)
		}
	}
	if err := embedding.Validate(); err != nil {
		return appconfig.Config{}, err
	}

	fmt.Fprintln(output, "\nIntegrations (enter a comma-separated selection):")
	for index, definition := range agent.Definitions() {
		fmt.Fprintf(output, "  [%s] %d. %s\n", checkbox(current.Enabled(definition.Name)), index+1, definition.Label)
	}
	fmt.Fprintf(output, "Selection [%s]: ", selectionLabel(current.Integrations))
	selection, err := readLine(reader)
	if err != nil {
		return appconfig.Config{}, err
	}
	integrations := current.Integrations
	if selection != "" {
		integrations, err = parseIntegrations(selection)
		if err != nil {
			return appconfig.Config{}, err
		}
	}
	result := appconfig.Config{Version: appconfig.CurrentVersion, Embedding: embedding, Integrations: integrations}
	result.Generation, err = askGenerationConfig(reader, output, current.Generation)
	if err != nil {
		return appconfig.Config{}, err
	}
	return result, result.Validate()
}

func askGenerationConfig(input *bufio.Reader, output io.Writer, current *appconfig.GenerationConfig) (*appconfig.GenerationConfig, error) {
	mode := "agent"
	if current != nil {
		mode = "local"
	}
	fmt.Fprintf(output, "\nKnowledge generation (agent or local) [%s]: ", mode)
	choice, err := readLine(input)
	if err != nil {
		return nil, err
	}
	if choice != "" {
		mode = strings.ToLower(choice)
	}
	switch mode {
	case "agent":
		return nil, nil
	case "local":
		return askGenerationModel(input, output, current)
	default:
		return nil, fmt.Errorf("unknown knowledge generation mode %q", mode)
	}
}

func askGenerationModel(input *bufio.Reader, output io.Writer, current *appconfig.GenerationConfig) (*appconfig.GenerationConfig, error) {
	generation := appconfig.DefaultGenerationConfig()
	if current != nil && current.URI != generation.URI {
		generation = *current
	}
	fmt.Fprintf(output, "Generation model URI [%s]: ", generation.URI)
	uri, err := readLine(input)
	if err != nil {
		return nil, err
	}
	switch uri {
	case "":
	case appconfig.DefaultGenerationModel, appconfig.DefaultGenerationURI:
		generation = appconfig.DefaultGenerationConfig()
	default:
		if uri != generation.URI {
			generation = appconfig.GenerationConfig{URI: uri}
		}
	}
	return &generation, nil
}

func readLine(reader *bufio.Reader) (string, error) {
	line, err := reader.ReadString('\n')
	if err == io.EOF {
		return strings.TrimSpace(line), nil
	}
	return strings.TrimSpace(line), err
}

func checkbox(enabled bool) string {
	if enabled {
		return "x"
	}
	return " "
}

func selectionLabel(integrations []string) string {
	labels := make([]string, 0, len(integrations))
	definitions := agent.Definitions()
	for _, integration := range integrations {
		for index, definition := range definitions {
			if definition.Name == integration {
				labels = append(labels, strconv.Itoa(index+1))
				break
			}
		}
	}
	return strings.Join(labels, ",")
}

func parseIntegrations(value string) ([]string, error) {
	var result []string
	seen := map[string]bool{}
	definitions := agent.Definitions()
	for _, raw := range strings.FieldsFunc(strings.ToLower(value), func(r rune) bool { return r == ',' || r == ' ' }) {
		name := ""
		for index, definition := range definitions {
			label := strings.ToLower(strings.ReplaceAll(definition.Label, " ", "-"))
			if raw == strconv.Itoa(index+1) || raw == definition.Name || raw == label {
				name = definition.Name
				break
			}
		}
		if name == "" {
			return nil, fmt.Errorf("unknown integration selection %q", raw)
		}
		if !seen[name] {
			result = append(result, name)
			seen[name] = true
		}
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("select at least one integration")
	}
	return result, nil
}
