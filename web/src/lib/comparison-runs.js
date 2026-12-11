/** @param {import('./types').Run} run */
export function hasRunScores(run) {
  return (run.case_count ?? 0) > 0 && Number.isFinite(run.average_score)
}

/** @param {import('./types').Run} run */
export function isComparableRun(run) {
  return (run.status === 'succeeded' || run.status === 'partial') && hasRunScores(run)
}

/**
 * @param {import('./types').Run[]} runs
 * @param {string} [runA]
 * @param {string} [runB]
 */
export function selectComparisonRuns(runs, runA = '', runB = '') {
  const ids = runs.filter(isComparableRun).map(run => run.id)
  let a = ids.includes(runA) ? runA : ''
  let b = ids.includes(runB) && runB !== a ? runB : ''
  // 2件がそろった時点で、新しいRunをA、ひとつ前をBにする。
  if (ids.length >= 2) {
    if (!a) a = ids.find(id => id !== b) ?? ''
    if (!b) b = ids.find(id => id !== a) ?? ''
  }
  return { a, b }
}

/**
 * @param {import('./types').Run[]} runs
 * @param {string} runA
 * @param {string} runB
 */
export function comparisonPairHint(runs, runA, runB) {
  if (runA && runA === runB) return 'Run A と Run B には異なるRunを選択してください。'
  const available = runs.filter(isComparableRun)
  if (available.length < 2) return `比較にはスコアのあるRunが2件必要です（現在${available.length}件）。`
  if (!available.some(run => run.id === runA) || !available.some(run => run.id === runB)) {
    return 'スコアのある「成功」または「一部完了」のRunをAとBに選択してください。'
  }
  return ''
}
