package extraction

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"ragfy/internal/digest"
	"ragfy/internal/knowledge"
)

func TestGroundingGrammarAndMarkdownRecovery(t *testing.T) {
	grammar, err := regexp.Compile("^(?:" + GroundingGrammar + ")$")
	if err != nil {
		t.Fatal(err)
	}
	const empty = "{\"rejections\":[]}"
	const rejection = "{\"rejections\":[{\"id\":\"fact-1\",\"reason\":\"contradicted_state\",\"passage_id\":\"W2M1\",\"quote\":\"ele disse \\\"ação\\\"\"}]}"
	for _, response := range []string{empty, rejection} {
		if !grammar.MatchString(response) {
			t.Fatalf("grammar rejected valid response %s", response)
		}
	}
	for _, response := range []string{"{}", "text " + empty, "{\"rejections\":null}", "{\"rejections\":[{\"id\":\"fact-1\",\"reason\":\"unknown\",\"passage_id\":\"\",\"quote\":\"\"}]}"} {
		if grammar.MatchString(response) {
			t.Fatalf("grammar accepted invalid response %s", response)
		}
	}
	if items, err := parseGroundingResponse("\x60\x60\x60JSON\n" + rejection + "\n\x60\x60\x60"); err != nil || len(items) != 1 {
		t.Fatalf("expected fenced response to parse, got %#v, %v", items, err)
	}
	if _, err := parseGroundingResponse("{\"rejections\":["); !errors.Is(err, errGroundingTruncated) {
		t.Fatalf("expected truncation, got %v", err)
	}
	if _, err := parseGroundingResponse(empty + "{}"); err == nil {
		t.Fatal("expected a second object to be rejected")
	}
}

func TestGroundingSplitsTruncatedBatchAndRetriesInvalidShape(t *testing.T) {
	generator := &responseGenerator{responses: []string{
		"{\"rejections\":[",
		"{}",
		"{\"rejections\":[]}",
		"invalid",
		"still invalid",
	}}
	extractor := NewGenerative(nil, nil, generator)
	batch := []knowledge.Document{{SourceID: "fact-1", Kind: "fact"}, {SourceID: "fact-2", Kind: "fact"}}
	result, err := extractor.verifyGroundingBatch(context.Background(), Request{}, batch, nil)
	if err != nil || result.verified != 1 || len(result.rejected) != 0 || generator.calls != 5 {
		t.Fatalf("expected one verified and one unverified candidate, got %#v calls=%d err=%v", result, generator.calls, err)
	}
}

func TestGroundingKeepsConfirmedFactAndNarrowsMixedClaim(t *testing.T) {
	spine := "CODEX: O SQLite grava a sessão em uma única transação.\n\nCODEX: A deduplicação roda nos modos local e harness.\n\nCODEX: O SQLite grava a fonte e os registros em uma única transação."
	_, refs := digest.ReferenceWindow(spine, 1)
	response := `{"problems":[],"decisions":[],"preferences":[],"facts":[
		{"fact":"O SQLite grava a sessão em uma única transação","evidence":"W1M1","visibility":"project"},
		{"fact":"A deduplicação roda nos modos local e harness e compara apenas texto idêntico","evidence":"W1M2","visibility":"project"}]}`
	documents, audit, err := digest.MergeWindowResponses([]digest.WindowResponse{{Text: response, References: refs}}, spine)
	if err != nil {
		t.Fatal(err)
	}
	verifier := &responseGenerator{responses: []string{
		`{"rejections":[
			{"id":"fact-0","reason":"contradicted_state","passage_id":"W1M3","quote":"O SQLite grava a fonte e os registros em uma única transação."},
			{"id":"fact-1","reason":"unsupported_claim","passage_id":"","quote":""}]}`,
	}}
	reviewer := &responseGenerator{responses: []string{
		`{"relation":"complements"}`,
		`{"relation":"complements","quote":"A deduplicação roda nos modos local e harness.","new_state":"A deduplicação roda nos modos local e harness.","subject":"deduplicação","verb":"roda"}`,
	}}
	extractor := NewGenerative(nil, reviewer, verifier)
	retained, err := extractor.verifyGrounding(context.Background(), Request{Spine: spine}, documents, refs, &audit)
	if err != nil || len(retained) != 2 || reviewer.calls != 2 {
		t.Fatalf("expected both supported facts, got %#v, reviewer calls=%d, err=%v", retained, reviewer.calls, err)
	}
	if retained[0].Title != "O SQLite grava a sessão em uma única transação" ||
		retained[1].Title != "A deduplicação roda nos modos local e harness." ||
		retained[1].Metadata["evidence_ids"] != "W1M2" || audit.Rejected["partially_unsupported_claim"] != 1 {
		t.Fatalf("unexpected retained facts or audit: %#v (%s)", retained, audit.Summary())
	}
}
