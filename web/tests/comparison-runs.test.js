import assert from 'node:assert/strict'
import test from 'node:test'
import { comparisonPairHint, hasRunScores, isComparableRun, selectComparisonRuns } from '../src/lib/comparison-runs.js'

const run = id => ({ id, status: 'succeeded', case_count: 1, average_score: 10 })
const older = run('older')
const newer = run('newer')
const latest = run('latest')

test('履歴が空の状態から2本実行すると新しいRunと古いRunを選ぶ', () => {
  const empty = selectComparisonRuns([], '', '')
  const first = selectComparisonRuns([older], empty.a, empty.b)
  assert.ok(comparisonPairHint([older], first.a, first.b))
  assert.deepEqual(selectComparisonRuns([newer, older], first.a, first.b), { a: newer.id, b: older.id })
})

test('履歴更新で有効な手動の組み合わせとA/Bの向きを保持する', () => {
  const runs = [latest, newer, older]
  assert.deepEqual(selectComparisonRuns(runs, older.id, newer.id), { a: older.id, b: newer.id })
  assert.deepEqual(selectComparisonRuns(runs, 'missing', latest.id), { a: newer.id, b: latest.id })
})

test('比較の指定がない間は新しいRunの完了に合わせて直近2件を選ぶ', () => {
  assert.deepEqual(selectComparisonRuns([newer, older]), { a: newer.id, b: older.id })
  assert.deepEqual(selectComparisonRuns([latest, newer, older]), { a: latest.id, b: newer.id })
})

test('同じRun、未選択、一覧にないRunは比較できない', () => {
  const runs = [newer, older]
  assert.match(comparisonPairHint(runs, newer.id, newer.id), /異なるRun/)
  assert.ok(comparisonPairHint(runs, '', older.id))
  assert.ok(comparisonPairHint(runs, newer.id, 'missing'))
  assert.equal(comparisonPairHint(runs, newer.id, older.id), '')
})

test('失敗とスコア未記録を飛ばし、0点や負のスコアも比較できる', () => {
  const failed = { ...run('failed'), status: 'failed', case_count: 0, average_score: 0 }
  const empty = { ...run('empty'), case_count: 0 }
  const zero = { ...newer, average_score: 0 }
  const partial = { ...older, status: 'partial', average_score: -2 }
  const history = [failed, empty, zero, partial]
  assert.equal(hasRunScores(failed), false)
  assert.equal(hasRunScores(zero), true)
  assert.deepEqual(selectComparisonRuns(history, failed.id, ''), { a: zero.id, b: partial.id })
  assert.equal(comparisonPairHint(history, zero.id, partial.id), '')
  assert.ok(comparisonPairHint(history, zero.id, failed.id))
  assert.match(comparisonPairHint([empty, zero], '', ''), /現在1件/)
})

test('未確定のRun、失敗Run、集計値が欠けたRunを選択候補から外す', () => {
  for (const status of ['queued', 'running', 'failed']) {
    assert.equal(isComparableRun({ ...newer, status }), false)
  }
  assert.equal(isComparableRun({ ...newer, average_score: undefined }), false)
  assert.equal(isComparableRun({ ...newer, case_count: undefined }), false)
})
