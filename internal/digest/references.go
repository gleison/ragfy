package digest

import (
	"fmt"
	"sort"
	"strings"

	"ragfy/internal/knowledge"
)

type EvidenceReferences map[string]messageEvidence

type messageEvidence struct {
	role string
	text string
}

func ReferenceWindow(spine string, window int) (string, EvidenceReferences) {
	messages := transcriptMessages(spine)
	references := make(EvidenceReferences, len(messages))
	var numbered strings.Builder
	for position, message := range messages {
		role, content, _ := strings.Cut(message, ": ")
		id := fmt.Sprintf("W%dM%d", window, position+1)
		references[id] = messageEvidence{role: role, text: content}
		fmt.Fprintf(&numbered, "[%s] %s\n\n", id, message)
	}
	return numbered.String(), references
}

func ReferencedPrompt(project, numberedWindow string) string {
	const evidence = "For evidence, return one message ID or a comma-separated list of message IDs that together directly support the claim. Copy IDs without brackets or quotes around individual IDs. Write the record in the language of the evidence."
	const acceptance = `For preferences and decisions, use "explicit" when evidence points to a USER message that directly states the knowledge. Set acceptance_evidence to "". Use "implicit" only when evidence points to an earlier assistant proposal and acceptance_evidence points to a later USER message whose instruction or action clearly relies on it. A brief acknowledgment can be implicit acceptance only when it immediately follows one concrete proposal and unambiguously refers to it; silence and unrelated questions are insufficient.`
	return sourcePrompt(project, "coding-assistant session transcript", "Transcript", numberedWindow, acceptance, evidence)
}

func (references EvidenceReferences) Parse(text, spine string) ([]knowledge.Document, Audit, error) {
	return parseRecords(text, spine, references)
}

// WindowResponse keeps each model response tied to the IDs it was shown.
type WindowResponse struct {
	Text       string
	References EvidenceReferences
}

func MergeWindowResponses(responses []WindowResponse, spine string) ([]knowledge.Document, Audit, error) {
	batches := make([]extractionBatch, 0, len(responses))
	for index, response := range responses {
		data, err := decodeRecords(response.Text)
		if err != nil {
			return nil, Audit{}, fmt.Errorf("window %d: %w", index+1, err)
		}
		batches = append(batches, extractionBatch{data: data, references: response.References})
	}
	documents, audit := validateBatches(batches, spine, true)
	return documents, audit, nil
}

func (references EvidenceReferences) Resolve(value string) (string, bool) {
	parts := strings.Split(value, ",")
	texts := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		id := strings.TrimSpace(part)
		message, found := references[id]
		if !found || message.text == "" {
			return "", false
		}
		if !seen[id] {
			texts = append(texts, message.text)
			seen[id] = true
		}
	}
	return strings.Join(texts, "\n\n"), true
}

func (references EvidenceReferences) validateAcceptance(evidence, acceptance, acceptanceEvidence, spine string) (bool, string) {
	explicit := acceptance != "implicit"
	if !explicit && references.IsShortAcceptance(acceptanceEvidence) {
		if proposal := references.PrecedingProposal(acceptanceEvidence); proposal != "" && proposal == strings.TrimSpace(evidence) {
			return true, ""
		}
		return false, "implicit_acceptance_not_from_later_user"
	}
	latestClaim := -1
	for _, part := range strings.Split(evidence, ",") {
		claim, found := references[strings.TrimSpace(part)]
		if !found || claim.text == "" {
			return false, "evidence_not_in_transcript"
		}
		if explicit && claim.role != "USER" {
			return false, "evidence_not_from_user"
		}
		if !explicit && claim.role == "USER" {
			return false, "implicit_claim_not_from_assistant"
		}
		latestClaim = max(latestClaim, strings.LastIndex(spine, claim.role+": "+claim.text))
	}
	if explicit {
		return true, ""
	}
	for _, part := range strings.Split(acceptanceEvidence, ",") {
		confirmation, found := references[strings.TrimSpace(part)]
		first := strings.Index(spine, confirmation.role+": "+confirmation.text)
		if !found || confirmation.role != "USER" || latestClaim < 0 || first <= latestClaim {
			return false, "implicit_acceptance_not_from_later_user"
		}
	}
	return true, ""
}

// For repeated text, the first target occurrence must follow the last occurrence of each cited message.
func (references EvidenceReferences) MessageFollowsAllEvidence(spine, evidenceIDs, messageID string) bool {
	message, found := references[messageID]
	if !found || message.text == "" {
		return false
	}
	messageStart := strings.Index(spine, message.text)
	for _, evidenceID := range strings.Split(evidenceIDs, ",") {
		citedMessage, found := references[strings.TrimSpace(evidenceID)]
		if !found || citedMessage.text == "" {
			return false
		}
		lastEvidenceStart := strings.LastIndex(spine, citedMessage.text)
		if lastEvidenceStart < 0 || messageStart < lastEvidenceStart+len(citedMessage.text) {
			return false
		}
	}
	return true
}

// LaterPassages ranks literal excerpts from later messages by shared topic terms.
// Repeated messages in overlapping windows contribute a single passage.
func (references EvidenceReferences) LaterPassages(spine, evidence, claim string, limit int) []EvidencePassage {
	terms := knowledgeTerms(claim)
	var ranked []EvidencePassage
	for id, message := range references {
		if !references.MessageFollowsAllEvidence(spine, evidence, id) {
			continue
		}
		best := EvidencePassage{ID: id, offset: strings.Index(spine, message.text)}
		for _, line := range strings.Split(message.text, "\n") {
			line = strings.TrimSpace(line)
			score := 0
			for term := range knowledgeTerms(line) {
				if _, shared := terms[term]; shared {
					score += len(term)
				}
			}
			if score >= 8 && score > best.score {
				best.Text = truncate(line, 1600)
				best.score = score
			}
		}
		if best.score > 0 {
			ranked = append(ranked, best)
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		if ranked[i].offset != ranked[j].offset {
			return ranked[i].offset > ranked[j].offset
		}
		return ranked[i].ID < ranked[j].ID
	})
	var selected []EvidencePassage
	seen := make(map[string]bool)
	for _, passage := range ranked {
		if !seen[passage.Text] {
			selected = append(selected, passage)
			seen[passage.Text] = true
			if len(selected) == limit {
				break
			}
		}
	}
	sort.SliceStable(selected, func(i, j int) bool { return selected[i].offset > selected[j].offset })
	return selected
}

type EvidencePassage struct {
	ID     string
	Text   string
	score  int
	offset int
}

// LaterFactMatch returns only evidence that follows all support for the earlier claim.
func (references EvidenceReferences) LaterFactMatch(spine, earlierIDs, laterIDs, earlierClaim, laterClaim string) (float64, string) {
	score := knowledgeOverlap(earlierClaim, laterClaim)
	if score == 0 {
		return 0, ""
	}
	var evidence []string
	for _, field := range strings.Split(laterIDs, ",") {
		id := strings.TrimSpace(field)
		if references.MessageFollowsAllEvidence(spine, earlierIDs, id) {
			evidence = append(evidence, references[id].text)
		}
	}
	if len(evidence) == 0 {
		return 0, ""
	}
	return score, strings.Join(evidence, "\n\n")
}

func (references EvidenceReferences) NearbyUserMessages(evidence string) map[string]string {
	result := make(map[string]string)
	for _, field := range strings.Split(evidence, ",") {
		id := strings.TrimSpace(field)
		if _, ok := references[id]; !ok {
			continue
		}
		var window, position int
		if count, _ := fmt.Sscanf(id, "W%dM%d", &window, &position); count != 2 {
			continue
		}
		for offset := -2; offset <= 2; offset++ {
			nearby := fmt.Sprintf("W%dM%d", window, position+offset)
			if message := references[nearby]; message.role == "USER" && references.DecisionNonAcceptanceReason(nearby) == "" {
				result[nearby] = message.text
			}
		}
	}
	return result
}

func (references EvidenceReferences) PrecedingProposal(userID string) string {
	userID = strings.TrimSpace(userID)
	if references[userID].role != "USER" {
		return ""
	}
	var window, position int
	if count, _ := fmt.Sscanf(userID, "W%dM%d", &window, &position); count != 2 {
		return ""
	}
	id := fmt.Sprintf("W%dM%d", window, position-1)
	message := references[id]
	if message.role == "" || message.role == "USER" || message.text == "" ||
		(references.IsShortAcceptance(userID) && asksForChoice(message.text)) {
		return ""
	}
	return id
}

func asksForChoice(text string) bool {
	text = normalizedText(text)
	for _, phrase := range []string{"qual opção", "qual das opções", "qual alternativa", "qual você prefere", "which option", "which alternative", "which do you prefer", "which would you prefer"} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

func (references EvidenceReferences) IsShortAcceptance(id string) bool {
	text, ok := references.Resolve(id)
	if !ok {
		return false
	}
	normalized := strings.Trim(normalizedText(text), " .!,")
	switch normalized {
	case "ok", "okay", "sim", "yes", "de acordo", "concordo", "pode seguir", "go ahead", "agreed", "sounds good":
		return true
	}
	return false
}

func (references EvidenceReferences) HasDirectDecisionEvidence(ids string) bool {
	for _, field := range strings.Split(ids, ",") {
		id := strings.TrimSpace(field)
		text := strings.TrimSpace(references[id].text)
		if references.DecisionNonAcceptanceReason(id) != "" || references.IsShortAcceptance(id) {
			continue
		}
		if !strings.HasSuffix(text, "?") {
			return true
		}
		for _, clause := range decisionClauses(text) {
			if decisionChange.MatchString(normalizedText(clause)) {
				return true
			}
		}
	}
	return false
}
