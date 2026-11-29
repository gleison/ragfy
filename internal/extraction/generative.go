package extraction

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"strings"
	"unicode"
	"unicode/utf8"

	"ragfy/internal/digest"
	"ragfy/internal/knowledge"
	"ragfy/internal/model"
)

type Generative struct {
	generator         model.Generator
	windowCharacters  int
	overlapCharacters int
	reviewer          model.Generator
	verifier          model.Generator
	decisionReviewer  model.Generator
}

const (
	defaultWindowBytes  = 20_000
	defaultOverlapBytes = 2_000
)

var _ Extractor = (*Generative)(nil)

func NewGenerative(generator, reviewer, verifier model.Generator) *Generative {
	return &Generative{generator: generator, reviewer: reviewer, verifier: verifier, windowCharacters: defaultWindowBytes, overlapCharacters: defaultOverlapBytes}
}

func (extractor *Generative) WithDecisionRecovery(generator model.Generator) *Generative {
	extractor.decisionReviewer = generator
	return extractor
}

func (extractor *Generative) Extract(ctx context.Context, request Request) ([]knowledge.Document, error) {
	windows := extractor.extractionWindows(request)
	responses := make([]string, 0, len(windows))
	var references digest.EvidenceReferences
	var windowResponses []digest.WindowResponse
	if isSession(request) {
		references = make(digest.EvidenceReferences)
	}
	for index, window := range windows {
		label := fmt.Sprintf("window %d/%d", index+1, len(windows))
		prompt := extractor.extractionPrompt(request, window)
		parse := digest.ParseRecordsWithAudit
		var windowReferences digest.EvidenceReferences
		if references != nil {
			var numbered string
			numbered, windowReferences = digest.ReferenceWindow(window, index+1)
			maps.Copy(references, windowReferences)
			prompt = extractionGuidance + "\n\n" + digest.ReferencedPrompt(request.Project, numbered)
			parse = windowReferences.Parse
		}
		response, err := extractor.generateJSON(ctx, request.SessionID, label, prompt, window, parse)
		if err != nil {
			return nil, err
		}
		if references != nil {
			windowResponses = append(windowResponses, digest.WindowResponse{Text: response, References: windowReferences})
		} else {
			responses = append(responses, response)
		}
	}

	var documents []knowledge.Document
	var audit digest.Audit
	var err error
	if references != nil {
		log.Printf("digest %s: merging extraction windows=%d", request.SessionID, len(windows))
		documents, audit, err = digest.MergeWindowResponses(windowResponses, request.Spine)
	} else {
		response := responses[0]
		if len(responses) > 1 {
			log.Printf("digest %s: consolidating extraction provider=%s windows=%d spine_characters=%d", request.SessionID, request.Provider, len(windows), len(request.Spine))
			response, err = extractor.consolidate(ctx, request, responses)
			if err != nil {
				return nil, err
			}
		}
		documents, audit, err = digest.ParseRecordsWithAudit(response, request.Spine)
	}
	if err != nil {
		return nil, fmt.Errorf("validate final digest response: %w", err)
	}
	if references != nil {
		documents, err = extractor.reviewCurrentFacts(ctx, request, documents, references, &audit)
		if err != nil {
			return nil, err
		}
		if extractor.verifier != nil {
			documents = checkRuntimeClaims(request, documents, references, &audit)
			if extractor.decisionReviewer != nil {
				documents, err = extractor.recoverDecisions(ctx, request, documents, references, &audit)
				if err != nil {
					return nil, err
				}
			}
			documents, err = extractor.verifyGrounding(ctx, request, documents, references, &audit)
			if err != nil {
				return nil, err
			}
		}
		documents = audit.DeduplicateReviewedFacts(documents)
	}
	assignProjectScope(documents, request.Project, audit.AcceptedScopes)
	log.Printf("digest %s: extraction provider=%s windows=%d %s", request.SessionID, request.Provider, len(windows), audit.Summary())
	for _, discard := range audit.Discards {
		candidate, err := json.Marshal(discard.Candidate)
		if err != nil {
			log.Printf("digest %s: could not encode discarded candidate: %v", request.SessionID, err)
			continue
		}
		log.Printf("digest %s: discarded kind=%s position=%d reason=%s candidate=%s", request.SessionID, discard.Kind, discard.Position, discard.Reason, candidate)
	}
	return documents, nil
}

func (extractor *Generative) extractionWindows(request Request) []string {
	windows := digest.TranscriptWindows(request.Spine, extractor.windowCharacters, extractor.overlapCharacters)
	var boundedWindows []string
	for _, window := range windows {
		boundedWindows = append(boundedWindows, splitWindow(window, isSession(request))...)
	}
	return boundedWindows
}

func (extractor *Generative) extractionPrompt(request Request, window string) string {
	var prompt string
	if isSession(request) {
		prompt = digest.Prompt(request.Project, window)
	} else {
		prompt = digest.SourcePrompt(request.Project, request.Kind, request.Title, window)
	}
	return extractionGuidance + "\n\n" + prompt
}

func isSession(request Request) bool {
	return request.Kind == "" || request.Kind == "session"
}

func assignProjectScope(documents []knowledge.Document, project string, scopeCounts map[string]int) {
	if project == "" {
		return
	}
	for index := range documents {
		document := &documents[index]
		if document.Kind == "fact" && document.Scope == knowledge.ScopeGlobal && factNamesProject(*document, project) {
			document.Scope = knowledge.ScopeProject
			scopeCounts[string(knowledge.ScopeGlobal)]--
			scopeCounts[string(knowledge.ScopeProject)]++
		}
	}
}

const extractionGuidance = `Determine visibility from what the claim applies to. An implementation detail tied to the source project is project-scoped even if the technology is reusable. A convention intended to apply across projects is global.
Capture explicit user choices about architecture, dependencies, and defaults as decisions. Do not repeat a choice as a fact. Combine paraphrases of one claim into one record with its strongest evidence.`

func factNamesProject(document knowledge.Document, project string) bool {
	claim, _, _ := strings.Cut(document.Content, "\n")
	project = strings.ToLower(project)
	words := func(value string) []string {
		return strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_'
		})
	}
	for _, word := range words(claim) {
		if word == project {
			return true
		}
	}
	evidence, _ := document.Metadata["evidence"].(string)
	subject := strings.TrimLeft(strings.ToLower(strings.TrimSpace(evidence)), "`")
	for _, article := range []string{"the ", "o ", "a "} {
		subject = strings.TrimPrefix(subject, article)
	}
	tokens := words(subject)
	return len(tokens) > 0 && tokens[0] == project
}

type responseParser func(string, string) ([]knowledge.Document, digest.Audit, error)

func (extractor *Generative) consolidate(ctx context.Context, request Request, responses []string) (string, error) {
	prompt := digest.ConsolidationPrompt(request.Project, responses)
	if len(prompt) <= defaultWindowBytes {
		return extractor.generateJSON(ctx, request.SessionID, "consolidation", prompt, request.Spine, digest.ParseRecordsWithAudit)
	}
	combined := responses[0]
	for _, next := range responses[1:] {
		prompt := digest.ConsolidationPrompt(request.Project, []string{combined, next})
		var err error
		combined, err = extractor.generateJSON(ctx, request.SessionID, "consolidation", prompt, request.Spine, digest.ParseRecordsWithAudit)
		if err != nil {
			return "", err
		}
	}
	return combined, nil
}

func splitWindow(window string, transcript bool) []string {
	var speaker string
	if transcript {
		for _, prefix := range []string{"USER: ", "CODEX: ", "CLAUDE: "} {
			if strings.HasPrefix(window, prefix) {
				speaker = prefix
				break
			}
		}
	}
	var parts []string
	for len(window) > defaultWindowBytes {
		end := defaultWindowBytes
		for end > defaultWindowBytes-utf8.UTFMax+1 && !utf8.RuneStart(window[end]) {
			end--
		}
		parts = append(parts, window[:end])
		overlap := end - defaultOverlapBytes
		start := overlap
		for start > overlap-utf8.UTFMax+1 && !utf8.RuneStart(window[start]) {
			start--
		}
		window = speaker + window[start:]
	}
	return append(parts, window)
}

func (extractor *Generative) generateJSON(ctx context.Context, sessionID, label, prompt, evidenceSpine string, parse responseParser) (string, error) {
	response, err := extractor.generator.Generate(ctx, prompt)
	if err != nil {
		return "", err
	}
	if _, _, err = parse(response, evidenceSpine); err == nil {
		return response, nil
	}

	log.Printf("digest %s: invalid structured response in %s (%v); retrying once with strict JSON instructions", sessionID, label, err)
	retryPrompt := "Return one valid JSON object only. It must start with { and end with }. Do not add analysis, explanations, or markdown.\n\n" + prompt
	response, err = extractor.generator.Generate(ctx, retryPrompt)
	if err != nil {
		return "", err
	}
	if _, _, err = parse(response, evidenceSpine); err != nil {
		return "", fmt.Errorf("digest model response for %s did not contain valid JSON after retry: %w", label, err)
	}
	return response, nil
}
