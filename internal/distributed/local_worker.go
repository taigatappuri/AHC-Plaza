package distributed

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/taigatappuri/AHC-Plaza/internal/pahcer"
	"github.com/taigatappuri/AHC-Plaza/internal/process"
)

// LocalWorker は親機自身を Worker インターフェースとして実行します。
type LocalWorker struct {
	workspaceDir string
	settingOrig  string
	pahcerBinary string
	caseRunner   string
	threads      int
	timeoutMS    int
	env          []string
	speedFactor  float64

	mu           sync.Mutex
	activeCancel context.CancelFunc
	cancelled    bool
}

func NewLocalWorker(runDir, pahcerBinary, caseRunner string, threads int) *LocalWorker {
	if pahcerBinary == "" {
		pahcerBinary = "pahcer"
	}
	if threads <= 0 {
		threads = runtime.NumCPU()
		if threads < 1 {
			threads = 1
		}
	}
	return &LocalWorker{
		workspaceDir: filepath.Join(runDir, "workspace"),
		pahcerBinary: pahcerBinary,
		caseRunner:   caseRunner,
		threads:      threads,
		speedFactor:  1.0,
	}
}

func (l *LocalWorker) ID() string           { return "local" }
func (l *LocalWorker) Name() string         { return "local" }
func (l *LocalWorker) IsLocal() bool        { return true }
func (l *LocalWorker) ConfiguredThreads() int { return l.threads }
func (l *LocalWorker) Threads() int         { return l.threads }
func (l *LocalWorker) SpeedFactor() float64 { return l.speedFactor }

func (l *LocalWorker) Prepare(ctx context.Context, bundle *RunBundle, opts WorkerRunOptions) (PrepareRunResponse, error) {
	if opts.Threads > 0 {
		l.threads = opts.Threads
	}
	l.timeoutMS = opts.TimeoutMS
	if l.timeoutMS <= 0 {
		l.timeoutMS = 2000
	}
	l.env = append([]string(nil), opts.Env...)

	if err := os.MkdirAll(l.workspaceDir, 0o755); err != nil {
		return PrepareRunResponse{}, err
	}
	if bundle.ProjectDir != "" {
		if err := copyTreeLinkOrCopy(bundle.ProjectDir, l.workspaceDir); err != nil {
			return PrepareRunResponse{}, fmt.Errorf("固定プロジェクトを展開できません: %w", err)
		}
	}
	if bundle.ToolsDir != "" {
		if info, err := os.Stat(bundle.ToolsDir); err == nil && info.IsDir() {
			if err := copyTreeLinkOrCopy(bundle.ToolsDir, filepath.Join(l.workspaceDir, "tools")); err != nil {
				return PrepareRunResponse{}, fmt.Errorf("toolsを展開できません: %w", err)
			}
		}
	}
	for _, sub := range []string{"in", "out", "err"} {
		if err := os.MkdirAll(filepath.Join(l.workspaceDir, "tools", sub), 0o755); err != nil {
			return PrepareRunResponse{}, err
		}
	}
	target := bundle.SourceTarget
	if target == "" {
		target = "main.cpp"
	}
	if err := copyFileMode(bundle.SourcePath, filepath.Join(l.workspaceDir, filepath.FromSlash(target)), 0o644); err != nil {
		return PrepareRunResponse{}, fmt.Errorf("ソースファイルをコピーできません: %w", err)
	}
	for idx, inputCase := range bundle.Inputs {
		dst := filepath.Join(l.workspaceDir, "tools", "in", fmt.Sprintf("%04d.txt", idx))
		if err := copyFileMode(inputCase.Path, dst, 0o644); err != nil {
			return PrepareRunResponse{}, fmt.Errorf("入力ケースを配置できません (%s): %w", inputCase.ID, err)
		}
	}
	l.settingOrig = filepath.Join(l.workspaceDir, bundle.SettingName+".orig")
	if err := os.WriteFile(l.settingOrig, []byte(bundle.SettingTOML), 0o644); err != nil {
		return PrepareRunResponse{}, err
	}

	gxxVer, _ := probeCommandVersion("g++", "--version")
	pahcerVer, _ := probeCommandVersion(l.pahcerBinary, "--version")
	return PrepareRunResponse{
		Ready:           true,
		EffectiveThread: l.threads,
		CompilerVersion: gxxVer,
		PahcerVersion:   pahcerVer,
	}, nil
}

func (l *LocalWorker) RunChunk(ctx context.Context, runID string, req RunChunkRequest) (RunChunkResponse, error) {
	l.mu.Lock()
	if l.cancelled {
		l.mu.Unlock()
		return RunChunkResponse{ChunkID: req.ChunkID, Status: "cancelled"}, nil
	}
	chunkCtx, cancel := context.WithCancel(ctx)
	l.activeCancel = cancel
	l.mu.Unlock()

	defer func() {
		cancel()
		l.mu.Lock()
		l.activeCancel = nil
		l.mu.Unlock()
	}()

	threads := req.Threads
	if threads <= 0 {
		threads = l.threads
	}
	timeoutMS := req.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = l.timeoutMS
	}
	outDirRel := "pahcer_chunk_" + req.ChunkID
	settingFileName := "pahcer_chunk_" + req.ChunkID + ".toml"
	settingPath := filepath.Join(l.workspaceDir, settingFileName)
	if err := pahcer.RewriteSettingFile(l.settingOrig, settingPath, req.StartSeed, req.EndSeed, outDirRel, pahcer.WorkspaceOptions{
		Threads:                 threads,
		CaseTimeoutMilliseconds: timeoutMS,
		CaseRunner:              l.caseRunner,
		Env:                     l.env,
	}); err != nil {
		return RunChunkResponse{}, err
	}

	stdoutPath := filepath.Join(l.workspaceDir, "chunk_"+req.ChunkID+"_stdout.log")
	stderrPath := filepath.Join(l.workspaceDir, "chunk_"+req.ChunkID+"_stderr.log")
	runner := pahcer.NewRunner(l.pahcerBinary)
	procRes, runErr := runner.Run(chunkCtx, pahcer.Request{
		WorkingDir:  l.workspaceDir,
		SettingFile: settingFileName,
		StdoutPath:  stdoutPath,
		StderrPath:  stderrPath,
		Timeout:     0,
		NoCompile:   req.NoCompile,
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
		return resp, nil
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

	resultFile, parseErr := pahcer.LoadLatestResultFromDir(filepath.Join(l.workspaceDir, outDirRel))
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
		return resp, nil
	}

	waSeeds := make(map[uint64]bool, len(resultFile.WrongAnswerSeeds))
	for _, seed := range resultFile.WrongAnswerSeeds {
		waSeeds[seed] = true
	}
	resp.Cases = make([]CaseOutcome, 0, len(resultFile.Cases))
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
	}
	// ローカルワーカーの out/err はすでに runDir/workspace/tools/{out,err} にあるため再アーカイブ不要
	_ = base64.StdEncoding
	return resp, nil
}

func (l *LocalWorker) Cancel(ctx context.Context, runID string) error {
	l.mu.Lock()
	l.cancelled = true
	fn := l.activeCancel
	l.mu.Unlock()
	if fn != nil {
		fn()
	}
	return nil
}

func (l *LocalWorker) Cleanup(ctx context.Context, runID string) error {
	// ローカルの workspace/tools/{in,out,err} はビジュアライザ・履歴表示のため保持
	return nil
}
