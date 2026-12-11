package tuning

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/taigatappuri/AHC-Plaza/internal/distributed"
	"github.com/taigatappuri/AHC-Plaza/internal/domain"
)

func TestDistributedStudyKeepsResolvedSettingsOnResume(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workers.toml")
	t.Setenv("AHC_PLAZA_WORKERS_CONFIG", filepath.Join(t.TempDir(), "empty.toml"))
	cfg := distributed.DefaultWorkersConfig()
	cfg.Settings.IncludeLocal = false
	cfg.Settings.TimeScaling = true
	cfg.Settings.DefaultScheduleMode = distributed.ScheduleModeDynamic
	cfg.Workers = []distributed.WorkerNode{
		{ID: "alpha", URL: "http://alpha", Enabled: true},
		{ID: "beta", URL: "http://beta"},
	}
	save := func() {
		t.Helper()
		if _, err := distributed.SaveWorkersConfig(path, cfg); err != nil {
			t.Fatal(err)
		}
	}
	save()
	start := StartRequest{WorkersConfigPath: path, Distributed: true}
	if err := start.resolveWorkers(false); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(start)
	if err != nil || strings.Contains(string(data), path) {
		t.Fatalf("Studyの保存条件が不正: %s (%v)", data, err)
	}

	cfg.Settings.IncludeLocal = true
	cfg.Settings.TimeScaling = false
	cfg.Settings.DefaultScheduleMode = distributed.ScheduleModeDeterministic
	cfg.Workers[0].Enabled = false
	cfg.Workers[1].Enabled = true
	save()
	var resume StartRequest
	if err := json.Unmarshal(data, &resume); err != nil {
		t.Fatal(err)
	}
	resume.WorkersConfigPath = path
	if err := resume.resolveWorkers(true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resume.WorkerIDs, []string{"alpha"}) || *resume.IncludeLocal || !*resume.TimeScaling || resume.ScheduleMode != distributed.ScheduleModeDynamic {
		t.Fatalf("再開時に分散条件が変わりました: %+v", resume)
	}

	cfg.Workers = cfg.Workers[1:]
	save()
	if err := resume.resolveWorkers(true); err == nil {
		t.Fatal("保存した計算資源を削除すると別のノードに置き換わります")
	}
}

func TestDistributedStudyRejectsEmptyRemoteSet(t *testing.T) {
	request := StartRequest{Distributed: true, WorkersConfigPath: filepath.Join(t.TempDir(), "workers.toml")}
	if err := request.resolveWorkers(false); err == nil {
		t.Fatal("参加するリモートがない分散チューニングを開始できました")
	}
	request.Distributed = false
	if err := request.resolveWorkers(false); err != nil {
		t.Fatalf("ローカルのみの実行に計算資源設定が要求されました: %v", err)
	}
}

func TestLegacyLocalOnlyDistributedStudyCanResume(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workers.toml")
	cfg := distributed.DefaultWorkersConfig()
	cfg.Settings.IncludeLocal = false
	cfg.Workers = []distributed.WorkerNode{{ID: "late", URL: "http://late", Enabled: true}}
	if _, err := distributed.SaveWorkersConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	request := StartRequest{WorkersConfigPath: path, Distributed: true}
	request.restoreLegacyWorkers([]domain.CaseResult{{WorkerID: "local"}})
	if err := request.resolveWorkers(true); err != nil {
		t.Fatal(err)
	}
	if !request.Distributed || request.IncludeLocal == nil || !*request.IncludeLocal || len(request.WorkerIDs) != 0 {
		t.Fatalf("旧Studyのローカル分散設定が変わりました: %+v", request)
	}
	nodes, err := cfg.SelectedWorkers(request.WorkerIDs, false)
	if err != nil || len(nodes) != 0 {
		t.Fatalf("再開後に登録されたノードが試行に混入: %+v (%v)", nodes, err)
	}
	includeLocal := false
	request.IncludeLocal = &includeLocal
	if err := request.resolveWorkers(true); err == nil {
		t.Fatal("リモート専用の旧Studyに参加するノードがありません")
	}
}

func TestLegacyStudyRecoversWorkersFromBaseline(t *testing.T) {
	request := StartRequest{Distributed: true}
	request.restoreLegacyWorkers([]domain.CaseResult{{WorkerID: "old"}, {WorkerID: "old"}})
	if !slices.Equal(request.WorkerIDs, []string{"old"}) || request.IncludeLocal == nil || *request.IncludeLocal {
		t.Fatalf("基準評価の実行先を復元できませんでした: %+v", request)
	}
}
