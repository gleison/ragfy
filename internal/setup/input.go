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
	if err := askGenerationResources(input, output, current, &generation); err != nil {
		return nil, err
	}
	return &generation, nil
}

func askGenerationResources(input *bufio.Reader, output io.Writer, current, generation *appconfig.GenerationConfig) error {
	gpuLayers := int32(-1)
	adaptive := "no"
	if current != nil {
		if current.AdaptiveResources {
			adaptive = "yes"
		}
		generation.Threads = current.Threads
		generation.MicroBatchSize = current.MicroBatchSize
		if current.GPULayers != nil {
			gpuLayers = *current.GPULayers
		}
	}

	threads, err := askResourceValue(input, output, "CPU threads (0 = no override; ceiling in adaptive mode)", generation.Threads, 0, 1<<31-1)
	if err != nil {
		return err
	}
	gpuLayers, err = askResourceValue(input, output, "GPU layers (-1 = runtime default, 0 = no layer offload)", gpuLayers, -1, 1<<31-1)
	if err != nil {
		return err
	}
	microbatch, err := askResourceValue(input, output, "Microbatch size (0 = default 2048)", int32(generation.MicroBatchSize), 0, appconfig.LocalGenerationBatchSize)
	if err != nil {
		return err
	}

	fmt.Fprintf(output, "Adjust CPU and GPU usage and wait for memory automatically (yes or no) [%s]: ", adaptive)
	choice, err := readLine(input)
	if err != nil {
		return err
	}
	if choice != "" {
		adaptive = strings.ToLower(choice)
	}
	if adaptive != "yes" && adaptive != "no" {
		return fmt.Errorf("adaptive resources requires yes or no")
	}

	generation.AdaptiveResources = adaptive == "yes"
	generation.Threads = threads
	generation.GPULayers = nil
	if gpuLayers >= 0 {
		generation.GPULayers = &gpuLayers
	}
	generation.MicroBatchSize = uint32(microbatch)
	return nil
}

func askResourceValue(input *bufio.Reader, output io.Writer, label string, current, minimum, maximum int32) (int32, error) {
	fmt.Fprintf(output, "%s [%d]: ", label, current)
	text, err := readLine(input)
	if err != nil || text == "" {
		return current, err
	}
	value, err := strconv.ParseInt(text, 10, 32)
	if err != nil || value < int64(minimum) || value > int64(maximum) {
		return 0, fmt.Errorf("%s requires an integer between %d and %d", label, minimum, maximum)
	}
	return int32(value), nil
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
