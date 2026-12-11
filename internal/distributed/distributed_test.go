package distributed

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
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

func TestWorkerCacheBlobsToolsAndLRU(t *testing.T) {
	cache, err := NewWorkerCache(t.TempDir(), 4096)
	if err != nil {
		t.Fatalf("NewWorkerCache: %v", err)
	}
	data := []byte("hello world input")
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])

	if cache.HasBlob(hash) {
		t.Fatal("blob should not exist yet")
	}
	if err := cache.PutBlob(hash, bytes.NewReader(data)); err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	if !cache.HasBlob(hash) {
		t.Fatal("blob should exist after PutBlob")
	}

	// tools アーカイブでは target が除外されること
	toolsSrc := t.TempDir()
	_ = os.WriteFile(filepath.Join(toolsSrc, "Cargo.toml"), []byte("[package]\nname='vis'\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(toolsSrc, "target", "release"), 0o755)
	_ = os.WriteFile(filepath.Join(toolsSrc, "target", "release", "vis"), []byte("big binary"), 0o755)

	tarGz, toolsHash, err := ArchiveDirectory(toolsSrc, map[string]bool{"target": true})
	if err != nil {
		t.Fatalf("ArchiveDirectory: %v", err)
	}
	if err := cache.PutTools(toolsHash, tarGz); err != nil {
		t.Fatalf("PutTools: %v", err)
	}
	if !cache.HasTools(toolsHash) {
		t.Fatal("tools should exist")
	}
	unpackedSrc, _ := cache.ToolsSrcDir(toolsHash)
	if _, err := os.Stat(filepath.Join(unpackedSrc, "Cargo.toml")); err != nil {
		t.Fatalf("Cargo.toml missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(unpackedSrc, "target")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target should have been excluded, stat err=%v", err)
	}
}
