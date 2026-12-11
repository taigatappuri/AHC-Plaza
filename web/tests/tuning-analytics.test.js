import assert from 'node:assert/strict'
import test from 'node:test'
import { buildBestParamSummaries, computeConvergenceStats, normalizeInRangeIfInside, sortTrials } from '../src/lib/tuning-analytics.js'

test('最良パラメータのレンジ位置と端張り付き警告を正しく判定する', () => {
  const params = [
    { name: 'alpha', type: 'double', current: 50, low: 0, high: 100, step: null, log: false, enabled: true },
    { name: 'temp', type: 'double', current: 10, low: 1, high: 1000, step: null, log: true, enabled: true },
    { name: 'out_of_range', type: 'int', current: 200, low: 0, high: 100, step: 1, log: false, enabled: true },
    { name: 'disabled_p', type: 'int', current: 1, low: 0, high: 10, step: 1, log: false, enabled: false }
  ]
  const summaries = buildBestParamSummaries(params, { alpha: 98, temp: 10, out_of_range: 40 }, false)
  assert.equal(summaries.length, 3)
  assert.equal(summaries[0].name, 'alpha')
  assert.equal(summaries[0].edge, 'high')
  assert.equal(summaries[0].changed, true)
  assert.equal(summaries[1].name, 'temp')
  assert.equal(summaries[1].edge, null)
  assert.ok(Math.abs((summaries[1].bestRatio ?? 0) - 1 / 3) < 1e-6)
  assert.equal(summaries[2].currentRatio, null)
  assert.ok(Math.abs((summaries[2].bestRatio ?? 0) - 0.4) < 1e-6)
  assert.equal(normalizeInRangeIfInside(-5, 0, 100, false), null)
  assert.equal(normalizeInRangeIfInside(105, 0, 100, false), null)
})

test('収束停滞Trial数と平均所要時間を正しく算出する', () => {
  const history = [
    { number: 0, status: 'COMPLETE', value: 110, params: {} },
    { number: 1, status: 'COMPLETE', value: 130, params: {} },
    { number: 2, status: 'COMPLETE', value: 120, params: {} },
    { number: 3, status: 'FAIL', value: null, params: {} }
  ]
  const stats = computeConvergenceStats(history, 100, 'max', 40, 3, 1)
  assert.equal(stats.lastBestTrial, 1)
  assert.equal(stats.stagnantTrials, 2)
  assert.equal(stats.avgSecondsPerTrial, 10)
})

test('Trial一覧をスコア順で正しくソートする', () => {
  const trials = [
    { number: 0, status: 'COMPLETE', value: 100, params: {} },
    { number: 1, status: 'FAIL', value: null, params: {} },
    { number: 2, status: 'COMPLETE', value: 250, params: {} },
    { number: 3, status: 'COMPLETE', value: 180, params: {} }
  ]
  const maxSorted = sortTrials(trials, 'score', 'max').map((t) => t.number)
  assert.deepEqual(maxSorted, [2, 3, 0, 1])
  const minSorted = sortTrials(trials, 'score', 'min').map((t) => t.number)
  assert.deepEqual(minSorted, [0, 3, 2, 1])
})
