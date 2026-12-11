package distributed

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/taigatappuri/AHC-Plaza/internal/pahcer"
	"github.com/taigatappuri/AHC-Plaza/internal/process"
)

const defaultRunTTL = 30 * time.Minute

type WorkerServerOptions struct {
	DataDir        string
	Token          string
	DefaultThreads int
	MaxCacheBytes  int64
	PahcerBinary   string
	CaseRunner     string
	Version        string
}

type workerRunSession struct {
	mu            sync.Mutex
	runID         string
	workspaceDir  string
	settingPath   string
	toolsHash     string
	threads       int
	timeoutMS     int
	env           []string
	lastUsed      time.Time
	activeCancels map[string]context.CancelFunc
	chunkIDs      map[string]bool
	chunks        sync.WaitGroup
	cancelled     bool
}

// WorkerServer はリモート計算資源側で常駐する HTTP ワーカーサーバーです。
type WorkerServer struct {
	Cache          *WorkerCache
	Token          string
	TokenFilePath  string
	DefaultThreads int
	PahcerBinary   string
	CaseRunner     string
	Version        string

	mu       sync.Mutex
	runs     map[string]*workerRunSession
	stopGC   chan struct{}
	stopOnce sync.Once
	closing  bool
	wg       sync.WaitGroup
	unlock   func()
}

func NewWorkerServer(opts WorkerServerOptions) (*WorkerServer, error) {
	if opts.DataDir == "" {
		return nil, errors.New("data-dir は必須です")
	}
	cache, err := NewWorkerCache(opts.DataDir, opts.MaxCacheBytes)
	if err != nil {
		return nil, err
	}
	unlock, err := cache.lockDataDir()
	if err != nil {
		return nil, err
	}
	// 排他取得後に、前回の異常終了で残った一時ワークスペースだけを回収する。
	runsDir := filepath.Join(cache.Root, "runs")
	if err := os.RemoveAll(runsDir); err != nil {
		unlock()
		return nil, err
	}
	if err := os.MkdirAll(runsDir, 0o755); err != nil {
		unlock()
		return nil, err
	}
	token := strings.TrimSpace(opts.Token)
	tokenPath := filepath.Join(cache.Root, "token")
	if token == "" {
		loaded, err := loadOrCreateWorkerToken(tokenPath)
		if err != nil {
			unlock()
			return nil, err
		}
		token = loaded
	}
	if opts.PahcerBinary == "" {
		opts.PahcerBinary = "pahcer"
	}
	if opts.CaseRunner == "" {
		exe, err := os.Executable()
		if err != nil {
			unlock()
			return nil, fmt.Errorf("実行バイナリを特定できません: %w", err)
		}
		opts.CaseRunner = exe
	}
	if opts.DefaultThreads <= 0 {
		opts.DefaultThreads = runtime.NumCPU()
		if opts.DefaultThreads < 1 {
			opts.DefaultThreads = 1
		}
	}
	if opts.Version == "" {
		opts.Version = "dev"
	}
	s := &WorkerServer{
		Cache:          cache,
		Token:          token,
		TokenFilePath:  tokenPath,
		DefaultThreads: opts.DefaultThreads,
		PahcerBinary:   opts.PahcerBinary,
		CaseRunner:     opts.CaseRunner,
		Version:        opts.Version,
		runs:           make(map[string]*workerRunSession),
		stopGC:         make(chan struct{}),
		unlock:         unlock,
	}
	s.wg.Go(s.runGCLoop)
	return s, nil
}

func loadOrCreateWorkerToken(path string) (string, error) {
	if raw, err := os.ReadFile(path); err == nil {
		if t := strings.TrimSpace(string(raw)); t != "" {
			return t, nil
		}
	}
	t, err := GenerateToken()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(t+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("トークンを保存できません: %w", err)
	}
	return t, nil
}

func (s *WorkerServer) Close() {
	s.stopOnce.Do(func() {
		s.mu.Lock()
		s.closing = true
		close(s.stopGC)
		sessions := s.runs
		s.runs = make(map[string]*workerRunSession)
		s.mu.Unlock()
		for _, sess := range sessions {
			sess.cancel()
		}
		s.wg.Wait()
		for _, sess := range sessions {
			s.removeSession(sess)
		}
		s.Cache.gcWG.Wait()
		s.unlock()
	})
}

func (s *WorkerServer) removeSession(sess *workerRunSession) {
	sess.cancel()
	sess.chunks.Wait()
	_ = os.RemoveAll(sess.workspaceDir)
	s.Cache.releaseTools(sess.toolsHash)
}

func (s *WorkerServer) runGCLoop() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopGC:
			return
		case <-ticker.C:
			s.gcExpiredRuns(defaultRunTTL)
			s.Cache.EnforceLimit()
		}
	}
}

func (s *WorkerServer) gcExpiredRuns(ttl time.Duration) {
	cutoff := time.Now().Add(-ttl)
	s.mu.Lock()
	var expired []*workerRunSession
	for id, sess := range s.runs {
		sess.mu.Lock()
		idle := len(sess.activeCancels) == 0 && sess.lastUsed.Before(cutoff)
		sess.mu.Unlock()
		if idle {
			expired = append(expired, sess)
			delete(s.runs, id)
		}
	}
	s.mu.Unlock()
	for _, sess := range expired {
		s.removeSession(sess)
	}
}

func (s *WorkerServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", s.auth(s.handleHealth))
	mux.HandleFunc("POST /v1/benchmark", s.auth(s.handleBenchmark))
	mux.HandleFunc("POST /v1/blobs/check", s.auth(s.handleBlobsCheck))
	mux.HandleFunc("PUT /v1/blobs/", s.auth(s.handleBlobPut))
	mux.HandleFunc("GET /v1/tools/", s.auth(s.handleToolsCheck))
	mux.HandleFunc("PUT /v1/tools/", s.auth(s.handleToolsPut))
	mux.HandleFunc("GET /v1/projects/", s.auth(s.handleProjectCheck))
	mux.HandleFunc("PUT /v1/projects/", s.auth(s.handleProjectPut))
	mux.HandleFunc("POST /v1/runs/", s.auth(s.handleRunPost))
	mux.HandleFunc("DELETE /v1/runs/", s.auth(s.handleRunDelete))
	return mux
}

func (s *WorkerServer) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Token != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if got == r.Header.Get("Authorization") || subtle.ConstantTimeCompare([]byte(got), []byte(s.Token)) != 1 {
				writeWorkerJSON(w, http.StatusUnauthorized, map[string]string{"error": "認証に失敗しました"})
				return
			}
		}
		s.mu.Lock()
		if s.closing {
			s.mu.Unlock()
			writeWorkerJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "ワーカーを終了中です"})
			return
		}
		s.wg.Add(1)
		s.mu.Unlock()
		defer s.wg.Done()
		next(w, r)
	}
}

func (s *WorkerServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	hostname, _ := os.Hostname()
	pahcerVer, hasPahcer := probeCommandVersion(s.PahcerBinary, "--version")
	gxxVer, hasGXX := probeCommandVersion("g++", "--version")
	_, hasCargo := probeCommandVersion("cargo", "--version")

	s.mu.Lock()
	active := len(s.runs)
	s.mu.Unlock()

	writeWorkerJSON(w, http.StatusOK, HealthResponse{
		Status:          "ok",
		Version:         s.Version,
		Hostname:        hostname,
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		NumCPU:          runtime.NumCPU(),
		DefaultThreads:  s.DefaultThreads,
		HasPahcer:       hasPahcer,
		PahcerVersion:   pahcerVer,
		HasGXX:          hasGXX,
		CompilerVersion: gxxVer,
		HasCargo:        hasCargo,
		ActiveRuns:      active,
		CacheBytes:      s.Cache.TotalBytes(),
	})
}

func (s *WorkerServer) handleBenchmark(w http.ResponseWriter, r *http.Request) {
	var req BenchmarkRequest
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req)
	}
	threads := req.Threads
	if threads <= 0 {
		threads = s.DefaultThreads
	}
	res, err := RunParallelBenchmark(r.Context(), threads)
	if err != nil {
		writeWorkerJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeWorkerJSON(w, http.StatusOK, res)
}

func (s *WorkerServer) handleBlobsCheck(w http.ResponseWriter, r *http.Request) {
	var req BlobCheckRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&req); err != nil {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	missing := make([]string, 0)
	seen := make(map[string]struct{}, len(req.Hashes))
	for _, h := range req.Hashes {
		if _, dup := seen[h]; dup {
			continue
		}
		seen[h] = struct{}{}
		if !validSHA256(h) {
			writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": "不正なハッシュが含まれています"})
			return
		}
		if !s.Cache.HasBlob(h) {
			missing = append(missing, h)
		}
	}
	writeWorkerJSON(w, http.StatusOK, BlobCheckResponse{Missing: missing})
}

func (s *WorkerServer) handleBlobPut(w http.ResponseWriter, r *http.Request) {
	hash := strings.TrimPrefix(r.URL.Path, "/v1/blobs/")
	if !validSHA256(hash) {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": "不正なハッシュです"})
		return
	}
	if err := s.Cache.PutBlob(hash, io.LimitReader(r.Body, 128<<20)); err != nil {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeWorkerJSON(w, http.StatusOK, map[string]string{"status": "stored", "sha256": hash})
}

func (s *WorkerServer) handleToolsCheck(w http.ResponseWriter, r *http.Request) {
	hash := strings.TrimPrefix(r.URL.Path, "/v1/tools/")
	if !validSHA256(hash) {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": "不正なtoolsハッシュです"})
		return
	}
	writeWorkerJSON(w, http.StatusOK, ToolsCheckResponse{Exists: s.Cache.HasTools(hash)})
}

func (s *WorkerServer) handleToolsPut(w http.ResponseWriter, r *http.Request) {
	hash := strings.TrimPrefix(r.URL.Path, "/v1/tools/")
	if !validSHA256(hash) {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": "不正なtoolsハッシュです"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 256<<20))
	if err != nil {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.Cache.PutTools(hash, body); err != nil {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeWorkerJSON(w, http.StatusOK, map[string]string{"status": "stored"})
}

func (s *WorkerServer) handleProjectCheck(w http.ResponseWriter, r *http.Request) {
	hash := strings.TrimPrefix(r.URL.Path, "/v1/projects/")
	if !validSHA256(hash) {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": "不正なprojectハッシュです"})
		return
	}
	writeWorkerJSON(w, http.StatusOK, ToolsCheckResponse{Exists: s.Cache.HasProject(hash)})
}

func (s *WorkerServer) handleProjectPut(w http.ResponseWriter, r *http.Request) {
	hash := strings.TrimPrefix(r.URL.Path, "/v1/projects/")
	if !validSHA256(hash) {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": "不正なprojectハッシュです"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 256<<20))
	if err != nil {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.Cache.PutProject(hash, body); err != nil {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeWorkerJSON(w, http.StatusOK, map[string]string{"status": "stored"})
}

var safeIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func (s *WorkerServer) handleRunPost(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/v1/runs/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) != 2 || !validRunID(parts[0]) {
		writeWorkerJSON(w, http.StatusNotFound, map[string]string{"error": "エンドポイントが見つかりません"})
		return
	}
	runID, action := parts[0], parts[1]
	switch action {
	case "prepare":
		s.handleRunPrepare(w, r, runID)
	case "chunks":
		s.handleRunChunk(w, r, runID)
	case "cancel":
		s.handleRunCancel(w, r, runID)
	default:
		writeWorkerJSON(w, http.StatusNotFound, map[string]string{"error": "エンドポイントが見つかりません"})
	}
}

func (s *WorkerServer) handleRunPrepare(w http.ResponseWriter, r *http.Request, runID string) {
	var req PrepareRunRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&req); err != nil {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.SourceHash == "" || !s.Cache.HasBlob(req.SourceHash) {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": "ソースファイルのblobが未転送です"})
		return
	}
	sourceTarget := req.SourceTarget
	if sourceTarget == "" {
		sourceTarget = "main.cpp"
	}
	cleanedTarget := filepath.Clean(filepath.FromSlash(sourceTarget))
	if filepath.IsAbs(cleanedTarget) || !filepath.IsLocal(cleanedTarget) {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": "source_target が不正です"})
		return
	}
	settingName := filepath.Base(strings.TrimSpace(req.SettingName))
	if settingName == "" || settingName == "." || settingName == "/" {
		settingName = "pahcer_config.toml"
	}

	s.mu.Lock()
	_, exists := s.runs[runID]
	s.mu.Unlock()
	if exists {
		writeWorkerJSON(w, http.StatusConflict, map[string]string{"error": "同じIDのRunがすでに準備されています"})
		return
	}
	wsDir, err := os.MkdirTemp(filepath.Join(s.Cache.Root, "runs"), "run-")
	if err != nil {
		writeWorkerJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	var retainedHash string
	registered := false
	defer func() {
		if !registered {
			_ = os.RemoveAll(wsDir)
			s.Cache.releaseTools(retainedHash)
		}
	}()

	if req.ProjectHash != "" {
		if !s.Cache.HasProject(req.ProjectHash) {
			writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": "projectキャッシュが未転送です"})
			return
		}
		projBase, err := s.Cache.ProjectDir(req.ProjectHash)
		if err != nil {
			writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := copyTreeRegular(filepath.Join(projBase, "src"), wsDir); err != nil {
			writeWorkerJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	if req.ToolsHash != "" {
		if !s.Cache.retainTools(req.ToolsHash) {
			writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": "toolsキャッシュが未転送です"})
			return
		}
		retainedHash = req.ToolsHash
		toolsSrc, err := s.Cache.ToolsSrcDir(req.ToolsHash)
		if err != nil {
			writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := copyTreeRegular(toolsSrc, filepath.Join(wsDir, "tools")); err != nil {
			writeWorkerJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		targetDir, _ := s.Cache.ToolsTargetDir(req.ToolsHash)
		wsTarget := filepath.Join(wsDir, "tools", "target")
		if err := os.RemoveAll(wsTarget); err != nil {
			writeWorkerJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if err := os.Symlink(targetDir, wsTarget); err != nil {
			writeWorkerJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	for _, sub := range []string{"in", "out", "err"} {
		if err := os.MkdirAll(filepath.Join(wsDir, "tools", sub), 0o755); err != nil {
			writeWorkerJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	// ソースファイルはコンパイル対象なのでコピー（ハードリンクで元キャッシュを変えない）
	if err := s.Cache.CopyBlob(req.SourceHash, filepath.Join(wsDir, cleanedTarget)); err != nil {
		writeWorkerJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	for fileName, blobHash := range req.InputBlobs {
		base := filepath.Base(fileName)
		if base != fileName || base == "." || base == ".." {
			writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("不正な入力ファイル名です: %q", fileName)})
			return
		}
		if err := s.Cache.CopyBlob(blobHash, filepath.Join(wsDir, "tools", "in", base)); err != nil {
			writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("入力ケースを展開できません (%s): %v", base, err)})
			return
		}
	}
	settingPath := filepath.Join(wsDir, settingName+".orig")
	if err := os.WriteFile(settingPath, []byte(req.SettingTOML), 0o644); err != nil {
		writeWorkerJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	threads := req.Threads
	if threads <= 0 {
		threads = s.DefaultThreads
	}
	timeoutMS := req.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = 2000
	}
	var buildDigest string
	if req.TrackBuild {
		buildDigest, err = workerBuildDigest(settingPath, wsDir, s.PahcerBinary)
		if err != nil {
			writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("ビルド環境を確認できません: %v", err)})
			return
		}
	}
	sess := &workerRunSession{
		runID:         runID,
		workspaceDir:  wsDir,
		settingPath:   settingPath,
		toolsHash:     req.ToolsHash,
		threads:       threads,
		timeoutMS:     timeoutMS,
		env:           append([]string(nil), req.Env...),
		lastUsed:      time.Now(),
		activeCancels: make(map[string]context.CancelFunc),
		chunkIDs:      make(map[string]bool),
	}
	s.mu.Lock()
	if s.closing || r.Context().Err() != nil {
		s.mu.Unlock()
		writeWorkerJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "準備が中断されました"})
		return
	}
	if _, exists := s.runs[runID]; exists {
		s.mu.Unlock()
		writeWorkerJSON(w, http.StatusConflict, map[string]string{"error": "同じIDのRunがすでに準備されています"})
		return
	}
	s.runs[runID] = sess
	registered = true
	s.mu.Unlock()

	gxxVer, _ := probeCommandVersion("g++", "--version")
	pahcerVer, _ := probeCommandVersion(s.PahcerBinary, "--version")
	writeWorkerJSON(w, http.StatusOK, PrepareRunResponse{
		BuildDigest:     buildDigest,
		Ready:           true,
		EffectiveThread: threads,
		CompilerVersion: gxxVer,
		PahcerVersion:   pahcerVer,
	})
}

func (s *WorkerServer) handleRunChunk(w http.ResponseWriter, r *http.Request, runID string) {
	var req RunChunkRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.ChunkID == "" || !safeIDPattern.MatchString(req.ChunkID) {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": "chunk_id が不正です"})
		return
	}
	if req.StartSeed < 0 || req.EndSeed <= req.StartSeed {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": "seed 範囲が不正です"})
		return
	}
	s.mu.Lock()
	sess, ok := s.runs[runID]
	s.mu.Unlock()
	if !ok {
		writeWorkerJSON(w, http.StatusNotFound, map[string]string{"error": "Runワークスペースが準備されていません"})
		return
	}

	sess.mu.Lock()
	if sess.cancelled {
		sess.mu.Unlock()
		writeWorkerJSON(w, http.StatusOK, RunChunkResponse{ChunkID: req.ChunkID, Status: "cancelled"})
		return
	}
	if sess.chunkIDs[req.ChunkID] {
		sess.mu.Unlock()
		writeWorkerJSON(w, http.StatusConflict, map[string]string{"error": "同じチャンクIDがすでに使用されています"})
		return
	}
	chunkCtx, cancel := context.WithCancel(r.Context())
	sess.chunks.Add(1)
	sess.chunkIDs[req.ChunkID] = true
	sess.activeCancels[req.ChunkID] = cancel
	sess.lastUsed = time.Now()
	threads := req.Threads
	if threads <= 0 {
		threads = sess.threads
	}
	timeoutMS := req.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = sess.timeoutMS
	}
	envCopy := append([]string(nil), sess.env...)
	wsDir := sess.workspaceDir
	origSetting := sess.settingPath
	toolsHash := sess.toolsHash
	sess.mu.Unlock()

	defer func() {
		cancel()
		sess.mu.Lock()
		delete(sess.activeCancels, req.ChunkID)
		sess.lastUsed = time.Now()
		sess.mu.Unlock()
		sess.chunks.Done()
	}()

	outDirRel := "pahcer_chunk_" + req.ChunkID
	settingFileName := "pahcer_chunk_" + req.ChunkID + ".toml"
	chunkSettingPath := filepath.Join(wsDir, settingFileName)
	err := pahcer.RewriteSettingFile(origSetting, chunkSettingPath, req.StartSeed, req.EndSeed, outDirRel, pahcer.WorkspaceOptions{
		Threads:                 threads,
		CaseTimeoutMilliseconds: timeoutMS,
		CaseRunner:              s.CaseRunner,
		Env:                     envCopy,
	})
	if err != nil {
		writeWorkerJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	runnerEnv := []string{"CARGO_HOME=" + s.Cache.CargoHomeDir()}
	if toolsHash != "" {
		if targetDir, tErr := s.Cache.ToolsTargetDir(toolsHash); tErr == nil {
			runnerEnv = append(runnerEnv, "CARGO_TARGET_DIR="+targetDir)
		}
	}

	stdoutPath := filepath.Join(wsDir, "chunk_"+req.ChunkID+"_stdout.log")
	stderrPath := filepath.Join(wsDir, "chunk_"+req.ChunkID+"_stderr.log")
	runner := pahcer.NewRunner(s.PahcerBinary)
	procRes, runErr := runner.Run(chunkCtx, pahcer.Request{
		WorkingDir:  wsDir,
		SettingFile: settingFileName,
		StdoutPath:  stdoutPath,
		StderrPath:  stderrPath,
		Timeout:     0,
		NoCompile:   req.NoCompile,
		Env:         runnerEnv,
	})
	stdoutBytes, _ := os.ReadFile(stdoutPath)
	stderrBytes, _ := os.ReadFile(stderrPath)

	resp := RunChunkResponse{
		ChunkID:  req.ChunkID,
		ExitCode: procRes.ExitCode,
		Stdout:   string(stdoutBytes),
		Stderr:   string(stderrBytes),
	}
	if runErr != nil {
		resp.Status = "failed"
		resp.Error = runErr.Error()
		writeWorkerJSON(w, http.StatusOK, resp)
		return
	}

	switch procRes.Status {
	case process.StatusSucceeded:
		resp.Status = "succeeded"
	case process.StatusCancelled:
		resp.Status = "cancelled"
		if procRes.Error != nil {
			resp.Error = procRes.Error.Error()
		}
	default:
		resp.Status = "failed"
		if procRes.Error != nil {
			resp.Error = procRes.Error.Error()
		}
	}

	resultFile, parseErr := pahcer.LoadLatestResultFromDir(filepath.Join(wsDir, outDirRel))
	if parseErr != nil {
		if !req.NoCompile && resp.Status == "failed" {
			resp.Status = "compile_failed"
			if resp.Error == "" {
				resp.Error = "コンパイルに失敗しました"
			}
		} else if resp.Status == "succeeded" {
			resp.Status = "failed"
			resp.Error = parseErr.Error()
		}
		writeWorkerJSON(w, http.StatusOK, resp)
		return
	}

	waSeeds := make(map[uint64]bool, len(resultFile.WrongAnswerSeeds))
	for _, seed := range resultFile.WrongAnswerSeeds {
		waSeeds[seed] = true
	}
	resp.Cases = make([]CaseOutcome, 0, len(resultFile.Cases))
	artifactFiles := make(map[string]string, len(resultFile.Cases)*2)
	for _, item := range resultFile.Cases {
		errMsg := item.ErrorMessage
		if item.MissingScore {
			errMsg = "score is missing from the case result"
		}
		status := "succeeded"
		timedOut := item.TimedOut()
		wa := waSeeds[item.Seed]
		if timedOut {
			status = "tle"
		} else if wa || errMsg != "" {
			status = "wa"
		}
		resp.Cases = append(resp.Cases, CaseOutcome{
			Seed:            item.Seed,
			Score:           item.Score,
			ExecutionTimeNs: pahcer.ExecutionDuration(item.ExecutionTime).Nanoseconds(),
			Status:          status,
			ErrorMessage:    errMsg,
			MissingScore:    item.MissingScore,
			TimedOut:        timedOut,
			WrongAnswer:     wa,
		})
		num := fmt.Sprintf("%04d.txt", item.Seed)
		artifactFiles["out/"+num] = filepath.Join(wsDir, "tools", "out", num)
		artifactFiles["err/"+num] = filepath.Join(wsDir, "tools", "err", num)
	}
	if len(artifactFiles) > 0 {
		tarGz, err := ArchiveFiles(artifactFiles)
		if err != nil {
			writeWorkerJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("チャンクの成果物を読み取れません: %v", err)})
			return
		}
		resp.ArtifactsTarGzB64 = base64.StdEncoding.EncodeToString(tarGz)
	}
	writeWorkerJSON(w, http.StatusOK, resp)
}

func (s *WorkerServer) handleRunCancel(w http.ResponseWriter, r *http.Request, runID string) {
	s.mu.Lock()
	sess, ok := s.runs[runID]
	s.mu.Unlock()
	if ok {
		sess.cancel()
	}
	writeWorkerJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
}

func (s *WorkerServer) handleRunDelete(w http.ResponseWriter, r *http.Request) {
	runID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/runs/"), "/")
	if !validRunID(runID) {
		writeWorkerJSON(w, http.StatusBadRequest, map[string]string{"error": "runIDが不正です"})
		return
	}
	s.mu.Lock()
	sess, ok := s.runs[runID]
	delete(s.runs, runID)
	s.mu.Unlock()
	if ok {
		sess.cancel()
		s.wg.Go(func() { s.removeSession(sess) })
	}
	writeWorkerJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func validRunID(id string) bool {
	return safeIDPattern.MatchString(id) && id != "." && id != ".."
}

func (sess *workerRunSession) cancel() {
	sess.mu.Lock()
	sess.cancelled = true
	cancels := make([]context.CancelFunc, 0, len(sess.activeCancels))
	for _, fn := range sess.activeCancels {
		cancels = append(cancels, fn)
	}
	sess.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func writeWorkerJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func probeCommandVersion(name string, args ...string) (string, bool) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, args...).Output()
	if err != nil {
		return "", true
	}
	firstLine := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	return firstLine, true
}

// DetectedEndpoint はワーカー起動時に表示する接続候補です。
type DetectedEndpoint struct {
	Label string
	URL   string
}

// DetectEndpointAddresses はローカルインターフェースから Tailscale / LAN の接続候補を列挙します。
func DetectEndpointAddresses(port int) []DetectedEndpoint {
	_, tsNet, _ := net.ParseCIDR("100.64.0.0/10")
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var tsEndpoints, lanEndpoints []DetectedEndpoint
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			epURL := "http://" + net.JoinHostPort(ip.String(), strconv.Itoa(port))
			if tsNet != nil && tsNet.Contains(ip) {
				tsEndpoints = append(tsEndpoints, DetectedEndpoint{Label: "tailscale", URL: epURL})
			} else {
				lanEndpoints = append(lanEndpoints, DetectedEndpoint{Label: "lan", URL: epURL})
			}
		}
	}
	return append(tsEndpoints, lanEndpoints...)
}
