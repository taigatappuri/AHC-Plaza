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
		{ID: "alpha", URL: "http://alpha", Token: "auth-before", Enabled: true},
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
	saved, err := start.resolveWorkers(false)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(Manifest{Request: start, WorkerSettings: saved})
	if err != nil || strings.Contains(string(data), path) || strings.Contains(string(data), "auth-before") || strings.Contains(string(data), "http://alpha") {
		t.Fatalf("Studyの保存条件が不正: %s (%v)", data, err)
	}

	cfg.Settings.IncludeLocal = true
	cfg.Settings.TimeScaling = false
	cfg.Settings.DefaultScheduleMode = distributed.ScheduleModeDeterministic
	cfg.Workers[0].Enabled = false
	cfg.Workers[0].Token = "auth-after"
	cfg.Workers[1].Enabled = true
	save()
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	resume := manifest.Request
	resume.WorkersConfigPath = path
	current, err := resume.resolveWorkers(true)
	if err != nil {
		t.Fatal(err)
	}
	if err := manifest.WorkerSettings.Verify(current); err != nil {
		t.Fatal(err)
	}
	var legacy distributed.WorkerSettings
	if err := legacy.Verify(current); err == nil || !strings.Contains(err.Error(), "保存されていません") {
		t.Fatalf("設定のない旧リモートStudyの再開判定: %v", err)
	}
	if err := legacy.Verify(nil); err != nil {
		t.Fatalf("旧ローカルStudyの再開判定: %v", err)
	}
	if !slices.Equal(resume.WorkerIDs, []string{"alpha"}) || *resume.IncludeLocal || !*resume.TimeScaling || resume.ScheduleMode != distributed.ScheduleModeDynamic {
		t.Fatalf("再開時に分散条件が変わりました: %+v", resume)
	}

	cfg.Workers = cfg.Workers[1:]
	save()
	if _, err := resume.resolveWorkers(true); err == nil {
		t.Fatal("保存した計算資源を削除すると別のノードに置き換わります")
	}
}

func TestDistributedStudyRejectsEmptyRemoteSet(t *testing.T) {
	request := StartRequest{Distributed: true, WorkersConfigPath: filepath.Join(t.TempDir(), "workers.toml")}
	if _, err := request.resolveWorkers(false); err == nil {
		t.Fatal("参加するリモートがない分散チューニングを開始できました")
	}
	request.Distributed = false
	if _, err := request.resolveWorkers(false); err != nil {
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
	if _, err := request.resolveWorkers(true); err != nil {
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
	if _, err := request.resolveWorkers(true); err == nil {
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
