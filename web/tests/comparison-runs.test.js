import assert from 'node:assert/strict'
import test from 'node:test'
import { comparisonPairHint, selectComparisonRuns } from '../src/lib/comparison-runs.js'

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

test('同じRun、未選択、一覧にないRunは比較できない', () => {
  const runs = [newer, older]
  assert.match(comparisonPairHint(runs, newer.id, newer.id), /異なるRun/)
  assert.ok(comparisonPairHint(runs, '', older.id))
  assert.ok(comparisonPairHint(runs, newer.id, 'missing'))
  assert.equal(comparisonPairHint(runs, newer.id, older.id), '')
})
