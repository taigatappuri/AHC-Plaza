package tuning

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/taigatappuri/AHC-Plaza/internal/distributed"
	"github.com/taigatappuri/AHC-Plaza/internal/pahcer"
)

// 基準評価の前に環境を記録し、同じStudyの全試行でケースを実行する前に照合する。
func studyToolchainCheck(dir string, v Manifest, baseline bool) distributed.ToolchainCheck {
	if !v.Request.Distributed || len(v.Request.WorkerIDs) == 0 {
		return nil
	}
	path := filepath.Join(dir, "worker-toolchains.json")
	return func(current map[string]distributed.WorkerToolchain) error {
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) && baseline {
			for _, id := range v.Request.WorkerIDs {
				worker, ok := current[id]
				if !ok {
					return fmt.Errorf("基準評価のため計算資源 %s を起動してください", id)
				}
				// 旧ワーカーは既定のg++とpahcerのバージョンだけを報告する。
				if worker.BuildDigest == "" {
					steps, _, err := pahcer.InspectBuildTools(v.Prepared.SettingFile, v.Prepared.ProjectDir, "", false)
					if err != nil {
						return err
					}
					if len(steps) != 1 || steps[0].Program != "g++" || worker.Compiler == "" || worker.Pahcer == "" {
						return fmt.Errorf("%s のビルド環境を確認するにはワーカーを更新してください", id)
					}
				}
			}
			data, err = json.Marshal(current)
			if err != nil {
				return err
			}
			return atomicFile(path, data)
		}
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("基準評価時のワーカー環境が記録されていません。新しいStudyを作成してください")
		}
		if err != nil {
			return err
		}
		var saved map[string]distributed.WorkerToolchain
		if err := json.Unmarshal(data, &saved); err != nil {
			return err
		}
		for id, actual := range current {
			expected, ok := saved[id]
			if !ok {
				return fmt.Errorf("計算資源 %s は基準評価の記録にありません", id)
			}
			if expected.BuildDigest == "" {
				actual.BuildDigest = "" // 同じ条件で旧ワーカーを更新した場合も、保存済みの版情報を使う。
			}
			if expected.Compiler != actual.Compiler {
				return fmt.Errorf("計算資源 %s のコンパイラが変わりました（基準評価 %q、現在 %q）。元の環境を復元して再開してください", id, expected.Compiler, actual.Compiler)
			}
			if expected != actual {
				return fmt.Errorf("計算資源 %s のビルド環境またはスレッド数が基準評価と異なります。元の環境を復元して再開してください", id)
			}
		}
		return nil
	}
}
