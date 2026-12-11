package tuning

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/taigatappuri/AHC-Plaza/internal/domain"
	"github.com/taigatappuri/AHC-Plaza/internal/store"
)

func TestLegacyWorkerFailuresDoNotPreventRetry(t *testing.T) {
	trials := []domain.TuningTrial{
		{Status: "FAIL", Reason: "コンパイル失敗"},
		{Status: "COMPLETE"},
		{Status: "FAIL", Reason: "コンパイル失敗"},
		{Status: "FAIL", Reason: "全ケースを完了できませんでした (2/3)"},
	}
	for range 5 {
		trials = append(trials, domain.TuningTrial{Status: "FAIL", Reason: "準備に成功した計算資源がありません: 接続拒否"})
	}
	if got := consecutiveCandidateFailures(trials, true); got != 1 {
		t.Fatalf("通信障害を候補の失敗に含めました: %d", got)
	}
	if got := consecutiveCandidateFailures(trials, false); got != 7 {
		t.Fatalf("ローカルの候補失敗数が変わりました: %d", got)
	}
}

func TestUsageIncludesPreviousEvaluationAttempts(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	db, err := store.OpenSQLite(filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	study := domain.TuningStudy{ID: "study", BaselineRun: "baseline"}
	if err := db.SaveStudy(ctx, study); err != nil {
		t.Fatal(err)
	}
	for _, run := range []domain.Run{
		{ID: "baseline", TuningStudy: "study"},
		{ID: "offline", TuningStudy: "study"},
		{ID: "retry", TuningStudy: "study"},
		{ID: "other", TuningStudy: "another-study"},
	} {
		if err := db.SaveRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, "ahc-plaza", "runs", run.ID)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "log"), []byte(run.ID), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SaveTrial(ctx, domain.TuningTrial{StudyID: study.ID, RunID: "retry", Status: "COMPLETE"}); err != nil {
		t.Fatal(err)
	}
	m := Manager{Root: root, Store: db}
	if got, want := m.Usage(study.ID), int64(len("baseline")+len("offline")+len("retry")); got != want {
		t.Fatalf("使用容量 = %d, want %d", got, want)
	}
}
