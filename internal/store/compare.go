package store

import "context"

// MatchingInputCaseIDs は両方のRunで名前と保存済みの内容ハッシュが一致する入力を返す。
func (s *SQLiteStore) MatchingInputCaseIDs(ctx context.Context, runA, runB string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT a.input_case_id
FROM input_cases a JOIN input_cases b ON a.input_case_id = b.input_case_id AND a.sha256 = b.sha256
WHERE a.run_id = ? AND b.run_id = ? AND a.sha256 <> ''`, runA, runB)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matching := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		matching[id] = true
	}
	return matching, rows.Err()
}
