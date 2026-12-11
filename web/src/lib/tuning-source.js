/**
 * ソース選択が変わったら、その選択で始めた通信の結果とエラーを破棄する。
 * @template T
 * @param {AbortSignal} signal
 * @param {() => Promise<T>} load
 * @param {(value: T) => void} apply
 */
export async function applyToSelectedSource(signal, load, apply) {
  try {
    const result = await load()
    if (!signal.aborted) apply(result)
  } catch (error) {
    if (!signal.aborted) throw error
  }
}
