package server

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/taigatappuri/AHC-Plaza/internal/config"
	"github.com/taigatappuri/AHC-Plaza/internal/domain"
	"github.com/taigatappuri/AHC-Plaza/internal/statistics"
)

const maxComparisonConditions = 32

var comparisonOperators = map[string]func(float64, float64) bool{
	"<":  func(a, b float64) bool { return a < b },
	"<=": func(a, b float64) bool { return a <= b },
	"=":  func(a, b float64) bool { return a == b },
	"!=": func(a, b float64) bool { return a != b },
	">=": func(a, b float64) bool { return a >= b },
	">":  func(a, b float64) bool { return a > b },
}

type comparisonFilterSummary struct {
	Active            bool               `json:"active"`
	Conditions        []featureCondition `json:"conditions"`
	OriginalCaseCount int                `json:"original_case_count"`
	MatchedCaseCount  int                `json:"matched_case_count"`
	ExcludedCaseCount int                `json:"excluded_case_count"`
	UnreadableCount   int                `json:"unreadable_count"`
}

type comparisonWorkerSummary struct {
	MismatchedCaseCount int            `json:"mismatched_case_count"`
	WorkersA            map[string]int `json:"workers_a"`
	WorkersB            map[string]int `json:"workers_b"`
}

type comparisonResponse struct {
	statistics.Comparison
	RunA             string                  `json:"run_a"`
	RunB             string                  `json:"run_b"`
	Filter           comparisonFilterSummary `json:"filter"`
	WorkerComparison comparisonWorkerSummary `json:"worker_comparison"`
}

type comparisonInputs struct {
	runA, runB     domain.Run
	casesA, casesB []domain.CaseResult
	config         config.FileConfig
}

func (s *Server) loadComparisonInputs(w http.ResponseWriter, r *http.Request, idA, idB string) *comparisonInputs {
	runA, err := s.Store.GetRun(r.Context(), idA)
	if writeErrorIf(w, http.StatusNotFound, err) {
		return nil
	}
	runB, err := s.Store.GetRun(r.Context(), idB)
	if writeErrorIf(w, http.StatusNotFound, err) {
		return nil
	}
	if runA.Problem != runB.Problem || runA.Objective != runB.Objective {
		writeError(w, http.StatusBadRequest, errors.New("異なる問題または目的は比較できません"))
		return nil
	}
	casesA, err := s.Store.GetCaseResults(r.Context(), idA)
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return nil
	}
	casesB, err := s.Store.GetCaseResults(r.Context(), idB)
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return nil
	}
	// 入力一式の一致が分からない場合は、実行時に記録したケース別の内容で照合する。
	if runA.ID != runB.ID && (runA.InputCasesHash == "" || runA.InputCasesHash != runB.InputCasesHash) {
		matching, err := s.Store.MatchingInputCaseIDs(r.Context(), runA.ID, runB.ID)
		if writeErrorIf(w, http.StatusInternalServerError, err) {
			return nil
		}
		unmatched := func(item domain.CaseResult) bool { return !matching[item.InputCaseID] }
		casesA = slices.DeleteFunc(casesA, unmatched)
		casesB = slices.DeleteFunc(casesB, unmatched)
	}
	cfg, err := config.Load(s.ConfigPath)
	if writeErrorIf(w, http.StatusInternalServerError, err) {
		return nil
	}
	return &comparisonInputs{
		runA: runA, runB: runB, config: cfg.File,
		casesA: statistics.FilterInvalid(casesA, cfg.File.Score.IncludeInvalidCases),
		casesB: statistics.FilterInvalid(casesB, cfg.File.Score.IncludeInvalidCases),
	}
}

type comparisonCase struct {
	ID string            `json:"id"`
	A  domain.CaseResult `json:"a"`
	B  domain.CaseResult `json:"b"`
}

func (s *Server) handleComparisonCases(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	data := s.loadComparisonInputs(w, r, query.Get("run_a"), query.Get("run_b"))
	if data == nil {
		return
	}
	byID := make(map[string]domain.CaseResult, len(data.casesB))
	for _, item := range data.casesB {
		byID[item.InputCaseID] = item
	}
	pairs := make([]comparisonCase, 0)
	for _, a := range data.casesA {
		if b, ok := byID[a.InputCaseID]; ok {
			pairs = append(pairs, comparisonCase{ID: a.InputCaseID, A: a, B: b})
		}
	}
	writeJSON(w, http.StatusOK, pairs)
}

func (s *Server) handleCompare(w http.ResponseWriter, r *http.Request) {
	var input compareRequest
	if writeErrorIf(w, http.StatusBadRequest, decodeJSON(r, &input)) {
		return
	}
	data := s.loadComparisonInputs(w, r, input.RunA, input.RunB)
	if data == nil {
		return
	}
	if writeErrorIf(w, http.StatusBadRequest, normalizeAndValidateConditions(input.Conditions, data.config.InputFormat)) {
		return
	}
	casesA, casesB := data.casesA, data.casesB
	filterSummary := comparisonFilterSummary{
		Active:     len(input.Conditions) > 0,
		Conditions: input.Conditions,
	}
	if len(input.Conditions) > 0 {
		conditionFormat := inputFormatForConditions(input.Conditions, data.config.InputFormat)
		dataA := s.buildFeatureDataForInputFormat(r.Context(), casesA, conditionFormat)
		dataB := s.buildFeatureDataForInputFormat(r.Context(), casesB, conditionFormat)
		casesA, casesB, filterSummary = filterComparisonCases(casesA, casesB, dataA, dataB, input.Conditions)
	}
	comparison, err := statistics.Compare(casesA, casesB, data.runA.Objective, data.config.Statistics.ConfidenceLevel, data.config.Statistics.BootstrapIterations, 1)
	if writeErrorIf(w, http.StatusBadRequest, err) {
		return
	}
	if !filterSummary.Active {
		filterSummary.OriginalCaseCount = comparison.CaseCount
	}
	filterSummary.MatchedCaseCount = comparison.CaseCount
	workerComparison := summarizeWorkerComparison(casesA, casesB)
	writeJSON(w, http.StatusOK, comparisonResponse{
		Comparison: comparison, RunA: data.runA.ID, RunB: data.runB.ID,
		Filter: filterSummary, WorkerComparison: workerComparison,
	})
}

func summarizeWorkerComparison(casesA, casesB []domain.CaseResult) comparisonWorkerSummary {
	byB := make(map[string]domain.CaseResult, len(casesB))
	for _, c := range casesB {
		byB[c.InputCaseID] = c
	}
	summary := comparisonWorkerSummary{
		WorkersA: make(map[string]int),
		WorkersB: make(map[string]int),
	}
	normalizeWorker := func(name string) string {
		if strings.TrimSpace(name) == "" {
			return "local"
		}
		return strings.TrimSpace(name)
	}
	for _, a := range casesA {
		b, ok := byB[a.InputCaseID]
		if !ok {
			continue
		}
		wa := normalizeWorker(a.WorkerName)
		wb := normalizeWorker(b.WorkerName)
		summary.WorkersA[wa]++
		summary.WorkersB[wb]++
		// 従来のローカル Run はワーカー名・ID がどちらも空で保存されている。
		idA, idB := a.WorkerID, b.WorkerID
		if idA == "" && a.WorkerName == "" {
			idA = "local"
		}
		if idB == "" && b.WorkerName == "" {
			idB = "local"
		}
		mismatch := wa != wb
		if idA != "" && idB != "" {
			mismatch = idA != idB
		}
		if mismatch {
			summary.MismatchedCaseCount++
		}
	}
	return summary
}

func normalizeAndValidateConditions(conditions []featureCondition, inputFormat config.InputFormatConfig) error {
	if len(conditions) > maxComparisonConditions {
		return fmt.Errorf("入力条件は%d件以下にしてください", maxComparisonConditions)
	}
	featureNames := make(map[string]struct{}, len(inputFormat.Variables)+len(inputFormat.Features))
	for _, variable := range inputFormat.Variables {
		featureNames[variable.Name] = struct{}{}
	}
	for _, feature := range inputFormat.Features {
		featureNames[feature.Name] = struct{}{}
	}
	for index := range conditions {
		conditions[index].Feature = strings.TrimSpace(conditions[index].Feature)
		if _, exists := featureNames[conditions[index].Feature]; !exists {
			return fmt.Errorf("入力条件%dの特徴量が設定されていません: %q", index+1, conditions[index].Feature)
		}
		if _, exists := comparisonOperators[conditions[index].Operator]; !exists {
			return fmt.Errorf("入力条件%dの演算子が不正です: %q", index+1, conditions[index].Operator)
		}
		if conditions[index].Value == nil || math.IsNaN(*conditions[index].Value) || math.IsInf(*conditions[index].Value, 0) {
			return fmt.Errorf("入力条件%dの値が不正です", index+1)
		}
	}
	return nil
}

func inputFormatForConditions(conditions []featureCondition, inputFormat config.InputFormatConfig) config.InputFormatConfig {
	wanted := make(map[string]struct{}, len(conditions))
	for _, condition := range conditions {
		wanted[condition.Feature] = struct{}{}
	}
	result := config.InputFormatConfig{
		Variables: make([]config.InputVariableConfig, 0, len(wanted)),
		Features:  make([]config.InputFeatureConfig, 0, len(wanted)),
	}
	for _, variable := range inputFormat.Variables {
		if _, exists := wanted[variable.Name]; exists {
			result.Variables = append(result.Variables, variable)
		}
	}
	for _, feature := range inputFormat.Features {
		if _, exists := wanted[feature.Name]; exists {
			result.Features = append(result.Features, feature)
		}
	}
	return result
}

func filterComparisonCases(casesA, casesB []domain.CaseResult, dataA, dataB featureDataResponse, conditions []featureCondition) ([]domain.CaseResult, []domain.CaseResult, comparisonFilterSummary) {
	resultsB := make(map[string]domain.CaseResult, len(casesB))
	for _, item := range casesB {
		resultsB[item.InputCaseID] = item
	}
	valuesA := featureValuesByCase(dataA)
	valuesB := featureValuesByCase(dataB)
	filteredA := make([]domain.CaseResult, 0)
	filteredB := make([]domain.CaseResult, 0)
	summary := comparisonFilterSummary{Active: true, Conditions: conditions}
	for _, itemA := range casesA {
		itemB, exists := resultsB[itemA.InputCaseID]
		if !exists {
			continue
		}
		summary.OriginalCaseCount++
		caseValuesA := valuesA[itemA.InputCaseID]
		caseValuesB := valuesB[itemA.InputCaseID]
		readable := true
		matches := true
		for _, condition := range conditions {
			valueA, okA := caseValuesA[condition.Feature]
			valueB, okB := caseValuesB[condition.Feature]
			if !okA || !okB {
				readable = false
				continue
			}
			if !matchesFeatureCondition(valueA, condition) || !matchesFeatureCondition(valueB, condition) {
				matches = false
			}
		}
		if !readable {
			summary.UnreadableCount++
			continue
		}
		if !matches {
			summary.ExcludedCaseCount++
			continue
		}
		filteredA = append(filteredA, itemA)
		filteredB = append(filteredB, itemB)
	}
	summary.MatchedCaseCount = len(filteredA)
	return filteredA, filteredB, summary
}

func featureValuesByCase(data featureDataResponse) map[string]map[string]float64 {
	result := make(map[string]map[string]float64, len(data.Cases))
	for _, item := range data.Cases {
		result[item.InputCaseID] = item.Values
	}
	return result
}

func matchesFeatureCondition(value float64, condition featureCondition) bool {
	compare, ok := comparisonOperators[condition.Operator]
	return ok && compare(value, *condition.Value)
}
