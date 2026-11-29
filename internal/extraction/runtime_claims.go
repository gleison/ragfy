package extraction

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"ragfy/internal/digest"
	"ragfy/internal/knowledge"
)

var (
	databaseLocationPattern  = regexp.MustCompile(`(?i)(?:database(?: file)?|banco(?: de dados)?|sqlite)\s*(?:(?:at|is|in|em|fica em|está em|é|:)\s*)?[\x60"']*$`)
	searchCausePattern       = regexp.MustCompile(`(?i)(?:\bsearch\b|\bbusca\b)[^.\n]{0,70}(?:consum|exceed|took|levou|exced|demor|ultrapass)|(?:consum|exced|demor|ultrapass)[^.\n]{0,70}(?:\bbusca\b|\bsearch\b)`)
	embeddingDurationPattern = regexp.MustCompile(`(?i)\bembedding\b\s*(?:=|(?:levou|took|durou|de)\s+)\s*([0-9]+(?:[.,][0-9]+)?)\s*(ms|segundos?|seconds?|s)\b`)
	searchDurationPattern    = regexp.MustCompile(`(?i)\b(?:search|busca)\b\s*(?:=|(?:levou|took|durou|de)\s+)\s*([0-9]+(?:[.,][0-9]+)?)\s*(ms|segundos?|seconds?|s)\b|([0-9]+(?:[.,][0-9]+)?)\s*(ms|s)\s+(?:na busca|in search)\b`)
)

func checkRuntimeClaims(request Request, documents []knowledge.Document, references digest.EvidenceReferences, audit *digest.Audit) []knowledge.Document {
	retained := documents[:0]
	for _, document := range documents {
		if databaseConfusedWithLog(request, document) {
			audit.DiscardReviewedRecord(document, "database_path_is_service_log")
			continue
		}
		if document.Kind == "problem" && strings.Contains(strings.ToLower(document.Title), "recall") {
			_, cause, _ := strings.Cut(document.Content, "\nROOT CAUSE: ")
			if searchCausePattern.MatchString(cause) {
				evidenceIDs, _ := document.Metadata["evidence_ids"].(string)
				fixRecallCause(request.Spine, evidenceIDs, &document, references, audit)
			}
		}
		retained = append(retained, document)
	}
	return retained
}

func databaseConfusedWithLog(request Request, document knowledge.Document) bool {
	if document.Kind != "fact" || request.DatabasePath == "" || request.ServiceLogPath == "" ||
		filepath.Clean(request.DatabasePath) == filepath.Clean(request.ServiceLogPath) {
		return false
	}
	claim := strings.ToLower(factClaim(document))
	logPath := strings.ToLower(request.ServiceLogPath)
	before, _, found := strings.Cut(claim, logPath)
	return found && databaseLocationPattern.MatchString(before)
}

func fixRecallCause(spine, evidenceIDs string, document *knowledge.Document, references digest.EvidenceReferences, audit *digest.Audit) {
	var measurement time.Duration
	var evidenceID, quote string
	for _, passage := range references.LaterPassages(spine, evidenceIDs, "recall timeout embedding search busca cancelamento", 8) {
		embedding := embeddingDurationPattern.FindStringSubmatch(strings.ReplaceAll(passage.Text, "*", ""))
		search := searchDurationPattern.FindStringSubmatch(strings.ReplaceAll(passage.Text, "*", ""))
		if len(embedding) == 0 || len(search) == 0 {
			continue
		}
		value, unit := search[1], search[2]
		if value == "" {
			value, unit = search[3], search[4]
		}
		searchTime, searchErr := time.ParseDuration(strings.ReplaceAll(value, ",", ".") + durationUnit(unit))
		embedTime, embedErr := time.ParseDuration(strings.ReplaceAll(embedding[1], ",", ".") + durationUnit(embedding[2]))
		if searchErr != nil || embedErr != nil || searchTime != 0 || embedTime <= 0 {
			continue
		}
		if measurement != 0 && measurement != embedTime {
			measurement, evidenceID, quote = 0, "", ""
			break
		}
		measurement, evidenceID, quote = embedTime, passage.ID, passage.Text
	}
	cause := "Causa não confirmada. A etapa que registrou o cancelamento não estabelece qual etapa consumiu o prazo."
	if measurement > 0 {
		cause = fmt.Sprintf("Na ocorrência medida, o embedding levou %s e a busca registrou 0s. O cancelamento foi registrado na busca; a medição atribui o tempo ao embedding.", measurement)
	}
	audit.CorrectRecallCause(document, cause, quote, evidenceID)
}

func durationUnit(unit string) string {
	if strings.EqualFold(unit, "ms") {
		return "ms"
	}
	return "s"
}
