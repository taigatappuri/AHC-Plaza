package usecase

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/taigatappuri/AHC-Plaza/internal/cases"
	"github.com/taigatappuri/AHC-Plaza/internal/config"
	"github.com/taigatappuri/AHC-Plaza/internal/distributed"
	"github.com/taigatappuri/AHC-Plaza/internal/domain"
	"github.com/taigatappuri/AHC-Plaza/internal/pahcer"
	"github.com/taigatappuri/AHC-Plaza/internal/store"
)

func executeDistributedRun(
	ctx context.Context,
	request RunRequest,
	cfg config.Config,
	database *store.SQLiteStore,
	runID, runDir, solverPath, inputDir, toolsDir, settingFile, projectDir, sourceTarget, caseRunner string,
	source domain.SourceSnapshot,
	inputCases []domain.InputCase,
) (RunSummary, error) {
	wCfg, err := distributed.LoadWorkersConfig(request.WorkersConfigPath)
	if err != nil {
		return RunSummary{}, err
	}
	includeLocal := wCfg.Settings.IncludeLocal
	if request.IncludeLocal != nil {
		includeLocal = *request.IncludeLocal
	}
	scheduleMode := request.ScheduleMode
	if scheduleMode == "" {
		scheduleMode = wCfg.Settings.DefaultScheduleMode
	}
	if scheduleMode != distributed.ScheduleModeDynamic && scheduleMode != distributed.ScheduleModeDeterministic {
		return RunSummary{}, fmt.Errorf("未対応のスケジュール方式です: %q", scheduleMode)
	}
	timeScaling := wCfg.Settings.TimeScaling
	if request.TimeScaling != nil {
		timeScaling = *request.TimeScaling
	}

	selectedNodes, err := wCfg.SelectedWorkers(request.WorkerIDs, !request.WorkerIDsFixed)
	if err != nil {
		return RunSummary{}, err
	}
	if request.WorkerSettings != nil {
		// 確認したものと同じ登録情報でクライアントを作り、試行の途中で接続先が変わるのを防ぐ。
		if err := request.WorkerSettings.Verify(wCfg.SnapshotWorkerSettings(selectedNodes)); err != nil {
			return RunSummary{}, err
		}
	}
	workers := make([]distributed.Worker, 0, len(selectedNodes)+1)
	if includeLocal {
		localThreads := request.Threads
		if localThreads <= 0 {
			localThreads = wCfg.Settings.LocalThreads
		}
		workers = append(workers, distributed.NewLocalWorker(runDir, request.PahcerBinary, caseRunner, localThreads))
	}
	for _, node := range selectedNodes {
		sf := node.EffectiveSpeedFactor(wCfg.Settings.LocalBenchmarkScore)
		workers = append(workers, distributed.NewWorkerClient(node, sf))
	}
	if len(workers) == 0 {
		return RunSummary{}, errors.New("分散実行に参加する計算資源がありません（計算資源を有効化するかローカル参加を有効にしてください）")
	}

	// Run 資材バンドルを構築
	settingBytes, err := os.ReadFile(settingFile)
	if err != nil {
		return RunSummary{}, fmt.Errorf("pahcer設定ファイルを読み込めません: %w", err)
	}
	inputBlobMap := make(map[string]string, len(inputCases))
	stagedInputs := inputCases
	if request.Prepared == nil {
		stagedInputs, err = pahcer.StageInputCases(filepath.Join(runDir, "inputs"), inputCases)
		if err != nil {
			return RunSummary{}, err
		}
	}
	blobPathBySHA := map[string]string{source.SHA256: source.SnapshotPath}
	for idx, ic := range stagedInputs {
		inputBlobMap[fmt.Sprintf("%04d.txt", idx)] = ic.SHA256
		blobPathBySHA[ic.SHA256] = ic.Path
	}

	var toolsTar []byte
	var toolsHash string
	hasRemote := false
	for _, w := range workers {
		if !w.IsLocal() {
			hasRemote = true
			break
		}
	}
	if hasRemote && toolsDir != "" {
		if info, statErr := os.Stat(toolsDir); statErr == nil && info.IsDir() {
			toolsTar, toolsHash, err = distributed.ArchiveDirectory(toolsDir, map[string]bool{
				"target": true,
				"in":     true,
				"out":    true,
				"err":    true,
				".git":   true,
			})
			if err != nil {
				return RunSummary{}, fmt.Errorf("toolsディレクトリをアーカイブできません: %w", err)
			}
		}
	}
	var projectTar []byte
	var projectHash string
	if hasRemote && projectDir != "" {
		if info, statErr := os.Stat(projectDir); statErr == nil && info.IsDir() {
			projectTar, projectHash, err = distributed.ArchiveDirectory(projectDir, map[string]bool{
				".git":      true,
				"ahc-plaza": true,
				"pahcer":    true,
				"target":    true,
			})
			if err != nil {
				return RunSummary{}, fmt.Errorf("プロジェクト資材をアーカイブできません: %w", err)
			}
		}
	}

	if sourceTarget == "" {
		sourceTarget = "main.cpp"
	}
	bundle := &distributed.RunBundle{
		TrackBuild:    request.CheckTools != nil,
		RunID:         runID,
		SourceTarget:  sourceTarget,
		SourcePath:    source.SnapshotPath,
		SourceHash:    source.SHA256,
		SettingTOML:   string(settingBytes),
		SettingName:   filepath.Base(settingFile),
		ToolsDir:      toolsDir,
		ToolsTarGz:    toolsTar,
		ToolsHash:     toolsHash,
		ProjectDir:    projectDir,
		ProjectTarGz:  projectTar,
		ProjectHash:   projectHash,
		Inputs:        stagedInputs,
		InputBlobMap:  inputBlobMap,
		BlobPathBySHA: blobPathBySHA,
	}

	createdAt := time.Now().UTC()
	run := domain.Run{
		ID:                  runID,
		TuningStudy:         request.TuningStudy,
		Problem:             cfg.File.Project.Problem,
		Objective:           cfg.File.Project.Objective,
		SolverPath:          relativePath(cfg.ProjectRoot, solverPath),
		InputDir:            relativePath(cfg.ProjectRoot, inputDir),
		InputCasesHash:      cases.HashList(inputCases),
		SourcePath:          relativePath(cfg.ProjectRoot, source.SnapshotPath),
		SourceHash:          source.SHA256,
		ConfigHash:          fileHash(cfg.FilePath),
		PahcerVersion:       "unknown",
		CompilerVersion:     "unknown",
		Threads:             request.Threads,
		TimeoutMilliseconds: request.TimeoutMilliseconds,
		Status:              domain.RunQueued,
		Comment:             request.Comment,
		CreatedAt:           createdAt,
		StartedAt:           createdAt,
	}
	if request.Prepared != nil {
		run.ConfigHash = request.Prepared.ConfigHash
		run.CompilerVersion = request.Prepared.CompilerVersion
		run.PahcerVersion = request.Prepared.PahcerVersion
	}
	if err := database.SaveRun(ctx, run); err != nil {
		return RunSummary{}, err
	}
	persistedRun, err := database.GetRun(ctx, runID)
	if err != nil {
		return RunSummary{}, err
	}
	run.RunNumber = persistedRun.RunNumber
	if err := database.SaveInputCases(ctx, runID, inputCases); err != nil {
		return RunSummary{}, err
	}
	startedAt := time.Now().UTC()
	if err := database.UpdateRunStartedAt(ctx, runID, startedAt); err != nil {
		return RunSummary{}, err
	}
	run.StartedAt = startedAt
	if err := database.UpdateRunStatus(ctx, runID, domain.RunRunning, nil); err != nil {
		return RunSummary{}, err
	}

	schedResult, schedErr := distributed.ExecuteDistributed(ctx, distributed.ScheduleOptions{
		RunID:         runID,
		RunDir:        runDir,
		ProjectRoot:   cfg.ProjectRoot,
		Bundle:        bundle,
		Workers:       workers,
		BaseTimeoutMS: request.TimeoutMilliseconds,
		InvalidScore:  cfg.File.Score.InvalidScore,
		ScheduleMode:  scheduleMode,
		TimeScaling:   timeScaling,
		CheckTools:    request.CheckTools,
		PinWorkers:    request.TuningStudy != "" && scheduleMode == distributed.ScheduleModeDeterministic,
		OnProgress:    request.OnProgress,
	})
	finishedAt := time.Now().UTC()
	run.FinishedAt = &finishedAt

	logErr := errors.Join(
		os.WriteFile(filepath.Join(runDir, "logs", "stdout.log"), []byte(schedResult.Stdout), 0o644),
		os.WriteFile(filepath.Join(runDir, "logs", "stderr.log"), []byte(schedResult.Stderr), 0o644),
	)
	if logErr != nil {
		schedErr = errors.Join(schedErr, fmt.Errorf("実行ログを保存できません: %w", logErr))
		schedResult.Error = schedErr.Error()
		if schedResult.Status == domain.RunSucceeded {
			schedResult.Status = domain.RunFailed
		}
	}

	persistCtx, persistCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer persistCancel()
	if err := database.FinalizeRunWithVersions(persistCtx, runID, schedResult.Status, finishedAt, schedResult.Cases, schedResult.PahcerVersion, schedResult.CompilerVersion); err != nil {
		return RunSummary{}, err
	}

	exitCode := 0
	if schedResult.Status != domain.RunSucceeded {
		exitCode = 1
	}
	summary := RunSummary{
		RunID:          runID,
		RunNumber:      run.RunNumber,
		Status:         schedResult.Status,
		CreatedAt:      run.CreatedAt,
		StartedAt:      run.StartedAt,
		FinishedAt:     run.FinishedAt,
		InputCaseCount: len(inputCases),
		SourceSnapshot: run.SourcePath,
		ExitCode:       exitCode,
		Error:          schedResult.Error,
		Warnings:       schedResult.Warnings,
	}
	if err := writeJSON(filepath.Join(runDir, "result.json"), summary); err != nil {
		return RunSummary{}, err
	}
	if schedErr != nil {
		return summary, schedErr
	}
	return summary, nil
}
