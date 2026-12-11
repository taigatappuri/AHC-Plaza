package distributed

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/taigatappuri/AHC-Plaza/internal/domain"
)

type replyWorker struct {
	*fakeWorker
	change func(*RunChunkResponse)
}

func (w replyWorker) RunChunk(ctx context.Context, runID string, req RunChunkRequest) (RunChunkResponse, error) {
	resp, err := w.fakeWorker.RunChunk(ctx, runID, req)
	w.change(&resp)
	return resp, err
}

func TestSchedulerRejectsInvalidChunkReplies(t *testing.T) {
	file := filepath.Join(t.TempDir(), "answer")
	if err := os.WriteFile(file, []byte("answer"), 0644); err != nil {
		t.Fatal(err)
	}
	unrelated, err := ArchiveFiles(map[string]string{"in/0000.txt": file})
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*RunChunkResponse){
		"wrong chunk": func(r *RunChunkResponse) { r.ChunkID = "other" },
		"duplicate":   func(r *RunChunkResponse) { r.Cases = append(r.Cases, r.Cases[0]) },
		"wrong range": func(r *RunChunkResponse) {
			for i := range r.Cases {
				r.Cases[i].Seed ^= 2
			}
		},
		"invalid status": func(r *RunChunkResponse) { r.Cases[0].Status = "" },
		"bad base64":     func(r *RunChunkResponse) { r.ArtifactsTarGzB64 = "%" },
		"bad gzip": func(r *RunChunkResponse) {
			r.ArtifactsTarGzB64 = base64.StdEncoding.EncodeToString([]byte("incomplete"))
		},
		"unrelated file": func(r *RunChunkResponse) { r.ArtifactsTarGzB64 = base64.StdEncoding.EncodeToString(unrelated) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			w := replyWorker{&fakeWorker{id: "remote", threads: 1}, change}
			result, err := ExecuteDistributed(context.Background(), ScheduleOptions{
				RunID: "test", RunDir: dir, Bundle: &RunBundle{Inputs: make([]domain.InputCase, 4)}, Workers: []Worker{w},
			})
			if err == nil || result.Status != domain.RunFailed || len(result.Cases) != 0 {
				t.Fatalf("status=%s cases=%d err=%v", result.Status, len(result.Cases), err)
			}
			if _, err := os.Stat(filepath.Join(dir, "workspace/tools/in/0000.txt")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected input file: %v", err)
			}
		})
	}
}

type waitingWorker struct{ *fakeWorker }

func (w waitingWorker) Prepare(ctx context.Context, _ *RunBundle, _ WorkerRunOptions) (PrepareRunResponse, error) {
	<-ctx.Done()
	return PrepareRunResponse{}, ctx.Err()
}

func TestCancelDuringWorkerPreparation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, err := ExecuteDistributed(ctx, ScheduleOptions{
		RunDir: t.TempDir(), Bundle: &RunBundle{Inputs: make([]domain.InputCase, 1)},
		Workers:    []Worker{waitingWorker{&fakeWorker{id: "remote"}}},
		OnProgress: func(RunProgress) { cancel() },
	})
	if !errors.Is(err, context.Canceled) || res.Status != domain.RunCancelled || res.Progress.Workers[0].Status != "cancelled" {
		t.Fatalf("status=%s progress=%+v err=%v", res.Status, res.Progress, err)
	}
}

func TestDynamicProgressIsSerialAndAccountsForAssignments(t *testing.T) {
	var inCallback atomic.Int32
	last := 0
	res, err := ExecuteDistributed(context.Background(), ScheduleOptions{
		RunDir: t.TempDir(), ScheduleMode: ScheduleModeDynamic, Bundle: &RunBundle{Inputs: make([]domain.InputCase, 24)},
		Workers: []Worker{&fakeWorker{id: "a", threads: 1}, &fakeWorker{id: "b", threads: 1}},
		OnProgress: func(p RunProgress) {
			if inCallback.Add(1) != 1 {
				t.Error("同時に進捗が通知されました")
			}
			defer inCallback.Add(-1)
			time.Sleep(time.Millisecond)
			if p.CompletedCases < last {
				t.Errorf("進捗が %d → %d に戻りました", last, p.CompletedCases)
			}
			last = p.CompletedCases
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range res.Progress.Workers {
		if w.AssignedCases != w.CompletedCases {
			t.Errorf("割り当て件数が一致しません: %+v", w)
		}
	}
}
