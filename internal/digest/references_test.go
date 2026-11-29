package digest

import "testing"

func TestReferencedEvidenceValidatesRoleAndOrder(t *testing.T) {
	spine := "USER: Preciso revisar a arquitetura.\n\nCODEX: Sugiro armazenar tudo no SQLite.\n\nUSER: Implemente o armazenamento no SQLite."
	_, references := ReferenceWindow(spine, 1)
	response := `{"problems":[],"facts":[{"fact":"Uma afirmação com ID inexistente","evidence":"W1M99","visibility":"project"}],"preferences":[],"decisions":[
		{"decision":"Usar SQLite para armazenar os dados","evidence":"W1M2","acceptance":"implicit","acceptance_evidence":"W1M3","visibility":"project"},
		{"decision":"Aceitação antes da proposta é inválida","evidence":"W1M2","acceptance":"implicit","acceptance_evidence":"W1M1","visibility":"project"},
		{"decision":"Uma fala do assistente não é aceitação explícita","evidence":"W1M2","acceptance":"explicit","visibility":"project"}]}`
	documents, audit, err := references.Parse(response, spine)
	if err != nil || len(documents) != 1 {
		t.Fatalf("expected one accepted decision, got %d (%s): %v", len(documents), audit.Summary(), err)
	}
	metadata := documents[0].Metadata
	if metadata["evidence"] != "Sugiro armazenar tudo no SQLite." || metadata["acceptance_evidence"] != "Implemente o armazenamento no SQLite." {
		t.Fatalf("expected original messages as evidence: %#v", metadata)
	}
}

func TestReferencedEvidenceRequiresEveryIDAndResolvesMultipleMessages(t *testing.T) {
	spine := "CODEX: O sistema armazena a configuração em SQLite.\n\nUSER: O arquivo fica no diretório de dados."
	_, references := ReferenceWindow(spine, 1)
	response := `{"problems":[],"preferences":[],"decisions":[],"facts":[
		{"fact":"O sistema usa SQLite no diretório de dados","evidence":"W1M1, W1M2","visibility":"project"},
		{"fact":"Um segundo fato com referência inválida","evidence":"W1M1, W1M99","visibility":"project"}]}`
	documents, audit, err := references.Parse(response, spine)
	if err != nil || len(documents) != 1 || audit.Rejected["evidence_not_in_transcript"] != 1 {
		t.Fatalf("expected one fact and one rejected reference, got %#v (%s): %v", documents, audit.Summary(), err)
	}
	if got := documents[0].Metadata["evidence"]; got != "O sistema armazena a configuração em SQLite.\n\nO arquivo fica no diretório de dados." {
		t.Fatalf("expected both original messages, got %q", got)
	}
}
