package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/taigatappuri/AHC-Plaza/internal/config"
	"github.com/taigatappuri/AHC-Plaza/internal/domain"
)

func TestRunHistoryAppliesInvalidCaseSetting(t *testing.T) {
	server, id := newTestServer(t)
	t.Cleanup(func() { server.Close() })
	cfg, err := config.Load(server.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.File.InputFormat.Variables = []config.InputVariableConfig{{Name: "N", Line: 1, Column: 1}}

	get := func(path string, target any) {
		t.Helper()
		res := httptest.NewRecorder()
		server.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		if res.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, res.Code, res.Body)
		}
		if err := json.Unmarshal(res.Body.Bytes(), target); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name           string
		includeInvalid bool
		firstStatus    string
		wantCount      int
		wantMean       float64
	}{
		{"WAを除外", false, "succeeded", 1, 100},
		{"WAを含む", true, "succeeded", 2, 50},
		{"WAとTLEのみ", false, "tle", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg.File.Score.IncludeInvalidCases = tc.includeInvalid
			if _, err := config.Save(server.ConfigPath, cfg.File); err != nil {
				t.Fatal(err)
			}
			if err := server.Store.SaveCaseResults(context.Background(), []domain.CaseResult{
				{RunID: id, InputCaseID: "0000", Score: 100, Status: tc.firstStatus},
				{RunID: id, InputCaseID: "0001", Score: 0, Status: "wa"},
			}); err != nil {
				t.Fatal(err)
			}
			var list []domain.RunWithStats
			get("/api/runs", &list)
			var detail struct {
				Statistics struct {
					domain.RunStatistics
					ExcludedStatuses []string `json:"excluded_statuses"`
				} `json:"statistics"`
				Cases       []domain.CaseResult `json:"cases"`
				FeatureData featureDataResponse `json:"feature_data"`
			}
			get("/api/runs/"+id, &detail)
			if len(list) != 1 || list[0].RunStatistics != detail.Statistics.RunStatistics ||
				detail.Statistics.CaseCount != tc.wantCount || detail.Statistics.AverageScore != tc.wantMean {
				t.Fatalf("list = %+v, detail = %+v", list, detail.Statistics)
			}
			if len(detail.Cases) != 2 || detail.Cases[1].Status != "wa" ||
				len(detail.FeatureData.Cases) != tc.wantCount ||
				slices.Contains(detail.Statistics.ExcludedStatuses, "wa") == tc.includeInvalid {
				t.Fatalf("detail = %+v", detail)
			}
		})
	}
}
