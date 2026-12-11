package distributed

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/taigatappuri/AHC-Plaza/internal/pahcer"
)

// WorkerToolchain は各ワーカーがケースを開始する直前に確認した実行環境。
type WorkerToolchain struct {
	Compiler    string `json:"compiler"`
	Pahcer      string `json:"pahcer"`
	BuildDigest string `json:"build_digest,omitempty"`
	Threads     int    `json:"threads"`
}

type ToolchainCheck func(map[string]WorkerToolchain) error

func workerBuildDigest(setting, workspace, runner string) (string, error) {
	_, tools, err := pahcer.InspectBuildTools(setting, workspace, runner, true)
	if err != nil {
		return "", err
	}
	// Runごとに変わる一時ディレクトリ名を除き、コマンド・実行場所・ファイル内容を照合する。
	for key, entry := range tools {
		if relative, ok := strings.CutPrefix(entry, filepath.Clean(workspace)+string(filepath.Separator)); ok {
			tools[key] = "./" + filepath.ToSlash(relative)
		}
	}
	data, err := json.Marshal(tools)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}
