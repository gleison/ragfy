package reconciliation

import (
	"context"
	"strings"
	"testing"

	"ragfy/internal/knowledge"
)

type fakeGenerator struct {
	responses []string
	calls     int
	prompts   []string
}

func (generator *fakeGenerator) Generate(_ context.Context, prompt string) (string, error) {
	generator.prompts = append(generator.prompts, prompt)
	response := generator.responses[generator.calls]
	generator.calls++
	return response, nil
}

func TestGenerativeReconcilerAcceptsOnlyCompatibleKnownRecords(t *testing.T) {
	newDocument := knowledge.Document{SourceID: "new", Kind: "fact", Scope: knowledge.ScopeProject, Project: "ragfy", Title: "New", Content: "new state"}
	existing := knowledge.Document{SourceID: "old", Kind: "fact", Scope: knowledge.ScopeProject, Project: "ragfy", Title: "Old", Content: "old state"}
	generator := &fakeGenerator{responses: []string{`{"actions":[{"new_source_id":"N1","existing_source_id":"E1","relation":"supersedes"}]}`}}
	actions, err := NewGenerative(generator).Reconcile(context.Background(), Request{Project: "ragfy", New: []knowledge.Document{newDocument}, Existing: []knowledge.Document{existing}})
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) != 1 || actions[0] != (Action{NewSourceID: "new", ExistingSourceID: "old", Relation: RelationSupersedes}) {
		t.Fatalf("actions=%#v", actions)
	}
}

func TestGenerativeReconcilerSkipsCrossSourceProblems(t *testing.T) {
	problem := knowledge.Document{SourceID: "new", Kind: "problem", Scope: knowledge.ScopeProject, Project: "ragfy"}
	existing := knowledge.Document{SourceID: "old", Kind: "problem", Scope: knowledge.ScopeProject, Project: "ragfy"}
	generator := &fakeGenerator{}
	actions, err := NewGenerative(generator).Reconcile(context.Background(), Request{New: []knowledge.Document{problem}, Existing: []knowledge.Document{existing}})
	if err != nil || len(actions) != 0 || generator.calls != 0 {
		t.Fatalf("expected no cross-source comparison for problems, got actions=%#v calls=%d err=%v", actions, generator.calls, err)
	}
}

func TestGenerativeReconcilerIgnoresInvalidPairsAndKeepsValidActions(t *testing.T) {
	fact := func(id string) knowledge.Document {
		return knowledge.Document{SourceID: id, Kind: "fact", Scope: knowledge.ScopeProject, Project: "ragfy", Title: id}
	}
	incoming := []knowledge.Document{fact("new-a"), fact("new-b"), {SourceID: "problem", Kind: "problem", Title: "excluded problem"}}
	existing := []knowledge.Document{fact("old-a"), fact("old-b")}
	allowed := map[Pair]bool{
		{NewSourceID: "new-a", ExistingSourceID: "old-a"}: true,
		{NewSourceID: "new-b", ExistingSourceID: "old-b"}: true,
	}
	generator := &fakeGenerator{responses: []string{
		`{"actions":[
			{"new_source_id":"N1","existing_source_id":"E2","relation":"duplicate"},
			{"new_source_id":"N3","existing_source_id":"E1","relation":"duplicate"},
			{"new_source_id":"N2","existing_source_id":"E2","relation":"unknown"},
			{"new_source_id":"N1","existing_source_id":"E1","relation":"supersedes"}]}`,
	}}
	actions, err := NewGenerative(generator).Reconcile(context.Background(), Request{New: incoming, Existing: existing, AllowedPairs: allowed})
	if err != nil || len(actions) != 1 || actions[0] != (Action{NewSourceID: "new-a", ExistingSourceID: "old-a", Relation: RelationSupersedes}) || generator.calls != 1 {
		t.Fatalf("actions=%#v calls=%d err=%v", actions, generator.calls, err)
	}
	prompt := generator.prompts[0]
	if !strings.Contains(prompt, "N1 -> E1\nN2 -> E2") || strings.Contains(prompt, "excluded problem") {
		t.Fatalf("prompt did not restrict eligible comparisons: %s", prompt)
	}
}

func TestGenerativeReconcilerRetriesMalformedResponse(t *testing.T) {
	incoming := knowledge.Document{SourceID: "new", Kind: "fact", Scope: knowledge.ScopeProject, Project: "ragfy"}
	existing := knowledge.Document{SourceID: "old", Kind: "fact", Scope: knowledge.ScopeProject, Project: "ragfy"}
	generator := &fakeGenerator{responses: []string{`not json`, `{"actions":[]}`}}
	actions, err := NewGenerative(generator).Reconcile(context.Background(), Request{New: []knowledge.Document{incoming}, Existing: []knowledge.Document{existing}})
	if err != nil || len(actions) != 0 || generator.calls != 2 {
		t.Fatalf("actions=%#v calls=%d err=%v", actions, generator.calls, err)
	}
}
