package usecase

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/taigatappuri/AHC-Plaza/internal/distributed"
	"github.com/taigatappuri/AHC-Plaza/internal/domain"
	"github.com/taigatappuri/AHC-Plaza/internal/project"
	"github.com/taigatappuri/AHC-Plaza/internal/store"
)

func TestDistributedRunRejectsChangesToSavedWorkerSettings(t *testing.T) {
	root := newTestProject(t, "exit 1")
	path := filepath.Join(root, "workers.toml")
	cfg := distributed.DefaultWorkersConfig()
	cfg.Settings.IncludeLocal = false
	initial := distributed.WorkerNode{
		ID: "remote-a", URL: "http://127.0.0.1:1", Threads: 1,
		SpeedFactor: 1, SpeedFactorMode: distributed.SpeedFactorManual, Enabled: true,
	}
	cfg.Workers = []distributed.WorkerNode{initial}
	fixed := cfg.SnapshotWorkerSettings(cfg.Workers)
	for name, change := range map[string]func(*distributed.WorkerNode){
		"接続先":   func(node *distributed.WorkerNode) { node.URL = "http://127.0.0.1:2" },
		"スレッド数": func(node *distributed.WorkerNode) { node.Threads = 2 },
		"速度係数":  func(node *distributed.WorkerNode) { node.SpeedFactor = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			cfg.Workers[0] = initial
			change(&cfg.Workers[0])
			if _, err := distributed.SaveWorkersConfig(path, cfg); err != nil {
				t.Fatal(err)
			}
			summary, err := ExecuteRun(context.Background(), RunRequest{
				ConfigPath: filepath.Join(root, "ahc-plaza.toml"), Solver: "solver/hoge.cpp",
				InputDir: "ahc-plaza/inputs/cases", Distributed: true,
				WorkersConfigPath: path, WorkerIDs: []string{initial.ID}, WorkerIDsFixed: true, WorkerSettings: fixed,
			})
			if err == nil || !strings.Contains(err.Error(), "開始時と異なります") || summary.RunID != "" {
				t.Fatalf("登録設定が変わったRunを実行前に停止できませんでした: %+v, %v", summary, err)
			}
		})
	}
}

func TestExecuteRunDistributedWithSQLitePersistence(t *testing.T) {
	if _, err := exec.LookPath("pahcer"); err != nil {
		t.Skip("pahcer not installed")
	}
	if _, err := exec.LookPath("g++"); err != nil {
		t.Skip("g++ not installed")
	}

	root := t.TempDir()
	if err := project.Initialize(root, "ahc-dist-usecase", "max"); err != nil {
		t.Fatalf("project.Initialize: %v", err)
	}
	solverPath := filepath.Join(root, "solver", "main.cpp")
	_ = os.WriteFile(solverPath, []byte(`#include <iostream>
int main() {
    int x;
    std::cin >> x;
    std::cout << x * 3 << "\n";
    std::cerr << "Score = " << (x * 50) << "\n";
    return 0;
}
`), 0o644)

	inSetDir := filepath.Join(root, "ahc-plaza", "inputs", "sample")
	_ = os.MkdirAll(inSetDir, 0o755)
	for i := 0; i < 4; i++ {
		_ = os.WriteFile(filepath.Join(inSetDir, fmt.Sprintf("%04d.txt", i)), []byte(fmt.Sprintf("%d\n", i+2)), 0o644)
	}
	_ = os.WriteFile(filepath.Join(root, "pahcer_config.toml"), []byte(`[general]
version = "0.3.1"
[problem]
problem_name = "ahc-dist-usecase"
objective = "Max"
score_regex = '(?m)^\s*Score\s*=\s*(?P<score>\d+)\s*$'
[test]
start_seed = 0
end_seed = 4
threads = 2
out_dir = "./pahcer"
[[test.compile_steps]]
program = "g++"
args = ["-std=c++20", "-O2", "main.cpp", "-o", "./a.out"]
[[test.test_steps]]
program = "./a.out"
args = []
stdin = "./tools/in/{SEED04}.txt"
stdout = "./tools/out/{SEED04}.txt"
stderr = "./tools/err/{SEED04}.txt"
measure_time = true
`), 0o644)

	// case-exec 用バイナリをビルドしてワーカーに供給
	testBin := filepath.Join(t.TempDir(), "ahc-plaza-bin")
	if out, err := exec.Command("go", "build", "-o", testBin, "../../cmd/ahc-plaza").CombinedOutput(); err != nil {
		t.Fatalf("build binary: %v (%s)", err, string(out))
	}

	ws, err := distributed.NewWorkerServer(distributed.WorkerServerOptions{
		DataDir:        filepath.Join(t.TempDir(), "wdata"),
		Token:          "tok",
		DefaultThreads: 2,
		CaseRunner:     testBin,
		Version:        "test",
	})
	if err != nil {
		t.Fatalf("NewWorkerServer: %v", err)
	}
	defer ws.Close()
	ts := httptest.NewServer(ws.Handler())
	defer ts.Close()

	workersCfgPath := filepath.Join(t.TempDir(), "workers.toml")
	_, err = distributed.SaveWorkersConfig(workersCfgPath, distributed.WorkersConfig{
		Settings: distributed.GlobalSettings{
			DefaultScheduleMode: distributed.ScheduleModeDeterministic,
			IncludeLocal:        false,
			TimeScaling:         false,
		},
		Workers: []distributed.WorkerNode{
			{ID: "remote-a", Name: "remote-a", URL: ts.URL, Token: "tok", Threads: 2, Enabled: true},
		},
	})
	if err != nil {
		t.Fatalf("SaveWorkersConfig: %v", err)
	}

	includeLocal := false
	var progressUpdates int
	summary, err := ExecuteRun(context.Background(), RunRequest{
		ConfigPath:          filepath.Join(root, "ahc-plaza.toml"),
		WorkersConfigPath:   workersCfgPath,
		Solver:              "solver/main.cpp",
		InputDir:            "ahc-plaza/inputs/sample",
		Threads:             2,
		TimeoutMilliseconds: 2000,
		Comment:             "distributed test",
		Distributed:         true,
		IncludeLocal:        &includeLocal,
		OnProgress: func(p distributed.RunProgress) {
			progressUpdates++
		},
	})
	if err != nil {
		t.Fatalf("ExecuteRun distributed failed: %v", err)
	}
	if summary.Status != domain.RunSucceeded || summary.InputCaseCount != 4 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if progressUpdates == 0 {
		t.Fatalf("expected progress callback to be invoked")
	}

	db, err := store.OpenSQLite(filepath.Join(root, "ahc-plaza", "ahc-plaza.db"))
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer db.Close()
	run, err := db.GetRun(context.Background(), summary.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.PahcerVersion == "" || run.PahcerVersion == "unknown" || run.CompilerVersion == "" || run.CompilerVersion == "unknown" {
		t.Fatalf("ワーカーの実行環境が Run に保存されていません: %q, %q", run.PahcerVersion, run.CompilerVersion)
	}
	results, err := db.GetCaseResults(context.Background(), summary.RunID)
	if err != nil {
		t.Fatalf("GetCaseResults: %v", err)
	}
	if len(results) != 4 {
		t.Fatalf("expected 4 results, got %d", len(results))
	}
	if err := os.RemoveAll(inSetDir); err != nil {
		t.Fatal(err)
	}
	for i, r := range results {
		if r.WorkerName != "remote-a" || r.WorkerID != "remote-a" || r.Score != float64((i+2)*50) || r.Status != "succeeded" {
			t.Fatalf("unexpected case %d: %+v", i, r)
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(r.OutputPath))); err != nil {
			t.Fatalf("missing collected output file: %v", err)
		}
		input, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(r.InputPath)))
		if err != nil || string(input) != fmt.Sprintf("%d\n", i+2) {
			t.Fatalf("Run の入力を再読込できません: %q %v", input, err)
		}
	}
}
