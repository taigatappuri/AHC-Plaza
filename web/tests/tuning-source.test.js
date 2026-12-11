import test from 'node:test'
import assert from 'node:assert/strict'
import { applyToSelectedSource } from '../src/lib/tuning-source.js'

test('ソース切り替え後に遅着した検出結果は新しいパラメータを上書きしない', async () => {
  const previous = new AbortController()
  const current = new AbortController()
  let parameters
  const delayed = Promise.withResolvers()
  const apply = result => { parameters = result }
  const pending = applyToSelectedSource(previous.signal, () => delayed.promise, apply)
  previous.abort()
  await applyToSelectedSource(current.signal, async () => ['B'], apply)
  delayed.resolve(['A'])
  await pending
  assert.deepEqual(parameters, ['B'])
})

test('選択中のソースに限って検出とプロファイル保存のエラーを表示する', async () => {
  const selection = new AbortController()
  const fail = async () => { throw new Error('読み込み失敗') }
  await assert.rejects(applyToSelectedSource(selection.signal, fail, assert.fail), /読み込み失敗/)
  const pending = applyToSelectedSource(selection.signal, fail, assert.fail)
  selection.abort()
  await pending
})
