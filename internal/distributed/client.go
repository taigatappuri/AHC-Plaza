package distributed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/taigatappuri/AHC-Plaza/internal/domain"
)

// RunBundle は親機から各ワーカーへ配布する Run の共通資材です。
type RunBundle struct {
	TrackBuild    bool
	RunID         string
	SourceTarget  string
	SourcePath    string
	SourceHash    string
	SettingTOML   string
	SettingName   string
	ToolsDir      string
	ToolsTarGz    []byte
	ToolsHash     string
	ProjectDir    string
	ProjectTarGz  []byte
	ProjectHash   string
	Inputs        []domain.InputCase
	InputBlobMap  map[string]string // "0000.txt" -> sha256
	BlobPathBySHA map[string]string // sha256 -> local file path
}

// WorkerRunOptions はワーカーごとの実行オプションです。
type WorkerRunOptions struct {
	Threads       int
	TimeoutMS     int
	BaseTimeoutMS int
	SpeedFactor   float64
	TimeScaling   bool
	Env           []string
}

// Worker は local / http ワーカーの共通インターフェースです。
type Worker interface {
	ID() string
	Name() string
	IsLocal() bool
	ConfiguredThreads() int
	Threads() int
	SpeedFactor() float64
	Prepare(ctx context.Context, bundle *RunBundle, opts WorkerRunOptions) (PrepareRunResponse, error)
	RunChunk(ctx context.Context, runID string, req RunChunkRequest) (RunChunkResponse, error)
	Cancel(ctx context.Context, runID string) error
	Cleanup(ctx context.Context, runID string) error
}

// WorkerClient は HTTP ワーカーと通信するクライアントです。
type WorkerClient struct {
	Node        WorkerNode
	Speed       float64
	HTTPClient  *http.Client
	LongClient  *http.Client
	resolvedThr int
}

func NewWorkerClient(node WorkerNode, speedFactor float64) *WorkerClient {
	if speedFactor <= 0 {
		speedFactor = 1.0
	}
	return &WorkerClient{
		Node:  node,
		Speed: speedFactor,
		HTTPClient: &http.Client{
			Timeout: 30 * time.Second,
		},
		LongClient: &http.Client{
			Timeout: 0, // コンテキスト側で制御（長時間チャンク対応）
		},
		resolvedThr: node.Threads,
	}
}

func (c *WorkerClient) ID() string           { return c.Node.ID }
func (c *WorkerClient) Name() string         { return c.Node.Name }
func (c *WorkerClient) IsLocal() bool        { return false }
func (c *WorkerClient) SpeedFactor() float64 { return c.Speed }
func (c *WorkerClient) ConfiguredThreads() int {
	return c.Node.Threads
}
func (c *WorkerClient) Threads() int {
	if c.resolvedThr > 0 {
		return c.resolvedThr
	}
	if c.Node.Threads > 0 {
		return c.Node.Threads
	}
	return 1
}

func (c *WorkerClient) Health(ctx context.Context) (HealthResponse, error) {
	var resp HealthResponse
	if err := c.doJSON(ctx, c.HTTPClient, http.MethodGet, "/v1/health", nil, &resp); err != nil {
		return HealthResponse{}, err
	}
	if c.Node.Threads <= 0 && resp.DefaultThreads > 0 {
		c.resolvedThr = resp.DefaultThreads
	}
	return resp, nil
}

func (c *WorkerClient) Benchmark(ctx context.Context, threads int) (BenchmarkResponse, error) {
	var resp BenchmarkResponse
	benchCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if err := c.doJSON(benchCtx, c.LongClient, http.MethodPost, "/v1/benchmark", BenchmarkRequest{Threads: threads}, &resp); err != nil {
		return BenchmarkResponse{}, err
	}
	return resp, nil
}

func (c *WorkerClient) Prepare(ctx context.Context, bundle *RunBundle, opts WorkerRunOptions) (PrepareRunResponse, error) {
	// 1. 必要な blob ハッシュを確認し、未所持分のみ転送
	hashes := make([]string, 0, len(bundle.InputBlobMap)+1)
	hashes = append(hashes, bundle.SourceHash)
	for _, h := range bundle.InputBlobMap {
		hashes = append(hashes, h)
	}
	var checkResp BlobCheckResponse
	if err := c.doJSON(ctx, c.HTTPClient, http.MethodPost, "/v1/blobs/check", BlobCheckRequest{Hashes: hashes}, &checkResp); err != nil {
		return PrepareRunResponse{}, fmt.Errorf("blob確認失敗 (%s): %w", c.Node.Name, err)
	}
	for _, missingHash := range checkResp.Missing {
		path, ok := bundle.BlobPathBySHA[missingHash]
		if !ok {
			return PrepareRunResponse{}, fmt.Errorf("ローカルにblobが見つかりません: %s", missingHash)
		}
		if err := c.uploadBlob(ctx, missingHash, path); err != nil {
			return PrepareRunResponse{}, fmt.Errorf("blob転送失敗 (%s): %w", c.Node.Name, err)
		}
	}

	// 2. tools キャッシュ確認・差分転送
	if bundle.ToolsHash != "" && len(bundle.ToolsTarGz) > 0 {
		var toolsCheck ToolsCheckResponse
		if err := c.doJSON(ctx, c.HTTPClient, http.MethodGet, "/v1/tools/"+bundle.ToolsHash, nil, &toolsCheck); err != nil {
			return PrepareRunResponse{}, fmt.Errorf("tools確認失敗 (%s): %w", c.Node.Name, err)
		}
		if !toolsCheck.Exists {
			if err := c.uploadRaw(ctx, "/v1/tools/"+bundle.ToolsHash, bundle.ToolsTarGz); err != nil {
				return PrepareRunResponse{}, fmt.Errorf("tools転送失敗 (%s): %w", c.Node.Name, err)
			}
		}
	}

	// 3. project キャッシュ確認・差分転送（Tuning 等で固定プロジェクトがある場合）
	if bundle.ProjectHash != "" && len(bundle.ProjectTarGz) > 0 {
		var projCheck ToolsCheckResponse
		if err := c.doJSON(ctx, c.HTTPClient, http.MethodGet, "/v1/projects/"+bundle.ProjectHash, nil, &projCheck); err != nil {
			return PrepareRunResponse{}, fmt.Errorf("project確認失敗 (%s): %w", c.Node.Name, err)
		}
		if !projCheck.Exists {
			if err := c.uploadRaw(ctx, "/v1/projects/"+bundle.ProjectHash, bundle.ProjectTarGz); err != nil {
				return PrepareRunResponse{}, fmt.Errorf("project転送失敗 (%s): %w", c.Node.Name, err)
			}
		}
	}

	// 4. PrepareRun リクエスト
	req := PrepareRunRequest{
		TrackBuild:    bundle.TrackBuild,
		RunID:         bundle.RunID,
		ToolsHash:     bundle.ToolsHash,
		ProjectHash:   bundle.ProjectHash,
		SourceTarget:  bundle.SourceTarget,
		SourceHash:    bundle.SourceHash,
		SettingTOML:   bundle.SettingTOML,
		SettingName:   bundle.SettingName,
		InputBlobs:    bundle.InputBlobMap,
		Threads:       opts.Threads,
		TimeoutMS:     opts.TimeoutMS,
		BaseTimeoutMS: opts.BaseTimeoutMS,
		SpeedFactor:   opts.SpeedFactor,
		TimeScaling:   opts.TimeScaling,
		Env:           opts.Env,
	}
	var resp PrepareRunResponse
	if err := c.doJSON(ctx, c.LongClient, http.MethodPost, "/v1/runs/"+bundle.RunID+"/prepare", req, &resp); err != nil {
		return PrepareRunResponse{}, fmt.Errorf("ワークスペース準備失敗 (%s): %w", c.Node.Name, err)
	}
	if resp.EffectiveThread > 0 {
		c.resolvedThr = resp.EffectiveThread
	}
	return resp, nil
}

func (c *WorkerClient) RunChunk(ctx context.Context, runID string, req RunChunkRequest) (RunChunkResponse, error) {
	var resp RunChunkResponse
	if err := c.doJSON(ctx, c.LongClient, http.MethodPost, "/v1/runs/"+runID+"/chunks", req, &resp); err != nil {
		return RunChunkResponse{}, err
	}
	return resp, nil
}

func (c *WorkerClient) Cancel(ctx context.Context, runID string) error {
	cancelCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return c.doJSON(cancelCtx, c.HTTPClient, http.MethodPost, "/v1/runs/"+runID+"/cancel", nil, nil)
}

func (c *WorkerClient) Cleanup(ctx context.Context, runID string) error {
	cleanCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return c.doJSON(cleanCtx, c.HTTPClient, http.MethodDelete, "/v1/runs/"+runID, nil, nil)
}

func (c *WorkerClient) uploadBlob(ctx context.Context, hash, filePath string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.Node.URL+"/v1/blobs/"+hash, f)
	if err != nil {
		return err
	}
	c.applyAuth(req)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := c.LongClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return checkHTTPResponse(resp)
}

func (c *WorkerClient) uploadRaw(ctx context.Context, path string, data []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.Node.URL+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	c.applyAuth(req)
	req.Header.Set("Content-Type", "application/gzip")
	resp, err := c.LongClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return checkHTTPResponse(resp)
}

func (c *WorkerClient) doJSON(ctx context.Context, client *http.Client, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Node.URL+path, body)
	if err != nil {
		return err
	}
	c.applyAuth(req)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := checkHTTPResponse(resp); err != nil {
		return err
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return fmt.Errorf("応答JSONを解析できません: %w", err)
		}
	}
	return nil
}

func (c *WorkerClient) applyAuth(req *http.Request) {
	if c.Node.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Node.Token)
	}
}

func checkHTTPResponse(resp *http.Response) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var parsed struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil && parsed.Error != "" {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, parsed.Error)
	}
	return fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(bytes.TrimSpace(body)))
}
