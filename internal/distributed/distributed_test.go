package distributed

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/taigatappuri/AHC-Plaza/internal/domain"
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

type fakeWorker struct {
	id          string
	name        string
	threads     int
	speedFactor float64
	failAtChunk int
	mu          sync.Mutex
	calls       int
	seenSeeds   []int
	lastOpts    WorkerRunOptions
}

func (f *fakeWorker) ID() string           { return f.id }
func (f *fakeWorker) Name() string         { return f.name }
func (f *fakeWorker) IsLocal() bool        { return f.id == "local" }
func (f *fakeWorker) ConfiguredThreads() int { return f.threads }
func (f *fakeWorker) Threads() int         { return f.threads }
func (f *fakeWorker) SpeedFactor() float64 { return f.speedFactor }
func (f *fakeWorker) Prepare(ctx context.Context, bundle *RunBundle, opts WorkerRunOptions) (PrepareRunResponse, error) {
	f.mu.Lock()
	f.lastOpts = opts
	f.mu.Unlock()
	return PrepareRunResponse{Ready: true, EffectiveThread: f.threads}, nil
}
func (f *fakeWorker) RunChunk(ctx context.Context, runID string, req RunChunkRequest) (RunChunkResponse, error) {
	f.mu.Lock()
	f.calls++
	callNum := f.calls
	f.mu.Unlock()
	if f.failAtChunk > 0 && callNum == f.failAtChunk {
		return RunChunkResponse{}, errors.New("simulated network drop")
	}
	outcomes := make([]CaseOutcome, 0, req.EndSeed-req.StartSeed)
	for s := req.StartSeed; s < req.EndSeed; s++ {
		f.mu.Lock()
		f.seenSeeds = append(f.seenSeeds, s)
		f.mu.Unlock()
		outcomes = append(outcomes, CaseOutcome{
			Seed:            uint64(s),
			Score:           float64(s*10 + 100),
			ExecutionTimeNs: int64(50 * time.Millisecond),
			Status:          "succeeded",
		})
	}
	return RunChunkResponse{ChunkID: req.ChunkID, Status: "succeeded", Cases: outcomes}, nil
}
func (f *fakeWorker) Cancel(ctx context.Context, runID string) error  { return nil }
func (f *fakeWorker) Cleanup(ctx context.Context, runID string) error { return nil }

func TestDeterministicPinningAndTimeScaling(t *testing.T) {
	w1 := &fakeWorker{id: "local", name: "local", threads: 4, speedFactor: 1.0}
	w2 := &fakeWorker{id: "remote-a", name: "remote-a", threads: 4, speedFactor: 0.5}

	ranges1 := PlanDeterministicRanges([]Worker{w1, w2}, 12)
	ranges2 := PlanDeterministicRanges([]Worker{w2, w1}, 12) // 順序を変えても同一結果
	if ranges1["local"] != ranges2["local"] || ranges1["remote-a"] != ranges2["remote-a"] {
		t.Fatalf("deterministic ranges differ: %+v vs %+v", ranges1, ranges2)
	}
	// local 重み 4.0 vs remote-a 重み 2.0 => 8件 と 4件
	if ranges1["local"][1]-ranges1["local"][0] != 8 || ranges1["remote-a"][1]-ranges1["remote-a"][0] != 4 {
		t.Fatalf("unexpected weighted split: %+v", ranges1)
	}

	opts := BuildWorkerRunOptions(w2, 2000, true)
	if opts.TimeoutMS != 4000 {
		t.Fatalf("expected scaled timeout 4000ms, got %d", opts.TimeoutMS)
	}
	foundScale := false
	for _, kv := range opts.Env {
		if kv == "AHC_PLAZA_TIME_SCALE=2.000000" {
			foundScale = true
		}
	}
	if !foundScale {
		t.Fatalf("expected AHC_PLAZA_TIME_SCALE=2.000000 in env: %v", opts.Env)
	}
}

func TestSchedulerFailoverAndDeterministicExecution(t *testing.T) {
	dir := t.TempDir()
	inputs := make([]domain.InputCase, 20)
	for i := range inputs {
		p := filepath.Join(dir, fmt.Sprintf("%04d.txt", i))
		_ = os.WriteFile(p, []byte("1\n"), 0o644)
		inputs[i] = domain.InputCase{ID: fmt.Sprintf("%04d.txt", i), Path: p}
	}
	bundle := &RunBundle{RunID: "run-1", Inputs: inputs}
	w1 := &fakeWorker{id: "local", name: "local", threads: 2, speedFactor: 1.0}
	w2 := &fakeWorker{id: "node-b", name: "node-b", threads: 2, speedFactor: 1.0, failAtChunk: 1}

	res, err := ExecuteDistributed(context.Background(), ScheduleOptions{
		RunID:         "run-1",
		RunDir:        filepath.Join(dir, "run"),
		ProjectRoot:   dir,
		Bundle:        bundle,
		Workers:       []Worker{w1, w2},
		BaseTimeoutMS: 2000,
		ScheduleMode:  ScheduleModeDeterministic,
		TimeScaling:   true,
	})
	if err != nil {
		t.Fatalf("ExecuteDistributed failed: %v", err)
	}
	if res.Status != domain.RunSucceeded || len(res.Cases) != 20 {
		t.Fatalf("unexpected result: status=%s cases=%d", res.Status, len(res.Cases))
	}
	if len(res.Warnings) == 0 {
		t.Fatalf("expected failover warning when node-b dropped")
	}
	for i, c := range res.Cases {
		if c.Seed != uint64(i) || c.WorkerName != "local" {
			t.Fatalf("case %d mismatch: %+v", i, c)
		}
	}
}

func TestHTTPWorkerEndToEndWithRealPahcer(t *testing.T) {
	if _, err := exec.LookPath("pahcer"); err != nil {
		t.Skip("pahcer not installed")
	}
	if _, err := exec.LookPath("g++"); err != nil {
		t.Skip("g++ not installed")
	}

	// テスト用 ahc-plaza バイナリをビルドして case-exec に使用
	tmpBin := filepath.Join(t.TempDir(), "ahc-plaza-test")
	buildCmd := exec.Command("go", "build", "-o", tmpBin, "../../cmd/ahc-plaza")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build test binary: %v (%s)", err, string(out))
	}

	wsSrv, err := NewWorkerServer(WorkerServerOptions{
		DataDir:        filepath.Join(t.TempDir(), "worker-data"),
		Token:          "test-secret",
		DefaultThreads: 2,
		CaseRunner:     tmpBin,
		Version:        "test",
	})
	if err != nil {
		t.Fatalf("NewWorkerServer: %v", err)
	}
	defer wsSrv.Close()

	ts := httptest.NewServer(wsSrv.Handler())
	defer ts.Close()

	node := WorkerNode{ID: "remote-1", Name: "remote-1", URL: ts.URL, Token: "test-secret", Threads: 2, Enabled: true}
	client := NewWorkerClient(node, 1.0)
	health, err := client.Health(context.Background())
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if health.Status != "ok" || !health.HasPahcer || !health.HasGXX {
		t.Fatalf("unexpected health: %+v", health)
	}

	// テストプロジェクト作成（環境変数 AHC_PLAZA_TIME_SCALE を出力で確認）
	projDir := t.TempDir()
	srcPath := filepath.Join(projDir, "main.cpp")
	srcContent := `#include <cstdlib>
#include <iostream>
int main() {
    int x;
    std::cin >> x;
    const char* s = std::getenv("AHC_PLAZA_TIME_SCALE");
    std::cout << "ans=" << (x * 2) << " scale=" << (s ? s : "none") << "\n";
    std::cerr << "Score = " << (x * 100) << "\n";
    return 0;
}
`
	_ = os.WriteFile(srcPath, []byte(srcContent), 0o644)
	srcSum := sha256.Sum256([]byte(srcContent))
	srcHash := hex.EncodeToString(srcSum[:])

	settingTOML := `[general]
version = "0.3.1"
[problem]
problem_name = "dist-test"
objective = "Max"
score_regex = '(?m)^\s*Score\s*=\s*(?P<score>\d+)\s*$'
[test]
start_seed = 0
end_seed = 6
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
`
	inDir := filepath.Join(projDir, "in")
	_ = os.MkdirAll(inDir, 0o755)
	inputs := make([]domain.InputCase, 6)
	inputBlobs := map[string]string{}
	blobPaths := map[string]string{srcHash: srcPath}
	for i := 0; i < 6; i++ {
		content := []byte(fmt.Sprintf("%d\n", i+1))
		p := filepath.Join(inDir, fmt.Sprintf("%04d.txt", i))
		_ = os.WriteFile(p, content, 0o644)
		sum := sha256.Sum256(content)
		h := hex.EncodeToString(sum[:])
		inputs[i] = domain.InputCase{ID: fmt.Sprintf("%04d.txt", i), Path: p, SHA256: h, Size: int64(len(content))}
		inputBlobs[fmt.Sprintf("%04d.txt", i)] = h
		blobPaths[h] = p
	}

	runDir := filepath.Join(projDir, "run-e2e")
	localW := NewLocalWorker(runDir, "pahcer", tmpBin, 2)
	remoteW := NewWorkerClient(node, 0.5) // 半分の速度想定 -> time_scale = 2.0

	bundle := &RunBundle{
		RunID:         "run-e2e",
		SourceTarget:  "main.cpp",
		SourcePath:    srcPath,
		SourceHash:    srcHash,
		SettingTOML:   settingTOML,
		SettingName:   "pahcer_config.toml",
		Inputs:        inputs,
		InputBlobMap:  inputBlobs,
		BlobPathBySHA: blobPaths,
	}

	res, err := ExecuteDistributed(context.Background(), ScheduleOptions{
		RunID:         "run-e2e",
		RunDir:        runDir,
		ProjectRoot:   projDir,
		Bundle:        bundle,
		Workers:       []Worker{localW, remoteW},
		BaseTimeoutMS: 2000,
		ScheduleMode:  ScheduleModeDeterministic,
		TimeScaling:   true,
	})
	if err != nil {
		t.Fatalf("ExecuteDistributed E2E failed: %v (stderr=%s)", err, res.Stderr)
	}
	if res.Status != domain.RunSucceeded || len(res.Cases) != 6 {
		t.Fatalf("unexpected E2E result: status=%s count=%d", res.Status, len(res.Cases))
	}
	seenWorkers := map[string]int{}
	for i, c := range res.Cases {
		expectedScore := float64((i + 1) * 100)
		if c.Score != expectedScore || c.Status != "succeeded" {
			t.Fatalf("case %d unexpected: %+v", i, c)
		}
		seenWorkers[c.WorkerName]++
		// 親機に out/err が回収されていること
		outBytes, err := os.ReadFile(filepath.Join(projDir, filepath.FromSlash(c.OutputPath)))
		if err != nil {
			t.Fatalf("missing collected output for case %d: %v", i, err)
		}
		if c.WorkerName == "remote-1" && !strings.Contains(string(outBytes), "scale=2.000000") {
			t.Fatalf("expected time scale env on remote worker, got output: %s", string(outBytes))
		}
	}
	if seenWorkers["local"] == 0 || seenWorkers["remote-1"] == 0 {
		t.Fatalf("expected both local and remote-1 to run cases, got %+v", seenWorkers)
	}
}

func TestAutoThreadsZeroPreservesWorkerDefaultThreads(t *testing.T) {
	wsSrv, err := NewWorkerServer(WorkerServerOptions{
		DataDir:        filepath.Join(t.TempDir(), "worker-data"),
		Token:          "tok",
		DefaultThreads: 6,
		Version:        "test",
	})
	if err != nil {
		t.Fatalf("NewWorkerServer: %v", err)
	}
	defer wsSrv.Close()
	ts := httptest.NewServer(wsSrv.Handler())
	defer ts.Close()

	// Threads=0（自動）のノードを作成
	node := WorkerNode{ID: "auto-node", Name: "auto-node", URL: ts.URL, Token: "tok", Threads: 0, Enabled: true}
	client := NewWorkerClient(node, 1.0)
	if client.ConfiguredThreads() != 0 {
		t.Fatalf("expected ConfiguredThreads=0, got %d", client.ConfiguredThreads())
	}

	dir := t.TempDir()
	srcPath := filepath.Join(dir, "main.cpp")
	src := []byte("int main(){return 0;}\n")
	_ = os.WriteFile(srcPath, src, 0o644)
	srcSum := sha256.Sum256(src)
	srcHash := hex.EncodeToString(srcSum[:])

	bundle := &RunBundle{
		RunID:         "run-auto-threads",
		SourceTarget:  "main.cpp",
		SourcePath:    srcPath,
		SourceHash:    srcHash,
		SettingTOML:   "[test]\n",
		SettingName:   "pahcer_config.toml",
		InputBlobMap:  map[string]string{},
		BlobPathBySHA: map[string]string{srcHash: srcPath},
	}
	opts := BuildWorkerRunOptions(client, 2000, false)
	if opts.Threads != 0 {
		t.Fatalf("expected BuildWorkerRunOptions to forward Threads=0, got %d", opts.Threads)
	}
	resp, err := client.Prepare(context.Background(), bundle, opts)
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	if resp.EffectiveThread != 6 || client.Threads() != 6 {
		t.Fatalf("expected worker default threads=6, got resp=%d client=%d", resp.EffectiveThread, client.Threads())
	}
}

func TestSSHOptionInjectionRejectedAndVolumeIsolated(t *testing.T) {
	_, err := ProvisionRemoteWorker(context.Background(), ProvisionRequest{
		Target: "-oProxyCommand=evil",
	}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "'-'") {
		t.Fatalf("expected rejection of leading dash target, got: %v", err)
	}
	if got := containerVolumeName("ahc-plaza-worker"); got != DefaultVolumeName {
		t.Fatalf("unexpected default volume name: %s", got)
	}
	if got := containerVolumeName("custom-worker"); got != "custom-worker-data" {
		t.Fatalf("expected isolated volume name custom-worker-data, got %s", got)
	}
}

func TestLocalWorkerDoesNotMutateOriginalTools(t *testing.T) {
	dir := t.TempDir()
	toolsDir := filepath.Join(dir, "tools")
	_ = os.MkdirAll(toolsDir, 0o755)
	lockPath := filepath.Join(toolsDir, "Cargo.lock")
	_ = os.WriteFile(lockPath, []byte("original"), 0o644)
	srcPath := filepath.Join(dir, "main.cpp")
	_ = os.WriteFile(srcPath, []byte("int main(){}\n"), 0o644)

	runDir := filepath.Join(dir, "run")
	lw := NewLocalWorker(runDir, "pahcer", "/bin/true", 2)
	bundle := &RunBundle{
		RunID:        "r1",
		SourceTarget: "main.cpp",
		SourcePath:   srcPath,
		ToolsDir:     toolsDir,
		SettingTOML:  "[test]\n",
		SettingName:  "pahcer_config.toml",
	}
	if _, err := lw.Prepare(context.Background(), bundle, BuildWorkerRunOptions(lw, 2000, false)); err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	// ワークスペース側を書き換えても元の tools/Cargo.lock が不変であること
	wsLock := filepath.Join(runDir, "workspace", "tools", "Cargo.lock")
	if err := os.WriteFile(wsLock, []byte("mutated"), 0o644); err != nil {
		t.Fatalf("write wsLock: %v", err)
	}
	orig, _ := os.ReadFile(lockPath)
	if string(orig) != "original" {
		t.Fatalf("original tools file was mutated via hardlink: got %q", string(orig))
	}
}
