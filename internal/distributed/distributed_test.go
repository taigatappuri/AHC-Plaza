package distributed

import (
	"path/filepath"
	"testing"
)

func TestWorkersConfigAndConnectURI(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "workers.toml")

	cfg, err := LoadWorkersConfig(path)
	if err != nil {
		t.Fatalf("LoadWorkersConfig default failed: %v", err)
	}
	if cfg.Settings.DefaultScheduleMode != ScheduleModeDeterministic || !cfg.Settings.IncludeLocal {
		t.Fatalf("unexpected defaults: %+v", cfg.Settings)
	}

	uri := BuildConnectURI("http://100.80.12.34:9090", "secret-token", "home-server")
	parsed, err := ParseConnectURI(uri)
	if err != nil {
		t.Fatalf("ParseConnectURI failed: %v", err)
	}
	if parsed.URL != "http://100.80.12.34:9090" || parsed.Token != "secret-token" || parsed.Name != "home-server" {
		t.Fatalf("unexpected parsed node: %+v", parsed)
	}

	cfg.Settings.LocalBenchmarkScore = 1000
	parsed.BenchmarkScore = 500
	cfg.Workers = []WorkerNode{parsed}
	cfg.RecalculateSpeedFactors()

	saved, err := SaveWorkersConfig(path, cfg)
	if err != nil {
		t.Fatalf("SaveWorkersConfig failed: %v", err)
	}
	if saved.Workers[0].SpeedFactor != 0.5 {
		t.Fatalf("expected speed factor 0.5, got %v", saved.Workers[0].SpeedFactor)
	}
	reloaded, err := LoadWorkersConfig(path)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if len(reloaded.Workers) != 1 || reloaded.Workers[0].Token != "secret-token" {
		t.Fatalf("reloaded mismatch: %+v", reloaded)
	}
	san := reloaded.Workers[0].Sanitize()
	if san.Token != "" || !san.HasToken {
		t.Fatalf("sanitize failed: %+v", san)
	}
}
