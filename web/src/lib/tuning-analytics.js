// @ts-check

/**
 * @typedef {{
 *   name: string,
 *   type: string,
 *   current: number,
 *   low: number | null,
 *   high: number | null,
 *   step: number | null,
 *   log: boolean,
 *   enabled: boolean
 * }} ParamDef
 *
 * @typedef {{
 *   number: number,
 *   status: string,
 *   value: number | null,
 *   params: Record<string, number>,
 *   run_id?: string,
 *   reason?: string
 * }} TrialItem
 *
 * @typedef {{
 *   name: string,
 *   current: number,
 *   best: number,
 *   low: number | null,
 *   high: number | null,
 *   log: boolean,
 *   currentRatio: number | null,
 *   bestRatio: number | null,
 *   edge: 'low' | 'high' | null,
 *   changed: boolean
 * }} BestParamSummary
 */

/**
 * @param {number} value
 * @param {number} low
 * @param {number} high
 * @param {boolean} isLog
 * @returns {number}
 */
export function normalizeInRange(value, low, high, isLog) {
  if (!Number.isFinite(value) || !Number.isFinite(low) || !Number.isFinite(high) || high <= low) {
    return 0.5
  }
  let ratio
  if (isLog && low > 0 && high > 0 && value > 0) {
    ratio = (Math.log(value) - Math.log(low)) / (Math.log(high) - Math.log(low))
  } else {
    ratio = (value - low) / (high - low)
  }
  return Math.max(0, Math.min(1, ratio))
}

/**
 * 値が [low, high] の範囲内にあるときのみ 0..1 へ正規化し、範囲外なら null を返します。
 * @param {number} value
 * @param {number} low
 * @param {number} high
 * @param {boolean} isLog
 * @returns {number | null}
 */
export function normalizeInRangeIfInside(value, low, high, isLog) {
  if (!Number.isFinite(value) || !Number.isFinite(low) || !Number.isFinite(high) || high <= low) {
    return null
  }
  if (value < low || value > high) {
    return null
  }
  return normalizeInRange(value, low, high, isLog)
}

/**
 * 最良パラメータのレンジ位置と端張り付き警告を算出します。
 * @param {ParamDef[]} parameters
 * @param {Record<string, number> | null | undefined} bestParams
 * @param {boolean} bestIsBaseline
 * @returns {BestParamSummary[]}
 */
export function buildBestParamSummaries(parameters, bestParams, bestIsBaseline) {
  const result = []
  for (const param of parameters ?? []) {
    if (!param.enabled) continue
    const rawBest = !bestIsBaseline && bestParams && typeof bestParams[param.name] === 'number' && Number.isFinite(bestParams[param.name])
      ? bestParams[param.name]
      : param.current
    const low = typeof param.low === 'number' && Number.isFinite(param.low) ? param.low : null
    const high = typeof param.high === 'number' && Number.isFinite(param.high) ? param.high : null
    const hasRange = low !== null && high !== null && high > low
    const currentRatio = hasRange ? normalizeInRangeIfInside(param.current, low, high, param.log) : null
    const bestRatio = hasRange ? normalizeInRangeIfInside(rawBest, low, high, param.log) : null
    /** @type {'low' | 'high' | null} */
    let edge = null
    if (bestRatio !== null && !bestIsBaseline) {
      if (bestRatio <= 0.05) edge = 'low'
      else if (bestRatio >= 0.95) edge = 'high'
    }
    result.push({
      name: param.name,
      current: param.current,
      best: rawBest,
      low,
      high,
      log: param.log,
      currentRatio,
      bestRatio,
      edge,
      changed: Math.abs(rawBest - param.current) > 1e-12
    })
  }
  return result
}

/**
 * 収束状況（最終更新からの停滞Trial数）と1試行あたり平均時間を算出します。
 * @param {TrialItem[]} history
 * @param {number | null} baseline
 * @param {string} direction
 * @param {number} elapsed
 * @param {number} completed
 * @param {number} failed
 */
export function computeConvergenceStats(history, baseline, direction, elapsed, completed, failed) {
  const isMin = direction === 'min'
  let best = typeof baseline === 'number' && Number.isFinite(baseline) ? baseline : null
  /** @type {number | null} */
  let lastBestTrial = null
  let lastBestIndex = -1

  const ordered = [...(history ?? [])].sort((a, b) => a.number - b.number)
  ordered.forEach((trial, index) => {
    if (trial.status !== 'COMPLETE' || typeof trial.value !== 'number' || !Number.isFinite(trial.value)) {
      return
    }
    const better = best === null
      ? true
      : isMin
        ? trial.value < best
        : trial.value > best
    if (better) {
      best = trial.value
      lastBestTrial = trial.number
      lastBestIndex = index
    }
  })

  const totalDone = completed + failed
  const stagnantTrials = ordered.length === 0
    ? 0
    : lastBestIndex >= 0
      ? ordered.length - 1 - lastBestIndex
      : ordered.length
  const avgSecondsPerTrial = totalDone > 0 && elapsed > 0 ? elapsed / totalDone : null

  return {
    lastBestTrial,
    stagnantTrials,
    avgSecondsPerTrial
  }
}

/**
 * Trial一覧を番号順またはスコア順で並び替えます。
 * @template {TrialItem} T
 * @param {T[]} trials
 * @param {'number' | 'score'} sortMode
 * @param {string} direction
 * @returns {T[]}
 */
export function sortTrials(trials, sortMode, direction) {
  const copy = [...(trials ?? [])]
  if (sortMode !== 'score') {
    return copy.sort((a, b) => a.number - b.number)
  }
  const isMin = direction === 'min'
  return copy.sort((a, b) => {
    const aValid = a.status === 'COMPLETE' && typeof a.value === 'number' && Number.isFinite(a.value)
    const bValid = b.status === 'COMPLETE' && typeof b.value === 'number' && Number.isFinite(b.value)
    if (aValid && !bValid) return -1
    if (!aValid && bValid) return 1
    if (aValid && bValid) {
      const av = /** @type {number} */ (a.value)
      const bv = /** @type {number} */ (b.value)
      if (av !== bv) return isMin ? av - bv : bv - av
    }
    return a.number - b.number
  })
}
