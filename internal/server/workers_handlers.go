package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/taigatappuri/AHC-Plaza/internal/distributed"
)

type workerActionJob struct {
	mu          sync.Mutex
	ID          string                           `json:"id"`
	Kind        string                           `json:"kind"`   // "setup" or "uninstall"
	Status      string                           `json:"status"` // "running", "needs_ssh_password", "needs_sudo_password", "succeeded", "failed", "cancelled"
	Prompt      string                           `json:"prompt,omitempty"`
	Logs        []string                         `json:"logs"`
	Error       string                           `json:"error,omitempty"`
	Node        *distributed.SanitizedWorkerNode `json:"node,omitempty"`
	CreatedAt   time.Time                        `json:"created_at"`
	UpdatedAt   time.Time                        `json:"updated_at"`
	credCh      chan credentialSubmission
	cancel      context.CancelFunc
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
	cfg, err := distributed.LoadWorkersConfig(s.WorkersConfig)
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return
	}
	cfg.Workers = append(cfg.Workers, node)
	if _, err := distributed.SaveWorkersConfig(s.WorkersConfig, cfg); writeErrorIf(w, http.StatusBadRequest, err) {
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
	cfg, err := distributed.LoadWorkersConfig(s.WorkersConfig)
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return
	}
	cfg.Settings.DefaultScheduleMode = input.DefaultScheduleMode
	cfg.Settings.IncludeLocal = input.IncludeLocal
	cfg.Settings.TimeScaling = input.TimeScaling
	cfg.Settings.LocalThreads = input.LocalThreads
	saved, err := distributed.SaveWorkersConfig(s.WorkersConfig, cfg)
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
	bench, err := distributed.RunParallelBenchmark(r.Context(), cfg.Settings.LocalThreads)
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return
	}
	cfg.Settings.LocalBenchmarkScore = bench.Score
	cfg.Settings.LocalBenchmarkAt = time.Now().UTC().Format(time.RFC3339)
	cfg.RecalculateSpeedFactors()
	saved, err := distributed.SaveWorkersConfig(s.WorkersConfig, cfg)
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
	s.mu.Lock()
	s.workerJobs[job.ID] = job
	s.mu.Unlock()

	go func() {
		defer cancel()
		res, err := distributed.ProvisionRemoteWorker(jobCtx, req, jobCredentialProvider{job: job}, job.appendLog)
		if err != nil {
			job.mu.Lock()
			if job.Status != "cancelled" {
				job.Status = "failed"
			}
			job.Error = err.Error()
			job.Logs = append(job.Logs, "エラー: "+err.Error())
			job.UpdatedAt = time.Now().UTC()
			job.mu.Unlock()
			return
		}
		cfg, loadErr := distributed.LoadWorkersConfig(s.WorkersConfig)
		if loadErr != nil {
			job.mu.Lock()
			job.Status = "failed"
			job.Error = loadErr.Error()
			job.UpdatedAt = time.Now().UTC()
			job.mu.Unlock()
			return
		}
		// 既存に同じ URL のノードがあれば置き換え、無ければ追加
		replaced := false
		for i := range cfg.Workers {
			if cfg.Workers[i].URL == res.Node.URL {
				res.Node.ID = cfg.Workers[i].ID
				cfg.Workers[i] = res.Node
				replaced = true
				break
			}
		}
		if !replaced {
			cfg.Workers = append(cfg.Workers, res.Node)
		}
		cfg.RecalculateSpeedFactors()
		saved, saveErr := distributed.SaveWorkersConfig(s.WorkersConfig, cfg)
		if saveErr != nil {
			job.mu.Lock()
			job.Status = "failed"
			job.Error = saveErr.Error()
			job.UpdatedAt = time.Now().UTC()
			job.mu.Unlock()
			return
		}
		finalNode := res.Node
		if found, _, ok := saved.FindNode(res.Node.ID); ok {
			finalNode = found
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
		select {
		case job.credCh <- credentialSubmission{password: input.Password, cancel: input.Cancel}:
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
		Name        *string  `json:"name"`
		URL         *string  `json:"url"`
		Token       *string  `json:"token"`
		Threads     *int     `json:"threads"`
		Enabled     *bool    `json:"enabled"`
		Group       *string  `json:"group"`
		SpeedFactor *float64 `json:"speed_factor"`
	}
	if writeErrorIf(w, http.StatusBadRequest, decodeJSON(r, &input)) {
		return
	}
	cfg, err := distributed.LoadWorkersConfig(s.WorkersConfig)
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return
	}
	_, idx, ok := cfg.FindNode(workerID)
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("ワーカーが見つかりません"))
		return
	}
	n := &cfg.Workers[idx]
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
	if input.SpeedFactor != nil {
		n.SpeedFactor = *input.SpeedFactor
	}
	saved, err := distributed.SaveWorkersConfig(s.WorkersConfig, cfg)
	if writeErrorIf(w, http.StatusBadRequest, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"worker": saved.Workers[idx].Sanitize()})
}

func (s *Server) deleteWorker(w http.ResponseWriter, r *http.Request, workerID string) {
	cfg, err := distributed.LoadWorkersConfig(s.WorkersConfig)
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return
	}
	_, idx, ok := cfg.FindNode(workerID)
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("ワーカーが見つかりません"))
		return
	}
	cfg.Workers = append(cfg.Workers[:idx], cfg.Workers[idx+1:]...)
	if _, err := distributed.SaveWorkersConfig(s.WorkersConfig, cfg); writeErrorIf(w, http.StatusInternalServerError, err) {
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
	node, idx, ok := cfg.FindNode(workerID)
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("ワーカーが見つかりません"))
		return
	}
	client := distributed.NewWorkerClient(node, 1.0)
	bench, err := client.Benchmark(r.Context(), node.Threads)
	if writeErrorIf(w, http.StatusBadGateway, err) {
		return
	}
	cfg.Workers[idx].BenchmarkScore = bench.Score
	cfg.Workers[idx].BenchmarkThreads = bench.Threads
	cfg.Workers[idx].BenchmarkAt = time.Now().UTC().Format(time.RFC3339)
	cfg.RecalculateSpeedFactors()
	saved, err := distributed.SaveWorkersConfig(s.WorkersConfig, cfg)
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"benchmark": bench,
		"worker":    saved.Workers[idx].Sanitize(),
	})
}

func (s *Server) uninstallWorker(w http.ResponseWriter, r *http.Request, workerID string) {
	var req distributed.UninstallRequest
	if r.Body != nil {
		_ = decodeJSON(r, &req)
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
	s.mu.Lock()
	s.workerJobs[job.ID] = job
	s.mu.Unlock()

	go func() {
		defer cancel()
		if err := distributed.UninstallRemoteWorker(jobCtx, node, req, jobCredentialProvider{job: job}, job.appendLog); err != nil {
			job.mu.Lock()
			if job.Status != "cancelled" {
				job.Status = "failed"
			}
			job.Error = err.Error()
			job.Logs = append(job.Logs, "エラー: "+err.Error())
			job.UpdatedAt = time.Now().UTC()
			job.mu.Unlock()
			return
		}
		latest, loadErr := distributed.LoadWorkersConfig(s.WorkersConfig)
		if loadErr == nil {
			if _, idx, exists := latest.FindNode(workerID); exists {
				latest.Workers = append(latest.Workers[:idx], latest.Workers[idx+1:]...)
				_, _ = distributed.SaveWorkersConfig(s.WorkersConfig, latest)
			}
		}
		job.mu.Lock()
		job.Status = "succeeded"
		job.Logs = append(job.Logs, fmt.Sprintf("ノード %s をアンインストールし、設定から削除しました。", node.Name))
		job.UpdatedAt = time.Now().UTC()
		job.mu.Unlock()
	}()

	writeJSON(w, http.StatusAccepted, job.snapshot())
}
