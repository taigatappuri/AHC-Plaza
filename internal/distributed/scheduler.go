package distributed

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/taigatappuri/AHC-Plaza/internal/domain"
)

// RunProgress は分散実行中のリアルタイム進捗スナップショットです。
type RunProgress struct {
	TotalCases     int                     `json:"total_cases"`
	CompletedCases int                     `json:"completed_cases"`
	ScheduleMode   string                  `json:"schedule_mode"`
	TimeScaling    bool                    `json:"time_scaling"`
	Workers        []WorkerProgressSummary `json:"workers"`
	Warnings       []string                `json:"warnings,omitempty"`
}

type WorkerProgressSummary struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	IsLocal        bool    `json:"is_local"`
	Threads        int     `json:"threads"`
	SpeedFactor    float64 `json:"speed_factor"`
	TimeScale      float64 `json:"time_scale"`
	AssignedCases  int     `json:"assigned_cases"`
	CompletedCases int     `json:"completed_cases"`
	Status         string  `json:"status"` // "preparing", "running", "done", "failed", "cancelled"
	Error          string  `json:"error,omitempty"`
}

type ScheduleOptions struct {
	RunID         string
	RunDir        string
	ProjectRoot   string
	Bundle        *RunBundle
	Workers       []Worker
	BaseTimeoutMS int
	InvalidScore  float64
	ScheduleMode  string // "deterministic" or "dynamic"
	TimeScaling   bool
	CheckTools    ToolchainCheck
	PinWorkers    bool // 固定割り当てのチューニングでは、別の計算資源へケースを移さない。
	OnProgress    func(RunProgress)
}

type ScheduleResult struct {
	Status          domain.RunStatus
	Cases           []domain.CaseResult
	CompilerVersion string
	PahcerVersion   string
	Stdout          string
	Stderr          string
	Error           string
	Warnings        []string
	Progress        RunProgress
}

type seedChunk struct {
	ID        string
	StartSeed int
	EndSeed   int
}

// ComputeTimeScale は速度係数から時間制限倍率を計算します（安全のため [0.25, 4.0] にクランプ）。
func ComputeTimeScale(speedFactor float64, enabled bool) float64 {
	if !enabled || speedFactor <= 0 || math.IsNaN(speedFactor) || math.IsInf(speedFactor, 0) {
		return 1.0
	}
	scale := 1.0 / speedFactor
	if scale < 0.25 {
		scale = 0.25
	}
	if scale > 4.0 {
		scale = 4.0
	}
	return scale
}

// BuildWorkerRunOptions はワーカーごとのタイムアウトと環境変数を構築します。
func BuildWorkerRunOptions(worker Worker, baseTimeoutMS int, timeScaling bool) WorkerRunOptions {
	if baseTimeoutMS < 1 {
		baseTimeoutMS = 2000
	}
	sf := worker.SpeedFactor()
	if sf <= 0 {
		sf = 1.0
	}
	scale := ComputeTimeScale(sf, timeScaling)
	adjustedMS := int(math.Round(float64(baseTimeoutMS) * scale))
	if adjustedMS < 1 {
		adjustedMS = 1
	}
	env := []string{
		fmt.Sprintf("AHC_PLAZA_WORKER_NAME=%s", worker.Name()),
		fmt.Sprintf("AHC_PLAZA_SPEED_FACTOR=%.6f", sf),
		fmt.Sprintf("AHC_PLAZA_TIME_SCALE=%.6f", scale),
		fmt.Sprintf("AHC_PLAZA_BASE_TIME_LIMIT_MS=%d", baseTimeoutMS),
		fmt.Sprintf("AHC_PLAZA_TIME_LIMIT_MS=%d", adjustedMS),
	}
	return WorkerRunOptions{
		Threads:       worker.ConfiguredThreads(),
		TimeoutMS:     adjustedMS,
		BaseTimeoutMS: baseTimeoutMS,
		SpeedFactor:   sf,
		TimeScaling:   timeScaling,
		Env:           env,
	}
}

// PlanDeterministicRanges は参加ワーカーのID順とスループット重みに基づき、[0, totalCases) を決定的に分割します。
func PlanDeterministicRanges(workers []Worker, totalCases int) map[string][2]int {
	result := make(map[string][2]int, len(workers))
	if len(workers) == 0 || totalCases <= 0 {
		return result
	}
	sorted := append([]Worker(nil), workers...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID() < sorted[j].ID() })

	weights := make([]float64, len(sorted))
	totalWeight := 0.0
	for i, w := range sorted {
		thr := float64(w.Threads())
		if thr < 1 {
			thr = 1
		}
		sf := w.SpeedFactor()
		if sf <= 0 {
			sf = 1.0
		}
		if sf < 0.1 {
			sf = 0.1
		}
		if sf > 10.0 {
			sf = 10.0
		}
		weights[i] = thr * sf
		totalWeight += weights[i]
	}

	// 最大剰余法（ハミルトン法）で全ケースを厳密・決定的に割り当て
	counts := make([]int, len(sorted))
	type rem struct {
		idx  int
		frac float64
	}
	rems := make([]rem, len(sorted))
	assigned := 0
	for i, wt := range weights {
		exact := float64(totalCases) * (wt / totalWeight)
		base := int(math.Floor(exact))
		counts[i] = base
		assigned += base
		rems[i] = rem{idx: i, frac: exact - float64(base)}
	}
	sort.Slice(rems, func(i, j int) bool {
		if rems[i].frac != rems[j].frac {
			return rems[i].frac > rems[j].frac
		}
		return rems[i].idx < rems[j].idx
	})
	for k := 0; assigned < totalCases && k < len(rems); k++ {
		counts[rems[k].idx]++
		assigned++
	}

	cursor := 0
	for i, w := range sorted {
		end := cursor + counts[i]
		if end > cursor {
			result[w.ID()] = [2]int{cursor, end}
		}
		cursor = end
	}
	return result
}

func splitRangeIntoChunks(start, end, chunkSize int, prefix string) []seedChunk {
	if chunkSize < 1 {
		chunkSize = 1
	}
	chunks := make([]seedChunk, 0, (end-start+chunkSize-1)/chunkSize)
	idx := 0
	for s := start; s < end; s += chunkSize {
		e := s + chunkSize
		if e > end {
			e = end
		}
		idx++
		chunks = append(chunks, seedChunk{
			ID:        fmt.Sprintf("%s-%04d", prefix, idx),
			StartSeed: s,
			EndSeed:   e,
		})
	}
	return chunks
}

// ExecuteDistributed は複数ワーカーにテストケースを分散して実行・集約します。
func ExecuteDistributed(ctx context.Context, opts ScheduleOptions) (ScheduleResult, error) {
	if len(opts.Workers) == 0 {
		err := errors.New("実行可能な計算資源がありません")
		return ScheduleResult{Status: domain.RunFailed, Error: err.Error()}, err
	}
	if opts.Bundle == nil || len(opts.Bundle.Inputs) == 0 {
		err := errors.New("入力ケースがありません")
		return ScheduleResult{Status: domain.RunFailed, Error: err.Error()}, err
	}
	mode := opts.ScheduleMode
	if mode != ScheduleModeDynamic {
		mode = ScheduleModeDeterministic
	}

	totalCases := len(opts.Bundle.Inputs)
	sortedWorkers := append([]Worker(nil), opts.Workers...)
	sort.Slice(sortedWorkers, func(i, j int) bool { return sortedWorkers[i].ID() < sortedWorkers[j].ID() })

	// 親機の出力展開先（workspace/tools/{out,err}）を先に用意
	workspaceDir := filepath.Join(opts.RunDir, "workspace")
	for _, sub := range []string{"in", "out", "err"} {
		if err := os.MkdirAll(filepath.Join(workspaceDir, "tools", sub), 0o755); err != nil {
			return ScheduleResult{Status: domain.RunFailed, Error: err.Error()}, err
		}
	}

	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	var progressMu sync.Mutex
	workerProgress := make(map[string]*WorkerProgressSummary, len(sortedWorkers))
	workerOrder := make([]string, 0, len(sortedWorkers))
	var warnings []string

	for _, w := range sortedWorkers {
		sf := w.SpeedFactor()
		if sf <= 0 {
			sf = 1.0
		}
		workerOrder = append(workerOrder, w.ID())
		workerProgress[w.ID()] = &WorkerProgressSummary{
			ID:          w.ID(),
			Name:        w.Name(),
			IsLocal:     w.IsLocal(),
			Threads:     w.Threads(),
			SpeedFactor: sf,
			TimeScale:   ComputeTimeScale(sf, opts.TimeScaling),
			Status:      "preparing",
		}
	}

	var notifyMu sync.Mutex
	emitProgress := func() RunProgress {
		notifyMu.Lock()
		defer notifyMu.Unlock()
		progressMu.Lock()
		ws := make([]WorkerProgressSummary, 0, len(workerOrder))
		completed := 0
		for _, id := range workerOrder {
			ws = append(ws, *workerProgress[id])
			completed += workerProgress[id].CompletedCases
		}
		snap := RunProgress{
			TotalCases:     totalCases,
			CompletedCases: completed,
			ScheduleMode:   mode,
			TimeScaling:    opts.TimeScaling,
			Workers:        ws,
			Warnings:       append([]string(nil), warnings...),
		}
		progressMu.Unlock()
		if opts.OnProgress != nil {
			opts.OnProgress(snap)
		}
		return snap
	}
	emitProgress()

	// 1. 全ワーカーを並列 Prepare
	type preparedWorker struct {
		worker Worker
		opts   WorkerRunOptions
		resp   PrepareRunResponse
	}
	var prepWG sync.WaitGroup
	var prepMu sync.Mutex
	prepared := make([]preparedWorker, 0, len(sortedWorkers))

	for _, w := range sortedWorkers {
		prepWG.Add(1)
		go func(w Worker) {
			defer prepWG.Done()
			wOpts := BuildWorkerRunOptions(w, opts.BaseTimeoutMS, opts.TimeScaling)
			resp, err := w.Prepare(runCtx, opts.Bundle, wOpts)
			if err == nil && !resp.Ready {
				err = errors.New("ワーカーの準備が完了していません")
			}
			if err != nil {
				progressMu.Lock()
				workerProgress[w.ID()].Status = "failed"
				workerProgress[w.ID()].Error = err.Error()
				if ctx.Err() != nil {
					workerProgress[w.ID()].Status = "cancelled"
				} else {
					warnings = append(warnings, fmt.Sprintf("%s の準備に失敗したため除外しました: %v", w.Name(), err))
				}
				progressMu.Unlock()
				return
			}
			if resp.EffectiveThread > 0 {
				wOpts.Threads = resp.EffectiveThread
			}
			prepMu.Lock()
			prepared = append(prepared, preparedWorker{worker: w, opts: wOpts, resp: resp})
			prepMu.Unlock()

			progressMu.Lock()
			if resp.EffectiveThread > 0 {
				workerProgress[w.ID()].Threads = resp.EffectiveThread
			}
			workerProgress[w.ID()].Status = "running"
			progressMu.Unlock()
		}(w)
	}
	prepWG.Wait()

	if len(prepared) == 0 {
		snap := emitProgress()
		if err := ctx.Err(); err != nil {
			return ScheduleResult{Status: domain.RunCancelled, Error: err.Error(), Progress: snap}, err
		}
		err := fmt.Errorf("%w: 準備に成功した計算資源がありません: %s", ErrWorkerUnavailable, strings.Join(snap.Warnings, "; "))
		return ScheduleResult{
			Status:   domain.RunFailed,
			Error:    err.Error(),
			Warnings: snap.Warnings,
			Progress: snap,
		}, err
	}

	sort.Slice(prepared, func(i, j int) bool { return prepared[i].worker.ID() < prepared[j].worker.ID() })
	onEachWorker := func(action func(Worker, context.Context)) {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var wg sync.WaitGroup
		for _, pw := range prepared {
			wg.Go(func() { action(pw.worker, cleanCtx) })
		}
		wg.Wait()
	}
	defer onEachWorker(func(w Worker, ctx context.Context) { _ = w.Cleanup(ctx, opts.RunID) })

	if opts.PinWorkers && len(prepared) != len(sortedWorkers) {
		snap := emitProgress()
		if err := ctx.Err(); err != nil {
			return ScheduleResult{Status: domain.RunCancelled, Error: err.Error(), Progress: snap}, err
		}
		err := fmt.Errorf("%w: 固定した計算資源を準備できません: %s", ErrWorkerUnavailable, strings.Join(snap.Warnings, " / "))
		return ScheduleResult{Status: domain.RunFailed, Error: err.Error(), Warnings: snap.Warnings, Progress: snap}, err
	}

	if opts.CheckTools != nil {
		tools := make(map[string]WorkerToolchain, len(prepared))
		for _, pw := range prepared {
			if !pw.worker.IsLocal() {
				tools[pw.worker.ID()] = WorkerToolchain{
					Compiler: pw.resp.CompilerVersion, Pahcer: pw.resp.PahcerVersion,
					BuildDigest: pw.resp.BuildDigest, Threads: pw.opts.Threads,
				}
			}
		}
		if err := opts.CheckTools(tools); err != nil {
			err = fmt.Errorf("%w: %w", ErrWorkerUnavailable, err)
			snap := emitProgress()
			return ScheduleResult{Status: domain.RunFailed, Error: err.Error(), Warnings: snap.Warnings, Progress: snap}, err
		}
	}

	// 2. チャンク計画
	activeWorkers := make([]Worker, len(prepared))
	for i, pw := range prepared {
		activeWorkers[i] = pw.worker
	}

	var queueMu sync.Mutex
	workerQueues := make(map[string][]seedChunk, len(prepared))
	var sharedQueue []seedChunk

	if mode == ScheduleModeDeterministic {
		ranges := PlanDeterministicRanges(activeWorkers, totalCases)
		for _, pw := range prepared {
			r, ok := ranges[pw.worker.ID()]
			if !ok || r[1] <= r[0] {
				continue
			}
			thr := pw.worker.Threads()
			if thr < 1 {
				thr = 1
			}
			chunkSize := min(thr, 8) * 2
			chunks := splitRangeIntoChunks(r[0], r[1], chunkSize, sanitizeChunkPrefix(pw.worker.ID()))
			workerQueues[pw.worker.ID()] = chunks
			progressMu.Lock()
			workerProgress[pw.worker.ID()].AssignedCases = r[1] - r[0]
			progressMu.Unlock()
		}
	} else {
		chunkSize := totalCases / (len(prepared) * 4)
		if chunkSize < 1 {
			chunkSize = 1
		}
		if chunkSize > 12 {
			chunkSize = 12
		}
		sharedQueue = splitRangeIntoChunks(0, totalCases, chunkSize, "dyn")
	}

	// フォールバックキュー（脱落したワーカーの未完了チャンクを他ワーカーが引き継ぐ）
	var fallbackQueue []seedChunk

	popChunk := func(workerID string) (seedChunk, bool) {
		queueMu.Lock()
		defer queueMu.Unlock()
		if runCtx.Err() != nil {
			return seedChunk{}, false
		}
		if len(workerQueues[workerID]) > 0 {
			ch := workerQueues[workerID][0]
			workerQueues[workerID] = workerQueues[workerID][1:]
			return ch, true
		}
		if len(sharedQueue) > 0 {
			ch := sharedQueue[0]
			sharedQueue = sharedQueue[1:]
			progressMu.Lock()
			workerProgress[workerID].AssignedCases += ch.EndSeed - ch.StartSeed
			progressMu.Unlock()
			return ch, true
		}
		if len(fallbackQueue) > 0 {
			ch := fallbackQueue[0]
			fallbackQueue = fallbackQueue[1:]
			progressMu.Lock()
			workerProgress[workerID].AssignedCases += ch.EndSeed - ch.StartSeed
			progressMu.Unlock()
			return ch, true
		}
		return seedChunk{}, false
	}

	// 3. 実行ループ（フェイルオーバー再試行あり）
	var resultMu sync.Mutex
	resultsBySeed := make(map[uint64]domain.CaseResult, totalCases)
	var stdoutBuf, stderrBuf strings.Builder
	var pinnedWorkerErr error
	var compileErrMsg string
	var fatalErrMsg string

	// コンテキストキャンセル時に全ワーカーへキャンセル通知
	cancelDone := make(chan struct{})
	cancelSent := make(chan struct{})
	go func() {
		defer close(cancelSent)
		select {
		case <-runCtx.Done():
		case <-cancelDone:
		}
		if runCtx.Err() != nil {
			onEachWorker(func(w Worker, ctx context.Context) { _ = w.Cancel(ctx, opts.RunID) })
		}
	}()
	defer func() { close(cancelDone); <-cancelSent }()

	// フェイルオーバーで他ワーカーが拾えるよう、ワーカー脱落時に残チャンクを fallbackQueue に移し、
	// 全ワーカー終了後にまだ未処理チャンクが残っていれば生存ワーカーで追加消化するラウンド方式で安全・デッドロックレスに実装。
	compiledByWorker := make(map[string]bool, len(prepared))
	deadWorkers := make(map[string]bool, len(prepared))
	var retrySeq int

	for {
		var wg sync.WaitGroup
		for _, pw := range prepared {
			queueMu.Lock()
			isDead := deadWorkers[pw.worker.ID()]
			queueMu.Unlock()
			if isDead {
				continue
			}
			wg.Add(1)
			go func(pw preparedWorker) {
				defer wg.Done()
				wid := pw.worker.ID()
				for {
					ch, ok := popChunk(wid)
					if !ok {
						return
					}
					queueMu.Lock()
					noCompile := compiledByWorker[wid]
					queueMu.Unlock()

					resp, err := pw.worker.RunChunk(runCtx, opts.RunID, RunChunkRequest{
						ChunkID:   ch.ID,
						StartSeed: ch.StartSeed,
						EndSeed:   ch.EndSeed,
						NoCompile: noCompile,
						Threads:   pw.opts.Threads,
						TimeoutMS: pw.opts.TimeoutMS,
					})
					if err == nil && resp.Status == "succeeded" {
						err = acceptChunkResult(ch, resp, filepath.Join(workspaceDir, "tools"))
					}
					if err == nil && resp.Status == "cancelled" && runCtx.Err() == nil {
						err = errors.New("ワーカー側でチャンクの実行が中断されました")
					}
					if err != nil {
						if runCtx.Err() != nil {
							progressMu.Lock()
							workerProgress[wid].Status = "cancelled"
							progressMu.Unlock()
							return
						}
						if opts.PinWorkers {
							failure := fmt.Errorf("%w: %s で固定割り当てのケースを実行できません: %v", ErrWorkerUnavailable, pw.worker.Name(), err)
							resultMu.Lock()
							if pinnedWorkerErr == nil {
								pinnedWorkerErr = failure
							}
							resultMu.Unlock()
							progressMu.Lock()
							workerProgress[wid].Status = "failed"
							workerProgress[wid].Error = err.Error()
							warnings = append(warnings, failure.Error())
							progressMu.Unlock()
							runCancel()
							return
						}
						// 通信障害・ワーカークラッシュ → 脱落扱いにして残チャンクをフェイルオーバーキューへ
						queueMu.Lock()
						deadWorkers[wid] = true
						retrySeq++
						ch.ID = fmt.Sprintf("retry-%04d", retrySeq)
						fallbackQueue = append(fallbackQueue, ch)
						if rem := workerQueues[wid]; len(rem) > 0 {
							for _, rch := range rem {
								retrySeq++
								rch.ID = fmt.Sprintf("retry-%04d", retrySeq)
								fallbackQueue = append(fallbackQueue, rch)
							}
							delete(workerQueues, wid)
						}
						queueMu.Unlock()

						progressMu.Lock()
						workerProgress[wid].Status = "failed"
						workerProgress[wid].Error = err.Error()
						workerProgress[wid].AssignedCases = workerProgress[wid].CompletedCases
						warnings = append(warnings, fmt.Sprintf("%s で障害発生のため未完了ケースを再割り当てします: %v", pw.worker.Name(), err))
						progressMu.Unlock()
						emitProgress()
						return
					}

					// ログ集約
					resultMu.Lock()
					if resp.Stdout != "" {
						fmt.Fprintf(&stdoutBuf, "=== [%s] chunk %s [%d..%d) ===\n%s\n", pw.worker.Name(), ch.ID, ch.StartSeed, ch.EndSeed, resp.Stdout)
					}
					if resp.Stderr != "" {
						fmt.Fprintf(&stderrBuf, "=== [%s] chunk %s [%d..%d) ===\n%s\n", pw.worker.Name(), ch.ID, ch.StartSeed, ch.EndSeed, resp.Stderr)
					}
					resultMu.Unlock()

					if resp.Status == "compile_failed" {
						resultMu.Lock()
						if compileErrMsg == "" {
							compileErrMsg = fmt.Sprintf("コンパイル失敗 (%s): %s", pw.worker.Name(), resp.Error)
						}
						resultMu.Unlock()
						progressMu.Lock()
						workerProgress[wid].Status = "failed"
						workerProgress[wid].Error = resp.Error
						progressMu.Unlock()
						runCancel()
						return
					}
					if resp.Status == "cancelled" {
						progressMu.Lock()
						workerProgress[wid].Status = "cancelled"
						progressMu.Unlock()
						return
					}
					if resp.Status != "succeeded" {
						resultMu.Lock()
						if fatalErrMsg == "" {
							fatalErrMsg = fmt.Sprintf("チャンク実行失敗 (%s): %s", pw.worker.Name(), resp.Error)
						}
						resultMu.Unlock()
						progressMu.Lock()
						workerProgress[wid].Status = "failed"
						workerProgress[wid].Error = resp.Error
						progressMu.Unlock()
						runCancel()
						return
					}

					queueMu.Lock()
					compiledByWorker[wid] = true
					queueMu.Unlock()

					// ケース結果を集約
					resultMu.Lock()
					for _, outcome := range resp.Cases {
						inputCase := opts.Bundle.Inputs[outcome.Seed]
						caseNumber := fmt.Sprintf("%04d", outcome.Seed)
						score := outcome.Score
						if outcome.Status != "succeeded" {
							score = opts.InvalidScore
						}
						outPath := filepath.Join(workspaceDir, "tools", "out", caseNumber+".txt")
						errPath := filepath.Join(workspaceDir, "tools", "err", caseNumber+".txt")
						resultsBySeed[outcome.Seed] = domain.CaseResult{
							RunID:         opts.RunID,
							InputCaseID:   inputCase.ID,
							Seed:          outcome.Seed,
							InputPath:     relToSlash(opts.ProjectRoot, inputCase.Path),
							Score:         score,
							ExecutionTime: time.Duration(outcome.ExecutionTimeNs),
							Status:        outcome.Status,
							StdoutPath:    relToSlash(opts.ProjectRoot, outPath),
							StderrPath:    relToSlash(opts.ProjectRoot, errPath),
							OutputPath:    relToSlash(opts.ProjectRoot, outPath),
							ErrorMessage:  outcome.ErrorMessage,
							WorkerName:    pw.worker.Name(),
							WorkerID:      wid,
						}
					}
					resultMu.Unlock()

					progressMu.Lock()
					workerProgress[wid].CompletedCases += len(resp.Cases)
					progressMu.Unlock()
					emitProgress()
				}
			}(pw)
		}
		wg.Wait()

		if runCtx.Err() != nil {
			break
		}
		queueMu.Lock()
		hasRemaining := len(fallbackQueue) > 0 || len(sharedQueue) > 0
		alive := 0
		for _, pw := range prepared {
			if !deadWorkers[pw.worker.ID()] {
				alive++
			}
		}
		queueMu.Unlock()
		if !hasRemaining || alive == 0 {
			break
		}
	}

	// 最終ステータス集計
	resultMu.Lock()
	ordered := make([]domain.CaseResult, 0, len(resultsBySeed))
	for seed := 0; seed < totalCases; seed++ {
		if r, ok := resultsBySeed[uint64(seed)]; ok {
			ordered = append(ordered, r)
		}
	}
	completedCount := len(ordered)
	stdoutStr := stdoutBuf.String()
	stderrStr := stderrBuf.String()
	cErr := compileErrMsg
	fErr := fatalErrMsg
	resultMu.Unlock()

	progressMu.Lock()
	for _, pw := range prepared {
		ws := workerProgress[pw.worker.ID()]
		if ws.Status == "running" {
			if runCtx.Err() != nil && ws.CompletedCases < ws.AssignedCases {
				ws.Status = "cancelled"
			} else {
				ws.Status = "done"
			}
		}
	}
	progressMu.Unlock()
	finalSnap := emitProgress()

	var status domain.RunStatus
	var errText string
	var retErr error

	switch {
	case pinnedWorkerErr != nil:
		status = domain.RunFailed
		errText = pinnedWorkerErr.Error()
		retErr = pinnedWorkerErr
	case cErr != "":
		status = domain.RunFailed
		errText = cErr
		retErr = errors.New(cErr)
	case fErr != "":
		status = domain.RunFailed
		errText = fErr
		retErr = errors.New(fErr)
	case ctx.Err() != nil:
		status = domain.RunCancelled
		errText = ctx.Err().Error()
		retErr = ctx.Err()
	case completedCount < totalCases:
		status = domain.RunFailed
		retErr = fmt.Errorf("%w: 全ケースを完了できませんでした (%d/%d): %s", ErrWorkerUnavailable, completedCount, totalCases, strings.Join(finalSnap.Warnings, "; "))
		errText = retErr.Error()
	default:
		status = domain.RunSucceeded
	}

	return ScheduleResult{
		Status:          status,
		Cases:           ordered,
		CompilerVersion: prepared[0].resp.CompilerVersion,
		PahcerVersion:   prepared[0].resp.PahcerVersion,
		Stdout:          stdoutStr,
		Stderr:          stderrStr,
		Error:           errText,
		Warnings:        finalSnap.Warnings,
		Progress:        finalSnap,
	}, retErr
}

func sanitizeChunkPrefix(id string) string {
	s := nonSlugPattern.ReplaceAllString(id, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return "w"
	}
	if len(s) > 16 {
		s = s[:16]
	}
	return s
}

func relToSlash(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}
