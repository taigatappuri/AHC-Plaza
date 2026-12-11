package distributed

import (
	"crypto/sha256"
	"fmt"
)

// WorkerSettings はStudyの評価に使用する登録設定をワーカーIDごとに保持する。
type WorkerSettings map[string]WorkerExecutionSettings

type WorkerExecutionSettings struct {
	EndpointHash string  `json:"endpoint_hash"`
	Threads      int     `json:"threads"`
	SpeedFactor  float64 `json:"speed_factor"`
}

func (c WorkersConfig) SnapshotWorkerSettings(nodes []WorkerNode) WorkerSettings {
	settings := make(WorkerSettings, len(nodes))
	for _, node := range nodes {
		// 接続先に含まれうる資格情報をmanifestへ保存しない。
		settings[node.ID] = WorkerExecutionSettings{
			EndpointHash: fmt.Sprintf("%x", sha256.Sum256([]byte(node.URL))),
			Threads:      node.Threads,
			SpeedFactor:  node.EffectiveSpeedFactor(c.Settings.LocalBenchmarkScore),
		}
	}
	return settings
}

func (saved WorkerSettings) Verify(current WorkerSettings) error {
	if saved == nil && len(current) != 0 {
		return fmt.Errorf("このStudyには開始時のリモート計算資源の設定が保存されていません。新しいStudyを作成してください")
	}
	if len(saved) != len(current) {
		return fmt.Errorf("Studyの開始時と計算資源の構成が異なります")
	}
	for id, before := range saved {
		if after, ok := current[id]; !ok || before != after {
			return fmt.Errorf("計算資源 %q の接続先・スレッド数・速度係数が開始時と異なります。設定を復元するか、新しいStudyを作成してください", id)
		}
	}
	return nil
}
