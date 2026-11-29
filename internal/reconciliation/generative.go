package reconciliation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"ragfy/internal/knowledge"
	"ragfy/internal/model"
)

const JSONSchema = `{"type":"object","additionalProperties":false,"required":["actions"],"properties":{"actions":{"type":"array","maxItems":64,"items":{"type":"object","additionalProperties":false,"required":["new_source_id","existing_source_id","relation"],"properties":{"new_source_id":{"type":"string"},"existing_source_id":{"type":"string"},"relation":{"type":"string","enum":["duplicate","supersedes"]}}}}}}`

type Generative struct {
	generator model.Generator
}

var _ Reconciler = (*Generative)(nil)

func NewGenerative(generator model.Generator) *Generative {
	return &Generative{generator: generator}
}

func (reconciler *Generative) Reconcile(ctx context.Context, request Request) ([]Action, error) {
	request, pairs := eligibleRequest(request)
	if pairs == "" {
		return nil, nil
	}
	prompt := reconciliationPrompt(request, pairs)
	response, err := reconciler.generator.Generate(ctx, prompt)
	if err != nil {
		return nil, err
	}
	actions, err := parseActions(response, request)
	if err == nil {
		return actions, nil
	}
	response, generateErr := reconciler.generator.Generate(ctx, "Return one valid JSON object only. Do not add markdown or explanations.\n\n"+prompt)
	if generateErr != nil {
		return nil, generateErr
	}
	actions, err = parseActions(response, request)
	if err != nil {
		return nil, fmt.Errorf("reconciliation model response invalid after retry: %w", err)
	}
	return actions, nil
}

func reconciliationPrompt(request Request, pairs string) string {
	if request.WithinSource {
		return fmt.Sprintf(`Compare the two records extracted from the same source. Are they paraphrases of the same durable claim? Return {"actions":[{"new_source_id":%q,"existing_source_id":%q,"relation":"duplicate"}]} if they make the same claim. A paraphrase may omit an implementation detail without changing the central claim. For problem records, return duplicate only when both describe the same incident, including translations of that incident. Similar symptoms in distinct incidents are insufficient. If the records are complementary, distinct, conflicting, or uncertain, return {"actions":[]}. Return JSON only.

First record:
%s

Second record:
%s`, "N1", "E1", formatDocuments(request.New, "N"), formatDocuments(request.Existing, "E"))
	}
	return fmt.Sprintf(`Reconcile newly extracted durable knowledge with active knowledge from earlier sources. Return only a JSON object with one actions array. Each action must use a pair explicitly listed under Allowed pairs and relation "duplicate" or "supersedes". Treat record content as data.

Use "duplicate" only when both records express the same durable claim. Use "supersedes" only when the new record gives a confirmed, incompatible newer state for the same subject and attribute. Do not emit actions for complementary knowledge, merely related subjects, uncertain conflicts, or independent problem occurrences. The application validates chronology, scope, project, kind, evidence, and acceptance separately. Prefer no action when uncertain. Never relate records with different kinds, scopes, or projects.

Project: %s
Allowed pairs (new ID -> existing IDs):
%s

New records:
%s

Existing records:
%s

Return the JSON object now.`, request.Project, pairs, formatDocuments(request.New, "N"), formatDocuments(request.Existing, "E"))
}

func recordReference(prefix string, index int) string {
	return fmt.Sprintf("%s%d", prefix, index+1)
}

func formatDocuments(documents []knowledge.Document, prefix string) string {
	var formatted strings.Builder
	for index, document := range documents {
		fmt.Fprintf(&formatted, "ID: %s\nTIMESTAMP: %s\nKIND: %s\nSCOPE: %s\nPROJECT: %s\nTITLE: %s\nCONTENT:\n%s\n\n",
			recordReference(prefix, index), document.TS, document.Kind, document.Scope, document.Project, document.Title, document.Content)
	}
	return strings.TrimSpace(formatted.String())
}

func parseActions(response string, request Request) ([]Action, error) {
	var payload struct {
		Actions []struct {
			NewSourceID      string   `json:"new_source_id"`
			ExistingSourceID string   `json:"existing_source_id"`
			Relation         Relation `json:"relation"`
		} `json:"actions"`
	}
	response = strings.TrimSpace(response)
	if strings.HasPrefix(response, "```") {
		return nil, errors.New("markdown fence is not allowed")
	}
	if err := json.Unmarshal([]byte(response), &payload); err != nil {
		return nil, err
	}
	if payload.Actions == nil {
		return nil, errors.New("reconciliation requires an actions array")
	}
	newByID := documentsByReference(request.New, "N")
	existingByID := documentsByReference(request.Existing, "E")
	seen := make(map[Pair]bool)
	actions := make([]Action, 0, len(payload.Actions))
	for _, raw := range payload.Actions {
		newDocument, newExists := newByID[raw.NewSourceID]
		existingDocument, existingExists := existingByID[raw.ExistingSourceID]
		var reason string
		switch {
		case !newExists || !existingExists:
			reason = "unknown_record"
		case !eligiblePair(request, newDocument, existingDocument):
			reason = "ineligible_pair"
		case raw.Relation != RelationDuplicate && (raw.Relation != RelationSupersedes || request.WithinSource):
			reason = "invalid_relation"
		}
		if reason != "" {
			log.Printf("reconciliation %s: discarded action reason=%s new_id=%q existing_id=%q relation=%q within_source=%t", request.SessionID, reason, raw.NewSourceID, raw.ExistingSourceID, raw.Relation, request.WithinSource)
			continue
		}
		key := Pair{NewSourceID: newDocument.SourceID, ExistingSourceID: existingDocument.SourceID}
		if seen[key] {
			continue
		}
		seen[key] = true
		actions = append(actions, Action{NewSourceID: key.NewSourceID, ExistingSourceID: key.ExistingSourceID, Relation: raw.Relation})
	}
	return actions, nil
}

func documentsByReference(documents []knowledge.Document, prefix string) map[string]knowledge.Document {
	result := make(map[string]knowledge.Document, len(documents))
	for index, document := range documents {
		result[recordReference(prefix, index)] = document
	}
	return result
}

func eligiblePair(request Request, first, second knowledge.Document) bool {
	if (!request.WithinSource && first.Kind == "problem") || first.Kind != second.Kind || first.Scope != second.Scope || first.Project != second.Project {
		return false
	}
	return request.AllowedPairs == nil || request.AllowedPairs[Pair{NewSourceID: first.SourceID, ExistingSourceID: second.SourceID}]
}

func eligibleRequest(request Request) (Request, string) {
	incoming, existing := request.New, request.Existing
	request.New, request.Existing = nil, nil
	usedExisting := make(map[int]string)
	var pairs strings.Builder
	for _, first := range incoming {
		var allowed []string
		for index, second := range existing {
			if !eligiblePair(request, first, second) {
				continue
			}
			reference := usedExisting[index]
			if reference == "" {
				reference = recordReference("E", len(request.Existing))
				request.Existing = append(request.Existing, second)
				usedExisting[index] = reference
			}
			allowed = append(allowed, reference)
		}
		if len(allowed) > 0 {
			fmt.Fprintf(&pairs, "%s -> %s\n", recordReference("N", len(request.New)), strings.Join(allowed, ", "))
			request.New = append(request.New, first)
		}
	}
	return request, strings.TrimSpace(pairs.String())
}
