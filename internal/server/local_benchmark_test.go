package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/taigatappuri/AHC-Plaza/internal/distributed"
)

func TestLocalBenchmarkSavesRequestedThreadsOnSuccess(t *testing.T) {
	s := &Server{WorkersConfig: filepath.Join(t.TempDir(), "workers.toml")}
	cfg := distributed.DefaultWorkersConfig()
	cfg.Settings.LocalThreads = 16
	if _, err := distributed.SaveWorkersConfig(s.WorkersConfig, cfg); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body            string
		status, threads int
	}{
		{`{"local_threads":-1}`, http.StatusBadRequest, 16},
		{`{"local_threads":2}`, http.StatusOK, 2},
		{"", http.StatusOK, 2},
	} {
		rec := httptest.NewRecorder()
		s.handleWorkerBenchmarkLocal(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body)))
		if rec.Code != tc.status {
			t.Fatalf("応答 %d: %s", rec.Code, rec.Body.String())
		}
		cfg, err := distributed.LoadWorkersConfig(s.WorkersConfig)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Settings.LocalThreads != tc.threads || (tc.status == http.StatusOK && cfg.Settings.LocalBenchmarkScore <= 0) {
			t.Fatalf("計測後の設定が不正: %+v", cfg.Settings)
		}
	}
}
