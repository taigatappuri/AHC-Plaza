package tuning

import (
	"maps"
	"testing"

	"github.com/taigatappuri/AHC-Plaza/internal/distributed"
)

func TestStudyToolchainsSurviveRestartAndRequireOriginalEnvironment(t *testing.T) {
	dir := t.TempDir()
	v := Manifest{Request: StartRequest{Distributed: true, WorkerIDs: []string{"a", "b"}}}
	initial := map[string]distributed.WorkerToolchain{
		"a": {Compiler: "GCC 11", Pahcer: "0.3", Threads: 1, BuildDigest: "build-a"},
		"b": {Compiler: "GCC 14", Pahcer: "0.3", Threads: 2, BuildDigest: "build-b"},
	}
	start := studyToolchainCheck(dir, v, true)
	if err := start(map[string]distributed.WorkerToolchain{"a": initial["a"]}); err == nil {
		t.Fatal("一部の計算資源だけで基準環境を記録しました")
	}
	if err := start(initial); err != nil {
		t.Fatal(err)
	}
	compare := studyToolchainCheck(dir, v, false)
	for _, changed := range []distributed.WorkerToolchain{
		{Compiler: "GCC 15", Pahcer: "0.3", Threads: 2, BuildDigest: "build-b"},
		{Compiler: "GCC 14", Pahcer: "0.3", Threads: 2, BuildDigest: "changed"},
		{Compiler: "GCC 14", Pahcer: "0.3", Threads: 3, BuildDigest: "build-b"},
	} {
		current := maps.Clone(initial)
		current["b"] = changed
		if err := compare(current); err == nil {
			t.Fatalf("別ワーカーの環境変更を検知できません: %+v", changed)
		}
	}
	if err := compare(initial); err != nil {
		t.Fatalf("元の環境に戻したのに再開できません: %v", err)
	}
}
