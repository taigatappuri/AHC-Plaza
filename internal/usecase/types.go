package usecase

import (
	"time"

	"github.com/taigatappuri/AHC-Plaza/internal/distributed"
	"github.com/taigatappuri/AHC-Plaza/internal/domain"
)

// RunRequest はCLI/APIから受け取ったRun実行条件です。
type RunRequest struct {
	CheckTools          distributed.ToolchainCheck    `json:"-"`
	Prepared            *PreparedRun                  `json:"-"`
	TuningStudy         string                        `json:"-"`
	RunID               string                        `json:"-"`
	ConfigPath          string                        `json:"-"`
	WorkersConfigPath   string                        `json:"-"`
	OnProgress          func(distributed.RunProgress) `json:"-"`
	Solver              string                        `json:"solver"`
	InputDir            string                        `json:"input_dir"`
	Threads             int                           `json:"threads"`
	TimeoutMilliseconds int                           `json:"timeout_ms"`
	Comment             string                        `json:"comment"`
	PahcerBinary        string                        `json:"pahcer"`
	SettingFile         string                        `json:"setting_file"`
	Distributed         bool                          `json:"distributed"`
	IncludeLocal        *bool                         `json:"include_local,omitempty"`
	WorkerIDsFixed      bool                          `json:"-"` // 固定済みの空リストはローカルのみに割り当てる。
	WorkerSettings      distributed.WorkerSettings    `json:"-"`
	WorkerIDs           []string                      `json:"worker_ids,omitempty"`
	ScheduleMode        string                        `json:"schedule_mode,omitempty"`
	TimeScaling         *bool                         `json:"time_scaling,omitempty"`
}

// RunSummary はRun完了後にCLI/APIへ返す要約です。
type RunSummary struct {
	RunID          string           `json:"run_id"`
	RunNumber      int              `json:"run_number"`
	Status         domain.RunStatus `json:"status"`
	CreatedAt      time.Time        `json:"created_at"`
	StartedAt      time.Time        `json:"started_at"`
	FinishedAt     *time.Time       `json:"finished_at,omitempty"`
	InputCaseCount int              `json:"input_case_count"`
	SourceSnapshot string           `json:"source_snapshot"`
	ExitCode       int              `json:"exit_code"`
	Error          string           `json:"error,omitempty"`
	Warnings       []string         `json:"warnings,omitempty"`
}
