package model

import (
	"regexp/syntax"
	"testing"
)

func TestOutputGrammarTracksTokenPrefixes(t *testing.T) {
	expression, err := syntax.Parse(`\{"text":"[^"]*"\}`, syntax.Perl)
	if err != nil {
		t.Fatal(err)
	}
	program, err := syntax.Compile(expression.Simplify())
	if err != nil {
		t.Fatal(err)
	}
	grammar := outputGrammar{program: program}
	states := grammar.closure([]uint32{uint32(program.Start)})
	if next := grammar.advance(states, "Explanation:"); len(next) != 0 {
		t.Fatalf("unexpected prose was accepted")
	}
	for _, piece := range []string{"{\"text\"", ":\"\xc3", "\xa7", "\"}"} {
		states = grammar.advance(states, piece)
		if len(states) == 0 {
			t.Fatalf("prefix rejected at %q", piece)
		}
	}
	if !grammar.complete(states) || len(grammar.advance(states, "extra")) != 0 {
		t.Fatal("expected a complete response and rejection of trailing text")
	}
}
