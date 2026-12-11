package tuning

import (
	"fmt"

	"github.com/taigatappuri/AHC-Plaza/internal/distributed"
)

// resolveWorkers は既定値を具体化し、全候補で同じノードと実行方式を使うようにする。
func (r *StartRequest) resolveWorkers(resuming bool) error {
	if !r.Distributed {
		return nil
	}
	cfg, err := distributed.LoadWorkersConfig(r.WorkersConfigPath)
	if err != nil {
		return err
	}
	nodes, err := cfg.SelectedWorkers(r.WorkerIDs, true)
	if err != nil {
		return err
	}
	if r.ScheduleMode == "" {
		r.ScheduleMode = cfg.Settings.DefaultScheduleMode
	}
	if r.ScheduleMode != distributed.ScheduleModeDynamic && r.ScheduleMode != distributed.ScheduleModeDeterministic {
		return fmt.Errorf("未対応のスケジュール方式です: %q", r.ScheduleMode)
	}
	if r.IncludeLocal == nil {
		r.IncludeLocal = &cfg.Settings.IncludeLocal
	}
	if r.TimeScaling == nil {
		r.TimeScaling = &cfg.Settings.TimeScaling
	}
	// 旧版はローカルだけの分散Studyも作成できた。再開中の割り当ては空のリストに固定する。
	if len(nodes) == 0 && !(resuming && len(r.WorkerIDs) == 0 && *r.IncludeLocal) {
		return fmt.Errorf("分散チューニングに参加するリモート計算資源を有効にしてください")
	}
	r.WorkerIDs = make([]string, len(nodes))
	for i, node := range nodes {
		r.WorkerIDs[i] = node.ID
	}
	return nil
}
