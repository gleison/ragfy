package extraction

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"ragfy/internal/digest"
)

func TestRuntimeClaimsRejectLogAsDatabaseAndCorrectRecallCause(t *testing.T) {
	spine := "CODEX: The database is described in /data/ragfy/logs/service.log, and the database itself is memory.sqlite.\n\nCODEX: The recall hook logs cancellation while entering search.\n\nCODEX: The log measured recall search: embedding=4.646s search=0s error=context deadline exceeded."
	request := Request{Spine: spine, DatabasePath: "/data/ragfy/memory.sqlite", ServiceLogPath: "/data/ragfy/logs/service.log"}
	_, references := digest.ReferenceWindow(spine, 1)
	response := `{"problems":[{"problem":"Hook timeout during recall search phase","context":"Recall search logged the cancellation","solution":"Log durations for each step","root_cause":"The search phase consumes a significant portion of the deadline","evidence":"W1M2","visibility":"project"}],
		"facts":[{"fact":"The SQLite database is /data/ragfy/logs/service.log","evidence":"W1M1","visibility":"project"}],"preferences":[],"decisions":[]}`
	documents, audit, err := digest.MergeWindowResponses([]digest.WindowResponse{{Text: response, References: references}}, spine)
	if err != nil {
		t.Fatal(err)
	}
	retained := checkRuntimeClaims(request, documents, references, &audit)
	if len(retained) != 1 || retained[0].Kind != "problem" ||
		!strings.Contains(retained[0].Content, "embedding levou 4.646s e a busca registrou 0s") ||
		retained[0].Metadata["evidence_ids"] != "W1M2, W1M3" ||
		audit.Rejected["database_path_is_service_log"] != 1 || audit.Rejected["unsupported_cause_corrected"] != 1 {
		t.Fatalf("unexpected verified records: %#v (%s)", retained, audit.Summary())
	}
}

func TestDecisionRecoveryRequiresNearbyLiteralUserEvidence(t *testing.T) {
	spine := "CODEX: Sem a configuração, a deduplicação roda nos modos local e harness.\n\nUSER: Pode tirar a configuração que habilita / desabilita. Deveria estar sempre habilitado.\n\nCODEX: Removi a configuração de deduplicação."
	_, references := digest.ReferenceWindow(spine, 1)
	response := `{"problems":[],"facts":[],"preferences":[],"decisions":[
		{"decision":"Habilitar a deduplicação nos modos local e harness","evidence":"W1M1","acceptance":"explicit","visibility":"project"},
		{"decision":"Remover a validação de evidências","evidence":"W1M1","acceptance":"explicit","visibility":"project"}]}`
	documents, audit, err := digest.MergeWindowResponses([]digest.WindowResponse{{Text: response, References: references}}, spine)
	if err != nil {
		t.Fatal(err)
	}
	reviewer := &responseGenerator{responses: []string{
		`{"evidence_id":"W1M2","acceptance":"explicit"}`,
		`{"evidence_id":"W1M3","acceptance":"explicit"}`,
	}}
	extractor := NewGenerative(nil, nil, nil).WithDecisionRecovery(reviewer)
	decisions, err := extractor.recoverDecisions(context.Background(), Request{Spine: spine}, documents, references, &audit)
	if err != nil || len(decisions) != 1 || decisions[0].Metadata["evidence_ids"] != "W1M2" || audit.Rejected["evidence_not_from_user"] != 1 {
		t.Fatalf("expected one recovery with user evidence: %#v (%s): %v", decisions, audit.Summary(), err)
	}
}

func TestDecisionRecoveryDistinguishesQuestionAndContextualOK(t *testing.T) {
	for _, scenario := range []struct {
		name, spine, modelResponse string
		wantImplicit               bool
	}{
		{
			name:          "question followed by a concrete proposal and ok",
			spine:         "USER: O que você sugere para corrigir o caso principal?\n\nCODEX: Proponho remover o limite de quatro fatos por categoria.\n\nUSER: ok",
			modelResponse: `{"evidence_id":"W1M3","acceptance":"implicit"}`,
			wantImplicit:  true,
		},
		{
			name:          "question alone stays rejected even when selected as explicit",
			spine:         "USER: O que você sugere para corrigir o caso principal?",
			modelResponse: `{"evidence_id":"W1M1","acceptance":"explicit"}`,
		},
		{
			name:          "ok after different options",
			spine:         "USER: O que você sugere para corrigir o caso principal?\n\nCODEX: Podemos remover o limite de quatro fatos ou mantê-lo e alterar a ordenação. Qual opção prefere?\n\nUSER: ok",
			modelResponse: `{"evidence_id":"W1M3","acceptance":"implicit"}`,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			_, refs := digest.ReferenceWindow(scenario.spine, 1)
			response := `{"problems":[],"facts":[],"preferences":[],"decisions":[{"decision":"Remover o limite de quatro fatos por categoria","evidence":"W1M1","acceptance":"explicit","visibility":"project"}]}`
			documents, audit, err := digest.MergeWindowResponses([]digest.WindowResponse{{Text: response, References: refs}}, scenario.spine)
			if err != nil || len(documents) != 0 || audit.Rejected["insufficient_direct_decision_evidence"] != 1 {
				t.Fatalf("the question alone must be rejected: %#v (%s) %v", documents, audit.Summary(), err)
			}
			reviewer := &responseGenerator{responses: []string{scenario.modelResponse}}
			extractor := NewGenerative(nil, nil, nil).WithDecisionRecovery(reviewer)
			documents, err = extractor.recoverDecisions(context.Background(), Request{Spine: scenario.spine}, documents, refs, &audit)
			if err != nil || (len(documents) == 1) != scenario.wantImplicit {
				t.Fatalf("unexpected recovery: %#v, %v", documents, err)
			}
			if scenario.wantImplicit {
				verifier := &responseGenerator{}
				extractor.verifier = verifier
				documents, err = extractor.verifyGrounding(context.Background(), Request{Spine: scenario.spine}, documents, refs, &audit)
				if err != nil || len(documents) != 1 || verifier.calls != 0 {
					t.Fatalf("expected the focused review to stand: %#v, calls=%d, error=%v", documents, verifier.calls, err)
				}
				metadata := documents[0].Metadata
				if metadata["acceptance"] != "implicit" || metadata["evidence_ids"] != "W1M2" || metadata["acceptance_evidence_ids"] != "W1M3" || metadata["acceptance_evidence"] != "ok" {
					t.Fatalf("expected the proposal and user acceptance as separate evidence: %#v", metadata)
				}
			}
		})
	}
}

func TestDecisionRejectsNonAuthorizingRepliesAndKeepsExplicitChange(t *testing.T) {
	for _, scenario := range []struct{ reply, reason string }{
		{"Feito. Pode verificar novamente?", "operational_message_is_not_acceptance"},
		{"Pronto, recompilado, instalado e sessão reprocessada. Pode conferir nos logs?", "operational_message_is_not_acceptance"},
		{"entendi. Tem um risco de perda de conhecimento fazer dessa forma.", "discussion_is_not_acceptance"},
		{"Continue investigando tanto o timeout quanto a reativação erronea.", "discussion_is_not_acceptance"},
	} {
		reply := scenario.reply
		for _, acceptance := range []string{"explicit", "implicit"} {
			t.Run(acceptance+"/"+reply, func(t *testing.T) {
				spine := "CODEX: Proponho remover o limite de quatro fatos por categoria.\n\nUSER: " + reply
				_, refs := digest.ReferenceWindow(spine, 1)
				evidenceID, acceptanceID := "W1M2", ""
				if acceptance == "implicit" {
					evidenceID, acceptanceID = "W1M1", "W1M2"
				}
				response := fmt.Sprintf(`{"problems":[],"facts":[],"preferences":[],"decisions":[{"decision":"Remover o limite de quatro fatos por categoria","evidence":%q,"acceptance":%q,"acceptance_evidence":%q,"visibility":"project"}]}`, evidenceID, acceptance, acceptanceID)
				documents, audit, err := digest.MergeWindowResponses([]digest.WindowResponse{{Text: response, References: refs}}, spine)
				if err != nil || len(documents) != 0 || audit.Rejected[scenario.reason] != 1 {
					t.Fatalf("non-authorizing reply must not authorize a decision: %#v (%s) %v", documents, audit.Summary(), err)
				}
				reviewer := &responseGenerator{}
				extractor := NewGenerative(nil, nil, nil).WithDecisionRecovery(reviewer)
				documents, err = extractor.recoverDecisions(context.Background(), Request{Spine: spine}, documents, refs, &audit)
				if err != nil || len(documents) != 0 || reviewer.calls != 0 {
					t.Fatalf("non-authorizing reply must not be offered for recovery: %#v, calls=%d, err=%v", documents, reviewer.calls, err)
				}
			})
		}
	}

	spine := "CODEX: Proponho remover o limite de quatro fatos por categoria.\n\nUSER: Entendi. Tem um risco de perda de conhecimento, mas pode remover o limite de quatro fatos por categoria. Pode conferir nos logs?"
	_, refs := digest.ReferenceWindow(spine, 1)
	response := `{"problems":[],"facts":[],"preferences":[],"decisions":[{"decision":"Remover o limite de quatro fatos por categoria","evidence":"W1M1","acceptance":"explicit","visibility":"project"}]}`
	documents, audit, err := digest.MergeWindowResponses([]digest.WindowResponse{{Text: response, References: refs}}, spine)
	if err != nil {
		t.Fatal(err)
	}
	reviewer := &responseGenerator{responses: []string{`{"evidence_id":"W1M2","acceptance":"explicit"}`}}
	extractor := NewGenerative(nil, nil, nil).WithDecisionRecovery(reviewer)
	documents, err = extractor.recoverDecisions(context.Background(), Request{Spine: spine}, documents, refs, &audit)
	if err != nil || len(documents) != 1 || documents[0].Metadata["evidence_ids"] != "W1M2" || documents[0].Metadata["acceptance"] != "explicit" {
		t.Fatalf("the explicit directive in a mixed message should survive: %#v, %v", documents, err)
	}
	if got := documents[0].Metadata["evidence"]; got != "mas pode remover o limite de quatro fatos por categoria" {
		t.Fatalf("expected only the literal directive, got %q", got)
	}
	verifier := &responseGenerator{}
	extractor.verifier = verifier
	documents, err = extractor.verifyGrounding(context.Background(), Request{Spine: spine}, documents, refs, &audit)
	if err != nil || len(documents) != 1 || verifier.calls != 0 {
		t.Fatalf("the full literal directive should remain verified: %#v, calls=%d, err=%v", documents, verifier.calls, err)
	}

}

func TestDecisionRecoveryRejectsConfirmationQuestionAndReviewsExactProposal(t *testing.T) {
	const claim = "Aplicar o limite de quatro fatos após a revisão temporal"
	for _, scenario := range []struct {
		name, reply, reason, review string
		want                        bool
	}{
		{
			name:   "question from the digest",
			reply:  "Só para conferir, no modo local tem a deduplicação e no modo harness não. É isso mesmo?",
			reason: "confirmation_question_is_not_acceptance",
		},
		{
			name:   "authorization of the exact proposal",
			reply:  "Ok, pode aplicar o limite de quatro fatos após a revisão temporal.",
			reason: "implicit_acceptance_needs_context_review",
			review: `{"evidence_id":"W1M2","acceptance":"implicit"}`,
			want:   true,
		},
		{
			name:   "authorization of only a different change",
			reply:  "Pode melhorar a ordenação, mas mantenha o limite na etapa atual.",
			reason: "implicit_acceptance_needs_context_review",
			review: `{"evidence_id":"","acceptance":"none"}`,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			spine := "CODEX: Proponho aplicar o limite de quatro fatos após a revisão temporal. Também podemos melhorar a ordenação separadamente.\n\nUSER: " + scenario.reply
			_, refs := digest.ReferenceWindow(spine, 1)
			response := fmt.Sprintf(`{"problems":[],"facts":[],"preferences":[],"decisions":[{"decision":%q,"evidence":"W1M1","acceptance":"implicit","acceptance_evidence":"W1M2","visibility":"project"}]}`, claim)
			documents, audit, err := digest.MergeWindowResponses([]digest.WindowResponse{{Text: response, References: refs}}, spine)
			if err != nil || len(documents) != 0 || audit.Rejected[scenario.reason] != 1 {
				t.Fatalf("unexpected initial validation: %#v (%s): %v", documents, audit.Summary(), err)
			}
			reviewer := &responseGenerator{}
			if scenario.review != "" {
				reviewer.responses = []string{scenario.review}
			}
			extractor := NewGenerative(nil, nil, nil).WithDecisionRecovery(reviewer)
			documents, err = extractor.recoverDecisions(context.Background(), Request{Spine: spine}, documents, refs, &audit)
			if err != nil || (len(documents) == 1) != scenario.want || reviewer.calls != len(reviewer.responses) {
				t.Fatalf("unexpected reviewed decisions: %#v calls=%d err=%v", documents, reviewer.calls, err)
			}
			if scenario.want && (documents[0].Metadata["evidence_ids"] != "W1M1" || documents[0].Metadata["acceptance_evidence_ids"] != "W1M2") {
				t.Fatalf("expected original proposal and reply IDs: %#v", documents[0].Metadata)
			}
		})
	}
}
