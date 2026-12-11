package tuning

import (
	"testing"

	"github.com/taigatappuri/AHC-Plaza/internal/distributed"
)

func TestManagerLiveProgressCloneAndClear(t *testing.T) {
	m := &Manager{active: map[string]*activity{
		"study-1": {},
	}}
	if p := m.LiveProgress("study-1"); p != nil {
		t.Fatalf("expected nil initial progress, got %#v", p)
	}
	trialNo := 3
	m.setTrialProgress("study-1", &TrialProgress{
		IsBaseline:     false,
		TrialNumber:    &trialNo,
		RunID:          "run-3",
		Phase:          "running",
		CompletedCases: 12,
		TotalCases:     50,
		Workers: []distributed.WorkerProgressSummary{
			{ID: "local", Name: "ローカル", CompletedCases: 12, AssignedCases: 50, Status: "running"},
		},
	})
	got := m.LiveProgress("study-1")
	if got == nil || got.IsBaseline || got.TrialNumber == nil || *got.TrialNumber != 3 {
		t.Fatalf("unexpected progress: %#v", got)
	}
	if got.CompletedCases != 12 || got.TotalCases != 50 || len(got.Workers) != 1 {
		t.Fatalf("unexpected counts: %#v", got)
	}
	// 返却値への破壊的変更が内部状態へ漏れないこと。
	got.Workers[0].CompletedCases = 999
	*got.TrialNumber = 99
	again := m.LiveProgress("study-1")
	if again.Workers[0].CompletedCases != 12 || *again.TrialNumber != 3 {
		t.Fatalf("internal progress mutated: %#v", again)
	}
	// 別RunIDでのclearは無視されること。
	m.clearTrialProgress("study-1", "run-other")
	if m.LiveProgress("study-1") == nil {
		t.Fatalf("progress cleared for wrong run id")
	}
	m.clearTrialProgress("study-1", "run-3")
	if m.LiveProgress("study-1") != nil {
		t.Fatalf("expected progress cleared")
	}
}
