package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/taigatappuri/AHC-Plaza/internal/distributed"
)

func TestWorkersCLIOptionsAfterTargetAndConnectionFailures(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "workers.toml")
	t.Setenv("AHC_PLAZA_WORKERS_CONFIG", cfgPath)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	uri := distributed.BuildConnectURI(server.URL, "test-token", "worker")
	if err := executeWorkers([]string{"add", "--group", "test", uri, "--no-test", "--threads", "3"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := distributed.LoadWorkersConfig(cfgPath)
	if err != nil || len(cfg.Workers) != 1 || cfg.Workers[0].Threads != 3 || cfg.Workers[0].Group != "test" {
		t.Fatalf("登録した設定が一致しません: %v", err)
	}
	for _, args := range [][]string{
		{"test", cfg.Workers[0].ID}, {"test", "missing"}, {"benchmark", cfg.Workers[0].ID},
		{"uninstall", cfg.Workers[0].ID, "--unknown"}, {"setup", "ignored", "--mode", "invalid"},
		{"add", uri, "--no-test"},
	} {
		if err := executeWorkers(args); err == nil {
			t.Errorf("%s が成功扱いになりました", args[0])
		}
	}
}
