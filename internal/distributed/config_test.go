package distributed

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestConcurrentRegistryEditsAndStableIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workers.toml")
	if err := os.WriteFile(path, []byte("[[workers]]\nname='legacy'\nurl='http://legacy'\nenabled=true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadWorkersConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	id := cfg.Workers[0].ID
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			_, err := UpdateWorkersConfig(path, func(cfg *WorkersConfig) error {
				return cfg.AddWorker(WorkerNode{ID: fmt.Sprintf("id-%d", i), Name: "node", URL: fmt.Sprintf("http://host-%d", i)})
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	node, err := SaveProvisionedWorker(context.Background(), path, ProvisionResult{
		Node: WorkerNode{ID: "new", Name: "renamed", URL: "http://legacy", Token: "new-token"},
	})
	if err != nil || node.ID != id {
		t.Fatalf("再登録でIDが変わりました: %s != %s (%v)", node.ID, id, err)
	}
	cfg, err = LoadWorkersConfig(path)
	if err != nil || len(cfg.Workers) != 13 {
		t.Fatalf("並行更新で登録が失われました: %d (%v)", len(cfg.Workers), err)
	}
}

func TestLocalThreadChangeInvalidatesOnlyDerivedFactors(t *testing.T) {
	cfg := DefaultWorkersConfig()
	cfg.Settings.LocalThreads = 16
	cfg.Settings.LocalBenchmarkScore = 100
	cfg.Settings.LocalBenchmarkAt = "measured"
	cfg.Workers = []WorkerNode{
		{BenchmarkScore: 200, SpeedFactor: 2},
		{BenchmarkScore: 200, SpeedFactor: 0.5},
	}
	cfg.SetLocalThreads(16)
	if cfg.Settings.LocalBenchmarkScore != 100 || cfg.Workers[0].SpeedFactor != 2 {
		t.Fatal("同じ並列数の保存で計測値が消失")
	}
	cfg.SetLocalThreads(2)
	if cfg.Settings.LocalThreads != 2 || cfg.Settings.LocalBenchmarkScore != 0 || cfg.Settings.LocalBenchmarkAt != "" ||
		cfg.Workers[0].BenchmarkScore != 200 || cfg.Workers[0].EffectiveSpeedFactor(0) != 1 || cfg.Workers[1].EffectiveSpeedFactor(0) != 0.5 {
		t.Fatalf("基準値変更後の設定が不正: %+v", cfg)
	}
}

func TestLegacyCalibrationWithDifferentThreadsIsDiscarded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workers.toml")
	data := "[[workers]]\nname='node'\nurl='http://node'\nthreads=1\nbenchmark_threads=20\nbenchmark_score=200\nspeed_factor=2\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadWorkersConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if w := cfg.Workers[0]; w.BenchmarkScore != 0 || w.EffectiveSpeedFactor(100) != 1 {
		t.Fatalf("旧設定に残った速度比が有効: %+v", w)
	}
}

func TestLegacySpeedFactorModesAndReregistration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workers.toml")
	data := `[settings]
local_benchmark_score=100
[[workers]]
id='a'
url='http://a'
benchmark_score=200
speed_factor=2
[[workers]]
id='b'
url='http://b'
benchmark_score=200
speed_factor=0.5
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := UpdateWorkersConfig(path, func(cfg *WorkersConfig) error {
		cfg.Settings.LocalBenchmarkScore = 50
		cfg.RegisterWorker(WorkerNode{Name: "changed", URL: "http://b", BenchmarkScore: 500})
		cfg.RecalculateSpeedFactors()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Workers[0].SpeedFactorMode != SpeedFactorAuto || cfg.Workers[0].SpeedFactor != 4 ||
		cfg.Workers[1].SpeedFactorMode != SpeedFactorManual || cfg.Workers[1].SpeedFactor != 0.5 {
		t.Fatalf("旧設定のモードを維持できません: %+v", cfg.Workers)
	}
}
