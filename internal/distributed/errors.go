package distributed

import "errors"

// ErrWorkerUnavailable は、候補を評価するための計算環境を利用できなかったことを表す。
var ErrWorkerUnavailable = errors.New("計算資源を利用できません")
