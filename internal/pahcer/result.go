package pahcer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type ResultCase struct {
	MissingScore  bool    `json:"-"`
	Seed          uint64  `json:"seed"`
	Score         float64 `json:"score"`
	ExecutionTime float64 `json:"execution_time"`
	ErrorMessage  string  `json:"error_message"`
}

type ResultFile struct {
	WrongAnswerSeeds []uint64     `json:"wa_seeds"`
	Cases            []ResultCase `json:"cases"`
}

// TimedOut はケース実行ラッパーが返すタイムアウト用の終了コードを判定します。
func (r ResultCase) TimedOut() bool {
	return strings.Contains(r.ErrorMessage, "(exit status: 124)")
}

func LoadLatestResult(workspaceDir string) (ResultFile, error) {
	return LoadLatestResultFromDir(filepath.Join(workspaceDir, "pahcer"))
}

func LoadLatestResultFromDir(outDir string) (ResultFile, error) {
	paths, err := filepath.Glob(filepath.Join(outDir, "json", "result_*.json"))
	if err != nil {
		return ResultFile{}, fmt.Errorf("could not find pahcer result: %w", err)
	}
	if len(paths) == 0 {
		return ResultFile{}, os.ErrNotExist
	}
	sort.Strings(paths)
	content, err := os.ReadFile(paths[len(paths)-1])
	if err != nil {
		return ResultFile{}, fmt.Errorf("could not read pahcer result: %w", err)
	}
	var result ResultFile
	if err := json.Unmarshal(content, &result); err != nil {
		return ResultFile{}, fmt.Errorf("could not parse pahcer result JSON: %w", err)
	}
	return result, nil
}

func ExecutionDuration(seconds float64) time.Duration {
	return time.Duration(seconds * float64(time.Second))
}

func (r *ResultCase) UnmarshalJSON(data []byte) error {
	type plain ResultCase
	var value plain
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if len(fields["seed"]) == 0 || string(fields["seed"]) == "null" {
		return fmt.Errorf("case result seed is missing")
	}
	value.MissingScore = len(fields["score"]) == 0 || string(fields["score"]) == "null"
	*r = ResultCase(value)
	return nil
}
