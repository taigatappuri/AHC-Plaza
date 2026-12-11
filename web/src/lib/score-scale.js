/**
 * 履歴一覧の複数Runから、極端な外れ値に潰されにくい共通横軸と最良中央値を算出します。
 * @param {Array<{case_count?: number, min_score?: number, q1_score?: number, median_score?: number, q3_score?: number, max_score?: number}>} runs
 * @param {'max' | 'min'} objective
 */
export function computeScoreAxis(runs, objective = 'max') {
  /** @type {Array<{min: number, q1: number, median: number, q3: number, max: number}>} */
  const valid = []
  for (const run of runs) {
    if ((run.case_count ?? 0) <= 0) continue
    const min = run.min_score
    const q1 = run.q1_score
    const median = run.median_score
    const q3 = run.q3_score
    const max = run.max_score
    if (
      typeof min === 'number' && Number.isFinite(min) &&
      typeof q1 === 'number' && Number.isFinite(q1) &&
      typeof median === 'number' && Number.isFinite(median) &&
      typeof q3 === 'number' && Number.isFinite(q3) &&
      typeof max === 'number' && Number.isFinite(max)
    ) {
      valid.push({ min, q1, median, q3, max })
    }
  }
  if (valid.length === 0) {
    return { ready: false, min: 0, max: 0, bestMedian: /** @type {number | null} */ (null) }
  }

  let globalMin = Infinity
  let globalMax = -Infinity
  let minQ1 = Infinity
  let maxQ3 = -Infinity
  let bestMedian = objective === 'min' ? Infinity : -Infinity

  for (const run of valid) {
    if (run.min < globalMin) globalMin = run.min
    if (run.max > globalMax) globalMax = run.max
    if (run.q1 < minQ1) minQ1 = run.q1
    if (run.q3 > maxQ3) maxQ3 = run.q3
    if (objective === 'min') {
      if (run.median < bestMedian) bestMedian = run.median
    } else {
      if (run.median > bestMedian) bestMedian = run.median
    }
  }

  // 複数Runがあり、極端な外れ値で全体のIQR帯が狭く潰れる場合はロバストにクリップする
  let axisMin = globalMin
  let axisMax = globalMax
  const coreSpan = maxQ3 - minQ1
  if (valid.length >= 2 && coreSpan > 0) {
    const lowThreshold = minQ1 - coreSpan * 1.5
    if (globalMin < lowThreshold) {
      axisMin = minQ1 - coreSpan * 0.6
    }
    const highThreshold = maxQ3 + coreSpan * 1.5
    if (globalMax > highThreshold) {
      axisMax = maxQ3 + coreSpan * 0.6
    }
  }

  if (axisMax <= axisMin) {
    axisMin = globalMin
    axisMax = globalMax
  }

  return {
    ready: true,
    min: axisMin,
    max: axisMax,
    bestMedian: Number.isFinite(bestMedian) ? bestMedian : null
  }
}
