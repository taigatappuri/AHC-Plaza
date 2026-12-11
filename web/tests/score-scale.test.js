import assert from 'node:assert/strict'
import test from 'node:test'
import { computeScoreAxis } from '../src/lib/score-scale.js'

test('複数Runから共通軸と最良中央値を算出する', () => {
  const runs = [
    { case_count: 10, min_score: 4210, q1_score: 4430, median_score: 4530, q3_score: 4620, max_score: 4760 },
    { case_count: 10, min_score: 4090, q1_score: 4340, median_score: 4461, q3_score: 4545, max_score: 4650 }
  ]
  const maxAxis = computeScoreAxis(runs, 'max')
  assert.equal(maxAxis.ready, true)
  assert.equal(maxAxis.min, 4090)
  assert.equal(maxAxis.max, 4760)
  assert.equal(maxAxis.bestMedian, 4530)

  const minAxis = computeScoreAxis(runs, 'min')
  assert.equal(minAxis.bestMedian, 4461)
})

test('極端な下振れ外れ値があっても全体の軸が潰れないようクリップする', () => {
  const runs = [
    { case_count: 10, min_score: 4200, q1_score: 4400, median_score: 4500, q3_score: 4600, max_score: 4700 },
    { case_count: 10, min_score: 100, q1_score: 4100, median_score: 4300, q3_score: 4450, max_score: 4550 }
  ]
  const axis = computeScoreAxis(runs, 'max')
  assert.equal(axis.ready, true)
  assert.ok(axis.min > 100, `expected outlier min to be clipped, got ${axis.min}`)
  assert.ok(axis.min < 4100, `expected axis min below minQ1, got ${axis.min}`)
  assert.equal(axis.max, 4700)
})

test('スコアのないRunは無視して空状態を返す', () => {
  const axis = computeScoreAxis([{ case_count: 0 }], 'max')
  assert.equal(axis.ready, false)
  assert.equal(axis.bestMedian, null)
})
