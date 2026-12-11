package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/taigatappuri/AHC-Plaza/internal/distributed"
)

type workerActionJob struct {
	mu        sync.Mutex
	ID        string                           `json:"id"`
	Kind      string                           `json:"kind"`   // "setup" or "uninstall"
	Status    string                           `json:"status"` // "running", "needs_ssh_password", "needs_sudo_password", "succeeded", "failed", "cancelled"
	Prompt    string                           `json:"prompt,omitempty"`
	Logs      []string                         `json:"logs"`
	Error     string                           `json:"error,omitempty"`
	Node      *distributed.SanitizedWorkerNode `json:"node,omitempty"`
	CreatedAt time.Time                        `json:"created_at"`
	UpdatedAt time.Time                        `json:"updated_at"`
	credCh    chan credentialSubmission
	cancel    context.CancelFunc
}

type credentialSubmission struct {
	password string
	cancel   bool
}

type jobCredentialProvider struct {
	job *workerActionJob
}

func (p jobCredentialProvider) RequestSSHPassword(ctx context.Context, prompt string) (string, error) {
	return p.waitForPassword(ctx, "needs_ssh_password", prompt)
}

func (p jobCredentialProvider) RequestSudoPassword(ctx context.Context, prompt string) (string, error) {
	return p.waitForPassword(ctx, "needs_sudo_password", prompt)
}

func (p jobCredentialProvider) waitForPassword(ctx context.Context, status, prompt string) (string, error) {
	p.job.mu.Lock()
	p.job.Status = status
	p.job.Prompt = prompt
	p.job.UpdatedAt = time.Now().UTC()
	p.job.Logs = append(p.job.Logs, prompt)
	p.job.mu.Unlock()

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case sub := <-p.job.credCh:
		p.job.mu.Lock()
		p.job.Prompt = ""
		p.job.UpdatedAt = time.Now().UTC()
		if sub.cancel {
			p.job.Status = "cancelled"
			p.job.mu.Unlock()
			return "", errors.New("ユーザーによりキャンセルされました")
		}
		p.job.Status = "running"
		p.job.mu.Unlock()
		return sub.password, nil
	}
}

func (j *workerActionJob) appendLog(line string) {
	j.mu.Lock()
	j.Logs = append(j.Logs, line)
	j.UpdatedAt = time.Now().UTC()
	j.mu.Unlock()
}

func (j *workerActionJob) fail(ctx context.Context, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if errors.Is(ctx.Err(), context.Canceled) || j.Status == "cancelled" {
		j.Status = "cancelled"
	} else {
		j.Status = "failed"
	}
	j.Prompt = ""
	j.Error = err.Error()
	j.Logs = append(j.Logs, "エラー: "+err.Error())
	j.UpdatedAt = time.Now().UTC()
}

func (s *Server) registerWorkerJob(job *workerActionJob) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return false
	}
	s.pruneFinishedWorkerJobsLocked(50)
	s.workerJobs[job.ID] = job
	s.runWG.Add(1)
	return true
}

func (j *workerActionJob) snapshot() map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	logs := append([]string(nil), j.Logs...)
	return map[string]any{
		"id":         j.ID,
		"kind":       j.Kind,
		"status":     j.Status,
		"prompt":     j.Prompt,
		"logs":       logs,
		"error":      j.Error,
		"node":       j.Node,
		"created_at": j.CreatedAt,
		"updated_at": j.UpdatedAt,
	}
}

func newJobID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) handleWorkersRoot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := distributed.LoadWorkersConfig(s.WorkersConfig)
		if writeErrorIf(w, http.StatusInternalServerError, err) {
			return
		}
		sanitized := make([]distributed.SanitizedWorkerNode, 0, len(cfg.Workers))
		for _, node := range cfg.Workers {
			sanitized = append(sanitized, node.Sanitize())
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"settings":  cfg.Settings,
			"workers":   sanitized,
			"local_cpu": runtime.NumCPU(),
		})
	case http.MethodPost:
		s.addWorker(w, r)
	default:
		writeMethodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

func (s *Server) addWorker(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ConnectURI string `json:"connect_uri"`
		Name       string `json:"name"`
		URL        string `json:"url"`
		Token      string `json:"token"`
		Threads    int    `json:"threads"`
		Group      string `json:"group"`
		Enabled    *bool  `json:"enabled"`
		TestFirst  *bool  `json:"test_first"`
	}
	if writeErrorIf(w, http.StatusBadRequest, decodeJSON(r, &input)) {
		return
	}
	var node distributed.WorkerNode
	var err error
	if strings.TrimSpace(input.ConnectURI) != "" {
		node, err = distributed.ParseConnectURI(input.ConnectURI)
		if writeErrorIf(w, http.StatusBadRequest, err) {
			return
		}
		if strings.TrimSpace(input.Name) != "" {
			node.Name = strings.TrimSpace(input.Name)
		}
		if input.Threads > 0 {
			node.Threads = input.Threads
		}
		if strings.TrimSpace(input.Group) != "" {
			node.Group = strings.TrimSpace(input.Group)
		}
	} else {
		name := strings.TrimSpace(input.Name)
		if name == "" {
			name = strings.TrimSpace(input.URL)
		}
		node = distributed.WorkerNode{
			ID:      distributed.GenerateNodeID(name),
			Name:    name,
			URL:     strings.TrimRight(strings.TrimSpace(input.URL), "/"),
			Token:   strings.TrimSpace(input.Token),
			Threads: input.Threads,
			Group:   strings.TrimSpace(input.Group),
			Enabled: true,
		}
	}
	if input.Enabled != nil {
		node.Enabled = *input.Enabled
	}
	if writeErrorIf(w, http.StatusBadRequest, distributed.ValidateWorkerURL(node.URL)) {
		return
	}
	var health *distributed.HealthResponse
	if input.TestFirst != nil && *input.TestFirst {
		client := distributed.NewWorkerClient(node, 1.0)
		h, testErr := client.Health(r.Context())
		if writeErrorIf(w, http.StatusBadGateway, testErr) {
			return
		}
		health = &h
	}
	_, err = distributed.UpdateWorkersConfig(s.WorkersConfig, func(cfg *distributed.WorkersConfig) error { return cfg.AddWorker(node) })
	if writeErrorIf(w, http.StatusBadRequest, err) {
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"worker": node.Sanitize(),
		"health": health,
	})
}

func (s *Server) handleWorkerSettings(w http.ResponseWriter, r *http.Request) {
	var input distributed.GlobalSettings
	if writeErrorIf(w, http.StatusBadRequest, decodeJSON(r, &input)) {
		return
	}
	saved, err := distributed.UpdateWorkersConfig(s.WorkersConfig, func(cfg *distributed.WorkersConfig) error {
		cfg.Settings.DefaultScheduleMode = input.DefaultScheduleMode
		cfg.Settings.IncludeLocal = input.IncludeLocal
		cfg.Settings.TimeScaling = input.TimeScaling
		cfg.SetLocalThreads(input.LocalThreads)
		return nil
	})
	if writeErrorIf(w, http.StatusBadRequest, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": saved.Settings})
}

func (s *Server) handleWorkerBenchmarkLocal(w http.ResponseWriter, r *http.Request) {
	cfg, err := distributed.LoadWorkersConfig(s.WorkersConfig)
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return
	}
	var input struct {
		LocalThreads *int `json:"local_threads"`
	}
	if err := decodeJSON(r, &input); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	threads := cfg.Settings.LocalThreads
	if input.LocalThreads != nil {
		threads = *input.LocalThreads
		if threads < 0 {
			writeError(w, http.StatusBadRequest, errors.New("ローカル並列数は0以上にしてください"))
			return
		}
	}
	bench, err := distributed.RunParallelBenchmark(r.Context(), threads)
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return
	}
	saved, err := distributed.UpdateWorkersConfig(s.WorkersConfig, func(current *distributed.WorkersConfig) error {
		if current.Settings.LocalThreads != cfg.Settings.LocalThreads {
			return errors.New("計測中にローカルの並列数が変更されました")
		}
		current.SetLocalThreads(threads)
		current.Settings.LocalBenchmarkScore = bench.Score
		current.Settings.LocalBenchmarkAt = time.Now().UTC().Format(time.RFC3339)
		current.RecalculateSpeedFactors()
		return nil
	})
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return
	}
	sanitized := make([]distributed.SanitizedWorkerNode, 0, len(saved.Workers))
	for _, n := range saved.Workers {
		sanitized = append(sanitized, n.Sanitize())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"benchmark": bench,
		"settings":  saved.Settings,
		"workers":   sanitized,
	})
}

func (s *Server) handleWorkersDiscover(w http.ResponseWriter, r *http.Request) {
	peers := distributed.DiscoverTailscalePeers(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"peers": peers})
}

func (s *Server) handleWorkersSetup(w http.ResponseWriter, r *http.Request) {
	var req distributed.ProvisionRequest
	if writeErrorIf(w, http.StatusBadRequest, decodeJSON(r, &req)) {
		return
	}
	if strings.TrimSpace(req.Target) == "" {
		writeError(w, http.StatusBadRequest, errors.New("接続先（target）を入力してください"))
		return
	}
	jobCtx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	job := &workerActionJob{
		ID:        newJobID(),
		Kind:      "setup",
		Status:    "running",
		Logs:      []string{"セットアップを開始しました..."},
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
		credCh:    make(chan credentialSubmission, 1),
		cancel:    cancel,
	}
	if !s.registerWorkerJob(job) {
		cancel()
		writeError(w, http.StatusServiceUnavailable, errors.New("サーバーを終了中です"))
		return
	}

	go func() {
		defer s.runWG.Done()
		defer cancel()
		res, err := distributed.ProvisionRemoteWorker(jobCtx, req, jobCredentialProvider{job: job}, job.appendLog)
		if err != nil {
			job.fail(jobCtx, err)
			return
		}
		finalNode, saveErr := distributed.SaveProvisionedWorker(jobCtx, s.WorkersConfig, res)
		if saveErr != nil {
			job.fail(jobCtx, saveErr)
			return
		}
		san := finalNode.Sanitize()
		job.mu.Lock()
		job.Status = "succeeded"
		job.Node = &san
		job.Logs = append(job.Logs, fmt.Sprintf("セットアップが完了し、ノード %s を登録しました。", finalNode.Name))
		job.UpdatedAt = time.Now().UTC()
		job.mu.Unlock()
	}()

	writeJSON(w, http.StatusAccepted, job.snapshot())
}

func (s *Server) handleWorkerJob(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/workers/jobs/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeError(w, http.StatusNotFound, errors.New("ジョブIDが指定されていません"))
		return
	}
	jobID := parts[0]
	s.mu.Lock()
	job, ok := s.workerJobs[jobID]
	s.mu.Unlock()
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("ジョブが見つかりません"))
		return
	}
	if len(parts) == 1 && r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, job.snapshot())
		return
	}
	if len(parts) == 2 && parts[1] == "credentials" && r.Method == http.MethodPost {
		var input struct {
			Password string `json:"password"`
			Cancel   bool   `json:"cancel"`
		}
		if writeErrorIf(w, http.StatusBadRequest, decodeJSON(r, &input)) {
			return
		}
		job.mu.Lock()
		defer job.mu.Unlock()
		if job.Status != "needs_ssh_password" && job.Status != "needs_sudo_password" {
			writeError(w, http.StatusConflict, errors.New("現在パスワード入力待ちではありません"))
			return
		}
		select {
		case job.credCh <- credentialSubmission{password: input.Password, cancel: input.Cancel}:
			job.Status = "running"
			job.Prompt = ""
			writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
		default:
			writeError(w, http.StatusConflict, errors.New("現在パスワード入力待ちではありません"))
		}
		return
	}
	if len(parts) == 2 && parts[1] == "cancel" && r.Method == http.MethodPost {
		job.cancel()
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "cancelling"})
		return
	}
	writeError(w, http.StatusNotFound, errors.New("エンドポイントがありません"))
}

func (s *Server) handleWorkerItem(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/workers/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeError(w, http.StatusNotFound, errors.New("ワーカーIDが指定されていません"))
		return
	}
	workerID := parts[0]
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodPut:
			s.updateWorker(w, r, workerID)
		case http.MethodDelete:
			s.deleteWorker(w, r, workerID)
		default:
			writeMethodNotAllowed(w, http.MethodPut, http.MethodDelete)
		}
		return
	}
	if len(parts) == 2 && r.Method == http.MethodPost {
		switch parts[1] {
		case "test":
			s.testWorker(w, r, workerID)
			return
		case "benchmark":
			s.benchmarkWorker(w, r, workerID)
			return
		case "uninstall":
			s.uninstallWorker(w, r, workerID)
			return
		}
	}
	writeError(w, http.StatusNotFound, errors.New("エンドポイントがありません"))
}

func (s *Server) updateWorker(w http.ResponseWriter, r *http.Request, workerID string) {
	var input struct {
		Name            *string  `json:"name"`
		URL             *string  `json:"url"`
		Token           *string  `json:"token"`
		Threads         *int     `json:"threads"`
		Enabled         *bool    `json:"enabled"`
		Group           *string  `json:"group"`
		SpeedFactor     *float64 `json:"speed_factor"`
		SpeedFactorMode string   `json:"speed_factor_mode"`
	}
	if writeErrorIf(w, http.StatusBadRequest, decodeJSON(r, &input)) {
		return
	}
	saved, err := distributed.UpdateWorkersConfig(s.WorkersConfig, func(cfg *distributed.WorkersConfig) error {
		_, idx, ok := cfg.FindNode(workerID)
		if !ok {
			return distributed.ErrWorkerNotFound
		}
		n := &cfg.Workers[idx]
		previous := *n
		if input.Name != nil {
			n.Name = strings.TrimSpace(*input.Name)
		}
		if input.URL != nil {
			n.URL = strings.TrimRight(strings.TrimSpace(*input.URL), "/")
		}
		if input.Token != nil && strings.TrimSpace(*input.Token) != "" {
			n.Token = strings.TrimSpace(*input.Token)
		}
		if input.Threads != nil {
			n.Threads = *input.Threads
		}
		if input.Enabled != nil {
			n.Enabled = *input.Enabled
		}
		if input.Group != nil {
			n.Group = strings.TrimSpace(*input.Group)
		}
		targetChanged := n.URL != previous.URL || n.Threads != previous.Threads
		if targetChanged {
			n.ClearCalibration()
		}
		factor := input.SpeedFactor
		switch input.SpeedFactorMode {
		case "":
			// 旧フォームは変更していない速度比も送信する。
			if targetChanged && factor != nil && *factor == previous.SpeedFactor {
				factor = nil
			}
		case distributed.SpeedFactorAuto:
			var automatic float64
			factor = &automatic
		case distributed.SpeedFactorManual:
			if factor == nil || *factor <= 0 {
				return errors.New("手動の速度比は 0 より大きくしてください")
			}
		default:
			return errors.New("速度比の設定は auto または manual にしてください")
		}
		if factor != nil {
			n.SpeedFactor = *factor
			n.SpeedFactorMode = distributed.SpeedFactorManual
			if n.SpeedFactor == 0 {
				n.SpeedFactorMode = distributed.SpeedFactorAuto
			}
		}
		return nil
	})
	if errors.Is(err, distributed.ErrWorkerNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if writeErrorIf(w, http.StatusBadRequest, err) {
		return
	}
	node, _, _ := saved.FindNode(workerID)
	writeJSON(w, http.StatusOK, map[string]any{"worker": node.Sanitize()})
}

func (s *Server) deleteWorker(w http.ResponseWriter, r *http.Request, workerID string) {
	_, err := distributed.UpdateWorkersConfig(s.WorkersConfig, func(cfg *distributed.WorkersConfig) error { return cfg.RemoveWorker(workerID) })
	if errors.Is(err, distributed.ErrWorkerNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) testWorker(w http.ResponseWriter, r *http.Request, workerID string) {
	cfg, err := distributed.LoadWorkersConfig(s.WorkersConfig)
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return
	}
	node, _, ok := cfg.FindNode(workerID)
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("ワーカーが見つかりません"))
		return
	}
	client := distributed.NewWorkerClient(node, node.EffectiveSpeedFactor(cfg.Settings.LocalBenchmarkScore))
	health, err := client.Health(r.Context())
	if writeErrorIf(w, http.StatusBadGateway, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"health": health})
}

func (s *Server) benchmarkWorker(w http.ResponseWriter, r *http.Request, workerID string) {
	cfg, err := distributed.LoadWorkersConfig(s.WorkersConfig)
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return
	}
	node, _, ok := cfg.FindNode(workerID)
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("ワーカーが見つかりません"))
		return
	}
	client := distributed.NewWorkerClient(node, 1.0)
	bench, err := client.Benchmark(r.Context(), node.Threads)
	if writeErrorIf(w, http.StatusBadGateway, err) {
		return
	}
	saved, err := distributed.UpdateWorkersConfig(s.WorkersConfig, func(cfg *distributed.WorkersConfig) error {
		current, idx, ok := cfg.FindNode(workerID)
		if !ok {
			return distributed.ErrWorkerNotFound
		}
		if current.Threads != node.Threads || current.URL != node.URL {
			return errors.New("計測中に計算資源の設定が変更されました")
		}
		cfg.Workers[idx].BenchmarkScore = bench.Score
		cfg.Workers[idx].BenchmarkThreads = bench.Threads
		cfg.Workers[idx].BenchmarkAt = time.Now().UTC().Format(time.RFC3339)
		cfg.RecalculateSpeedFactors()
		return nil
	})
	if errors.Is(err, distributed.ErrWorkerNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return
	}
	node, _, _ = saved.FindNode(workerID)
	writeJSON(w, http.StatusOK, map[string]any{
		"benchmark": bench,
		"worker":    node.Sanitize(),
	})
}

func (s *Server) uninstallWorker(w http.ResponseWriter, r *http.Request, workerID string) {
	var req distributed.UninstallRequest
	if r.Body != nil {
		if err := decodeJSON(r, &req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, err)
			return
		}
	}
	cfg, err := distributed.LoadWorkersConfig(s.WorkersConfig)
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return
	}
	node, _, ok := cfg.FindNode(workerID)
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("ワーカーが見つかりません"))
		return
	}
	jobCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	job := &workerActionJob{
		ID:        newJobID(),
		Kind:      "uninstall",
		Status:    "running",
		Logs:      []string{fmt.Sprintf("%s のアンインストールを開始しました...", node.Name)},
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
		credCh:    make(chan credentialSubmission, 1),
		cancel:    cancel,
	}
	if !s.registerWorkerJob(job) {
		cancel()
		writeError(w, http.StatusServiceUnavailable, errors.New("サーバーを終了中です"))
		return
	}

	go func() {
		defer s.runWG.Done()
		defer cancel()
		if err := distributed.UninstallRemoteWorker(jobCtx, node, req, jobCredentialProvider{job: job}, job.appendLog); err != nil {
			job.fail(jobCtx, err)
			return
		}
		_, err := distributed.UpdateWorkersConfig(s.WorkersConfig, func(cfg *distributed.WorkersConfig) error { return cfg.RemoveDeployment(node) })
		if err != nil {
			job.fail(jobCtx, fmt.Errorf("リモート削除後の登録解除に失敗しました: %w", err))
			return
		}
		job.mu.Lock()
		job.Status = "succeeded"
		job.Logs = append(job.Logs, fmt.Sprintf("ノード %s をアンインストールし、設定から削除しました。", node.Name))
		job.UpdatedAt = time.Now().UTC()
		job.mu.Unlock()
	}()

	writeJSON(w, http.StatusAccepted, job.snapshot())
}

func (s *Server) pruneFinishedWorkerJobsLocked(maxKeep int) {
	if len(s.workerJobs) < maxKeep {
		return
	}
	for id, j := range s.workerJobs {
		j.mu.Lock()
		finished := j.Status == "succeeded" || j.Status == "failed" || j.Status == "cancelled"
		j.mu.Unlock()
		if finished {
			delete(s.workerJobs, id)
			if len(s.workerJobs) < maxKeep {
				break
			}
		}
	}
}
