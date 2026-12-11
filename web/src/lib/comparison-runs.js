/**
 * @param {import('./types').Run[]} runs
 * @param {string} runA
 * @param {string} runB
 */
export function selectComparisonRuns(runs, runA, runB) {
  const ids = runs.map(run => run.id)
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
  if (runs.length < 2) return '比較には2件のRunが必要です。'
  if (!runs.some(run => run.id === runA) || !runs.some(run => run.id === runB)) {
    return 'Run A と Run B を選択してください。'
  }
  return ''
}
