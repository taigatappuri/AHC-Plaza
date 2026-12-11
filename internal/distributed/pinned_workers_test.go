package distributed

import (
	"context"
	"errors"
	"testing"

	"github.com/taigatappuri/AHC-Plaza/internal/domain"
)

type unavailableWorker struct{ *fakeWorker }

func (w unavailableWorker) Prepare(context.Context, *RunBundle, WorkerRunOptions) (PrepareRunResponse, error) {
	return PrepareRunResponse{}, errors.New("offline")
}

func TestPinnedWorkersKeepOriginalAssignmentsOnFailure(t *testing.T) {
	for _, duringPrepare := range []bool{true, false} {
		a := &fakeWorker{id: "a", name: "A", threads: 1}
		b := &fakeWorker{id: "b", name: "B", threads: 1, failAtChunk: 1}
		var failing Worker = b
		if duringPrepare {
			failing = unavailableWorker{b}
		}
		result, err := ExecuteDistributed(context.Background(), ScheduleOptions{
			RunDir: t.TempDir(), PinWorkers: true, ScheduleMode: ScheduleModeDeterministic,
			Bundle: &RunBundle{Inputs: make([]domain.InputCase, 12)}, Workers: []Worker{a, failing},
		})
		if !errors.Is(err, ErrWorkerUnavailable) || result.Status != domain.RunFailed || len(result.Warnings) == 0 {
			t.Fatalf("prepare=%t: status=%s warnings=%v err=%v", duringPrepare, result.Status, result.Warnings, err)
		}
		if duringPrepare && a.calls != 0 {
			t.Fatalf("準備が整う前にケースを開始しました: %d", a.calls)
		}
		for _, seed := range a.seenSeeds {
			if seed >= 6 {
				t.Fatalf("別の計算資源のケース %d を実行しました", seed)
			}
		}
	}
}
