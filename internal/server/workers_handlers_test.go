package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/taigatappuri/AHC-Plaza/internal/distributed"
	"github.com/taigatappuri/AHC-Plaza/internal/domain"
	"github.com/taigatappuri/AHC-Plaza/internal/project"
)

func TestWorkersAPIAndCompareWorkerMismatch(t *testing.T) {
	root := t.TempDir()
	if err := project.Initialize(root, "ahc-dist", "max"); err != nil {
		t.Fatalf("project.Initialize: %v", err)
	}
	srv, err := New(root, filepath.Join(root, "ahc-plaza.toml"))
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer srv.Close()
	srv.WorkersConfig = filepath.Join(t.TempDir(), "workers.toml")

	// ローカルで実 HTTP ワーカーを起動して疎通テスト・登録・ベンチマーク・削除を検証
	ws, err := distributed.NewWorkerServer(distributed.WorkerServerOptions{
		DataDir:        filepath.Join(t.TempDir(), "wdata"),
		Token:          "api-token",
		DefaultThreads: 2,
		Version:        "test",
	})
	if err != nil {
		t.Fatalf("NewWorkerServer: %v", err)
	}
	defer ws.Close()
	workerTS := httptest.NewServer(ws.Handler())
	defer workerTS.Close()

	handler := srv.Handler()

	// 1. 接続文字列でワーカー追加＋即時疎通テスト
	uri := distributed.BuildConnectURI(workerTS.URL, "api-token", "test-node")
	addBody, _ := json.Marshal(map[string]any{"connect_uri": uri, "test_first": true})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workers", bytes.NewReader(addBody)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/workers status=%d body=%s", rec.Code, rec.Body.String())
	}
	var addResp struct {
		Worker distributed.SanitizedWorkerNode `json:"worker"`
		Health *distributed.HealthResponse     `json:"health"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &addResp); err != nil {
		t.Fatalf("decode addResp: %v", err)
	}
	if addResp.Worker.Token != "" || !addResp.Worker.HasToken || addResp.Health == nil || addResp.Health.Status != "ok" {
		t.Fatalf("unexpected addResp: %+v", addResp)
	}

	// 2. 一覧取得
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/workers", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/workers status=%d", rec.Code)
	}

	// 3. 設定更新（time_scaling ON）
	setBody, _ := json.Marshal(distributed.GlobalSettings{
		DefaultScheduleMode: distributed.ScheduleModeDeterministic,
		IncludeLocal:        true,
		TimeScaling:         true,
	})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/workers/settings", bytes.NewReader(setBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/workers/settings status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 4. 疎通テスト API
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workers/"+addResp.Worker.ID+"/test", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/workers/{id}/test status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 5. 削除
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/workers/"+addResp.Worker.ID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/workers/{id} status=%d", rec.Code)
	}

	// 6. 比較時のワーカー不一致検出テスト
	casesA := []domain.CaseResult{
		{InputCaseID: "0000.txt", WorkerName: "local"},
		{InputCaseID: "0001.txt", WorkerName: "node-1"},
		{InputCaseID: "0002.txt", WorkerName: ""},
	}
	casesB := []domain.CaseResult{
		{InputCaseID: "0000.txt", WorkerName: ""}, // "" と "local" は一致扱い
		{InputCaseID: "0001.txt", WorkerName: "node-2"},
		{InputCaseID: "0002.txt", WorkerName: "local"},
	}
	summary := summarizeWorkerComparison(casesA, casesB)
	if summary.MismatchedCaseCount != 1 {
		t.Fatalf("expected 1 mismatched case, got %+v", summary)
	}
}

func TestCompareRenamedAndIdenticallyNamedWorkers(t *testing.T) {
	a := []domain.CaseResult{
		{InputCaseID: "0", WorkerID: "node-a", WorkerName: "before"},
		{InputCaseID: "1", WorkerID: "node-a", WorkerName: "same"},
		{InputCaseID: "2"},
	}
	b := []domain.CaseResult{
		{InputCaseID: "0", WorkerID: "node-a", WorkerName: "after"},
		{InputCaseID: "1", WorkerID: "node-b", WorkerName: "same"},
		{InputCaseID: "2", WorkerID: "node-b", WorkerName: "local"},
	}
	for i, want := range []int{0, 1, 1} {
		if got := summarizeWorkerComparison(a[i:i+1], b[i:i+1]).MismatchedCaseCount; got != want {
			t.Errorf("case %d: mismatches=%d, want %d", i, got, want)
		}
	}
}

func TestWorkerEditInvalidatesChangedCalibration(t *testing.T) {
	for _, tc := range []struct {
		name, body   string
		wantScore    float64
		wantSpeed    float64
		wantMeasured bool
	}{
		{"名前のみ", `{"name":"renamed","url":"http://old/","threads":20,"speed_factor":2}`, 200, 2, true},
		{"別ホスト", `{"url":"http://new","speed_factor":2}`, 0, 1, false},
		{"並列数変更", `{"threads":1}`, 0, 1, false},
		{"別ホストに新しい速度比を指定", `{"url":"http://new","speed_factor":1.5}`, 0, 1.5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{WorkersConfig: filepath.Join(t.TempDir(), "workers.toml")}
			cfg := distributed.DefaultWorkersConfig()
			cfg.Settings.LocalBenchmarkScore = 100
			cfg.Workers = []distributed.WorkerNode{{ID: "w", Name: "old", URL: "http://old", Threads: 20, BenchmarkThreads: 20, BenchmarkScore: 200, BenchmarkAt: "measured", SpeedFactor: 2}}
			if _, err := distributed.SaveWorkersConfig(s.WorkersConfig, cfg); err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			s.updateWorker(rec, httptest.NewRequest(http.MethodPut, "/", bytes.NewBufferString(tc.body)), "w")
			if rec.Code != http.StatusOK {
				t.Fatalf("PUT status=%d: %s", rec.Code, rec.Body.String())
			}
			saved, err := distributed.LoadWorkersConfig(s.WorkersConfig)
			if err != nil {
				t.Fatal(err)
			}
			w := saved.Workers[0]
			if w.BenchmarkScore != tc.wantScore || w.EffectiveSpeedFactor(100) != tc.wantSpeed ||
				(w.BenchmarkAt != "") != tc.wantMeasured || (w.BenchmarkThreads != 0) != tc.wantMeasured {
				t.Fatalf("更新後の計測値が不正: %+v", w)
			}
		})
	}
}

func TestManualWorkerSpeedSurvivesBenchmarks(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/benchmark" {
			t.Errorf("想定外のリクエスト: %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(distributed.BenchmarkResponse{Score: 300, Threads: 1})
	}))
	defer peer.Close()
	s := &Server{WorkersConfig: filepath.Join(t.TempDir(), "workers.toml")}
	cfg := distributed.DefaultWorkersConfig()
	cfg.Settings.LocalBenchmarkScore = 100
	cfg.Workers = []distributed.WorkerNode{
		{ID: "a", Name: "a", URL: "http://old", BenchmarkScore: 200},
		{ID: "b", Name: "b", URL: peer.URL, Threads: 1},
	}
	if _, err := distributed.SaveWorkersConfig(s.WorkersConfig, cfg); err != nil {
		t.Fatal(err)
	}
	setRatio := func(data string) {
		t.Helper()
		rec := httptest.NewRecorder()
		s.updateWorker(rec, httptest.NewRequest(http.MethodPut, "/", bytes.NewBufferString(data)), "a")
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT: %s", rec.Body.String())
		}
	}
	check := func(id, mode string, ratio float64) {
		t.Helper()
		cfg, err := distributed.LoadWorkersConfig(s.WorkersConfig)
		if err != nil {
			t.Fatal(err)
		}
		node, _, _ := cfg.FindNode(id)
		if node.SpeedFactorMode != mode || node.EffectiveSpeedFactor(cfg.Settings.LocalBenchmarkScore) != ratio {
			t.Fatalf("速度比設定が不正: %+v", node)
		}
	}

	// 実測比と同じ手動値でも、再計測で上書きしてはならない。
	setRatio(`{"speed_factor":2}`)
	rec := httptest.NewRecorder()
	s.benchmarkWorker(rec, httptest.NewRequest(http.MethodPost, "/", nil), "b")
	if rec.Code != http.StatusOK {
		t.Fatalf("別ノードの計測に失敗: %s", rec.Body.String())
	}
	check("a", distributed.SpeedFactorManual, 2)
	check("b", distributed.SpeedFactorAuto, 3)
	_, err := distributed.UpdateWorkersConfig(s.WorkersConfig, func(current *distributed.WorkersConfig) error {
		current.Settings.LocalBenchmarkScore = 200
		current.RecalculateSpeedFactors()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	check("a", distributed.SpeedFactorManual, 2)
	check("b", distributed.SpeedFactorAuto, 1.5)
	setRatio(`{"speed_factor":0}`)
	check("a", distributed.SpeedFactorAuto, 1)
	// 接続先変更時も、新フォームで明示した値は古い計測比と同じでも有効。
	setRatio(`{"url":"http://new","speed_factor":1,"speed_factor_mode":"manual"}`)
	check("a", distributed.SpeedFactorManual, 1)
}
