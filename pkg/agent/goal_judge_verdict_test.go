package agent

import "testing"

func TestContainsDoneRejectsContinuationVerdict(t *testing.T) {
	answers := []string{
		"CONTINUE: the first part is done, now fix the failing tests",
		"CONTINUE: The agent says the task is done, but 3 tests still fail. Run `go test ./...`.",
		"The work is not fully done yet. CONTINUE: refactor pkg/agent.",
	}
	for _, answer := range answers {
		if containsDone(answer) {
			t.Fatalf("containsDone(%q) = true, want false: an explicit CONTINUE verdict must win over prose", answer)
		}
	}
}

func TestContainsDoneAcceptsTerminalVerdicts(t *testing.T) {
	answers := []string{
		"DONE",
		"done",
		"DONE.",
		"**DONE**",
		"Verdict: DONE",
		"DONE: all tests pass and the branch is pushed",
	}
	for _, answer := range answers {
		if !containsDone(answer) {
			t.Fatalf("containsDone(%q) = false, want true", answer)
		}
	}
}

func TestContainsDoneRejectsNegativeAndPartialMatches(t *testing.T) {
	answers := []string{
		"NOT DONE",
		"not done yet",
		"NOT YET DONE",
		"CONTINUE",
		"",
		"the changes were abandoned",
	}
	for _, answer := range answers {
		if containsDone(answer) {
			t.Fatalf("containsDone(%q) = true, want false", answer)
		}
	}
}
