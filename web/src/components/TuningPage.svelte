<script lang="ts">
  import { onMount } from 'svelte'
  import { errorMessage, requestJSON } from '../lib/api'
  import { applyToSelectedSource } from '../lib/tuning-source.js'
  import { mergeTrialHistory, trialHistoryLimit, trialHistoryOffset } from '../lib/tuning-history.js'
  import type { TuneParameter, TuneScan, TuneStudy, TuneTrial, TuneEnvironment, TuneDetail } from '../lib/tuning'
  import AppleSelect from './AppleSelect.svelte'
  import type { WorkerNode, WorkersState } from '../lib/types'
  export let solvers: string[] = []
  export let workersState: WorkersState | null = null
  let inputDirectories: string[] = [], inputsLoading = false
  export let objective = 'max'
  export let onOpenRun: (id: string) => void = () => {}
  export let onCompare: (a: string, b: string) => Promise<void> = async () => {}

  let solver = '', inputDir = '', trials = 100, threads = 0, timeoutMS = 0, seed = 42
  let includeLocal = true, timeScaling = false
  let selectedWorkerIDs: string[] = []
  let defaultsLoaded = false
  $: if (workersState && !defaultsLoaded) {
    timeScaling = workersState.settings.time_scaling
    defaultsLoaded = true
  }
  $: enabledWorkers = workersState?.workers.filter(worker => worker.enabled) ?? []
  $: workerIDs = enabledWorkers.filter(worker => selectedWorkerIDs.includes(worker.id)).map(worker => worker.id)
  $: distributed = workerIDs.length > 0
  $: noExecutionTarget = !includeLocal && !distributed
  let scan: TuneScan | null = null, parameters: TuneParameter[] = [], environment: TuneEnvironment | null = null
  let studies: TuneStudy[] = [], detail: TuneDetail | null = null, rows: TuneTrial[] = [], history: TuneTrial[] = []
  let message = '', busy = false, page = 0, additional = 0
  let events: EventSource | null = null, destroyed = false
  let refreshRequest: AbortController | null = null
  $: refreshing = refreshRequest !== null
  let sourceSelection = new AbortController()
  let selectedTrial: number | null = null
  let selectedStudyID = ""
  let previousParameters: TuneParameter[] = [], caseCount: number | null = null, countInput = ""
  $: if (inputDir && inputDir !== countInput) { countInput = inputDir; const requested = inputDir; caseCount=null; void requestJSON<{count:number}>(`/api/tuning/input-count?input_dir=${encodeURIComponent(requested)}`).then(r => { if(inputDir===requested) caseCount=r.count }).catch(e=>message=errorMessage(e)) }
  $: if (!solver && solvers.length) solver = solvers[0]
  $: if (!inputDir && inputDirectories.length) inputDir = inputDirectories[0]
  $: solverOptions = solvers.map((path) => ({ value: path, label: path }))
  $: inputDirOptions = inputDirectories.map((path) => ({ value: path, label: path }))
  $: studyOptions = studies.map((s) => ({ value: s.id, label: s.id, description: states[s.status] ?? s.status }))
  $: incomplete = parameters.length === 0 || !parameters.some(p => p.enabled) || parameters.some(p => p.enabled && (p.low == null || p.high == null || !Number.isFinite(p.low) || !Number.isFinite(p.high) || p.low > p.high))
  $: baseline = detail?.study.baseline_value ?? null
  $: bestIsBaseline = Boolean(detail?.study.best_run && detail.study.best_run === detail.study.baseline_run)
  $: values = [...history.filter(t => t.value !== null && t.status === 'COMPLETE').map(t => t.value!), ...(baseline === null ? [] : [baseline])]
  $: lo = values.length ? Math.min(...values) : 0
  $: hi = values.length ? Math.max(...values) : 1
  $: chartCount = Math.max(1, ...history.map(t => t.number + 1))
  $: chartPoints = history.filter(t => t.value !== null && t.status === 'COMPLETE').map(t => ({ x: 35 + (t.number + 1) / chartCount * 710, y: 155 - ((t.value! - lo) / (hi - lo || 1)) * 130, trial: t }))
  $: bestLine = buildBestLine(history, baseline)
  $: active = detail?.active ?? false
  const states: Record<string, string> = { preparing: '準備・デフォルト値を評価中', running: '候補を評価中', stopping: '停止処理中', paused: '一時停止', completed: '完了', failed: '失敗', COMPLETE: '成功', FAIL: '失敗', RUNNING: '評価中', cancelled: '中断' }
  const mb = (bytes: number) => `${(bytes / 1e6).toFixed(1)} MB`
  const number = (value: number | null | undefined) => value == null ? '—' : value.toLocaleString(undefined, { maximumSignificantDigits: 7 })
  function buildBestLine(items: TuneTrial[], base: number | null) {
    let best = base; const points: string[] = []; const count = Math.max(1,...items.map(t => t.number+1))
    const direction = detail?.manifest.prepared.config.File.project.objective ?? objective
    items.forEach(t => { if (t.status === 'COMPLETE' && t.value !== null) best = best === null ? t.value : direction === 'min' ? Math.min(best, t.value) : Math.max(best, t.value)
      if (best !== null) points.push(`${35 + (t.number + 1) / count * 710},${155 - (best - lo) / (hi - lo || 1) * 130}`)
    }); return points.join(' ')
  }
  async function post<T>(path: string, body: unknown = {}, signal?: AbortSignal): Promise<T> { return requestJSON<T>(`/api/tuning/${path}`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), signal }) }
  async function action(fn: () => Promise<void>) { if (busy) return; busy = true; message = ''; try { await fn() } catch (e) { message = errorMessage(e) } finally { busy = false } }
  async function loadInputDirectories() {
    inputsLoading = true
    try {
      const response = await requestJSON<{ input_directories: string[] }>('/api/tuning/input-directories')
      inputDirectories = response.input_directories
      countInput = ''
      if (!inputDirectories.includes(inputDir)) inputDir = inputDirectories[0] ?? ''
    } finally { inputsLoading = false }
  }
  async function loadStudies() { studies = await requestJSON<TuneStudy[]>('/api/tuning/studies') }
  function selectSolver(value: string) {
    sourceSelection.abort()
    sourceSelection = new AbortController()
    solver = value
    scan = null
    previousParameters = []
    parameters = []
    message = ''
  }

  async function detect() {
    const signal = sourceSelection.signal
    await action(() => applyToSelectedSource(signal,
      () => post<{ scan: TuneScan; profile: TuneParameter[] | null; previous_profile: { parameters: TuneParameter[] } | null }>('scan', { solver }, signal),
      response => {
        scan = response.scan
        previousParameters = response.previous_profile?.parameters ?? []
        parameters = structuredClone(response.profile ?? response.scan.parameters)
        message = response.profile ? 'このソースと一致する保存プロファイルを適用しました。' : 'コメントから検出しました。探索範囲を確認してください。'
      }
    ))
  }
  async function setup() { await action(async () => { environment = await post<TuneEnvironment>('environment/setup'); message = '専用環境の準備ができました。' }) }
  async function saveProfile() {
    const signal = sourceSelection.signal
    await action(() => applyToSelectedSource(signal,
      () => requestJSON<TuneParameter[]>('/api/tuning/profiles', {
        method: 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ solver, hash: scan?.hash, parameters }), signal
      }),
      saved => {
        parameters = saved
        message = 'このソース用の探索設定を保存しました。'
      }
    ))
  }
  function studyTargets(request: TuneDetail['manifest']['request'], workers: WorkerNode[]) {
    if (!request.distributed) return 'ローカル'
    if (!request.worker_ids?.length) return '分散実行（登録設定）'
    const targets = request.worker_ids.map(id => workers.find(worker => worker.id === id)?.name || id)
    if (request.include_local === true) targets.unshift('ローカル')
    return targets.join('、')
  }

  async function start() {
    if (noExecutionTarget) return
    await action(async () => {
      const study = await post<TuneStudy>('studies', {
        solver, input_dir: inputDir, source_hash: scan?.hash, parameters, trials,
        threads: includeLocal ? threads : 0, timeout_ms: timeoutMS, seed,
        distributed,
        ...(distributed && { worker_ids: workerIDs, include_local: includeLocal, time_scaling: timeScaling })
      })
      await loadStudies()
      await selectStudy(study.id)
    })
  }
  async function refresh(id: string) {
    if (refreshRequest || id !== selectedStudyID || destroyed) return
    const request = new AbortController()
    refreshRequest = request
    const options = { signal: request.signal }
    const path = `/api/tuning/studies/${encodeURIComponent(id)}`
    try {
      const [incoming, trials] = await Promise.all([
        requestJSON<TuneDetail>(path, options),
        requestJSON<TuneTrial[]>(`${path}/trials?offset=${page * 50}&limit=50`, options)
      ])
      if (request.signal.aborted) return
      detail = incoming
      rows = trials
      studies = studies.map(study => study.id === id ? incoming.study : study)
      if (environment?.available && !environment.ready) {
        environment = await requestJSON<TuneEnvironment>('/api/tuning/environment', options)
      }
      const count = incoming.study.completed + incoming.study.failed
      if (history.length > count) history = []
      for (let offset = trialHistoryOffset(history.length, count); offset < count;) {
        const incomingTrials = await requestJSON<TuneTrial[]>(`${path}/trials?offset=${offset}&limit=${trialHistoryLimit(offset, count)}`, options)
        if (request.signal.aborted || incomingTrials.length === 0) break
        history = mergeTrialHistory(history, incomingTrials, offset)
        offset += incomingTrials.length
      }
    } catch (error) {
      if (!request.signal.aborted) throw error
    } finally {
      if (refreshRequest === request) refreshRequest = null
    }
  }

  function clearStudy() {
    events?.close()
    events = null
    refreshRequest?.abort()
    refreshRequest = null
    selectedStudyID = ''
    detail = null
    rows = []
    history = []
    page = 0
    selectedTrial = null
    additional = 0
  }

  async function selectStudy(id: string) {
    clearStudy()
    selectedStudyID = id
    try {
      await refresh(id)
    } catch (error) {
      if (selectedStudyID === id) clearStudy()
      throw error
    }
    if (destroyed || selectedStudyID !== id) return
    events = new EventSource(`/api/tuning/studies/${encodeURIComponent(id)}/events`)
    const refreshSelected = () => { void refresh(id).catch(e => message = errorMessage(e)) }
    events.onopen = refreshSelected
    events.addEventListener('status', refreshSelected)
  }
  async function stop(immediate: boolean) { if (!detail) return; await action(async () => { await post(`studies/${detail!.study.id}/${immediate ? 'cancel' : 'pause'}`); message = immediate ? '評価を中断しています。' : '現在の候補の評価後に停止します。' }) }
  async function resume() { if (!detail) return; await action(async () => { await post(`studies/${detail!.study.id}/resume`, { additional_trials: additional }); additional = 0; await refresh(detail!.study.id) }) }
  async function exportSource() { if (!detail) return; await action(async () => { const result = await post<{ path: string; source: string }>(`studies/${detail!.study.id}/export`, { number: selectedTrial }); const url = URL.createObjectURL(new Blob([result.source], { type: 'text/plain;charset=utf-8' })); const a = document.createElement('a'); a.href = url; a.download = result.path.split('/').pop() ?? 'main.best.cpp'; a.click(); URL.revokeObjectURL(url); message = `保存しました: ${result.path}` }) }
  async function deleteStudy() { if (!detail || active) return; const id = detail.study.id; if (!confirm(`Study ${id} を削除します。関連Runを含む約 ${mb(detail.usage_bytes)} を解放します。この操作は取り消せません。`)) return; await action(async () => { await requestJSON(`/api/tuning/studies/${id}`, { method: 'DELETE' }); clearStudy(); await loadStudies(); message = `Study ${id} を削除しました。` }) }
  onMount(() => { void Promise.all([loadStudies(), loadInputDirectories(), requestJSON<TuneEnvironment>('/api/tuning/environment').then(v => environment = v)]).catch(e => message = errorMessage(e)); return () => { destroyed = true; events?.close(); refreshRequest?.abort(); sourceSelection.abort() } })
</script>

<div class="tuning">
  {#if message}<p class="notice" role="status">{message}</p>{/if}
  <details class="environment">
    <summary>専用Python・Optuna：{environment?.available ? environment.ready ? '準備済み' : '同梱済み（初回利用時に自動展開）' : '未同梱の開発ビルド'}</summary>
    {#if environment?.available}
      <p>Python {environment.python} / Optuna {environment.optuna} を同梱しています。追加インストール・ダウンロードは不要です。システムのPython設定は変更しません。</p>
      <p>同梱データ {mb(environment.compressed_bytes)} ＋ 展開後 {mb(environment.unpacked_bytes)}。実行結果の容量は別途増えます。</p>
      <p class="path">保存先：{environment.path}</p>
      <p>専用環境の削除はGUIを終了して <code>ahc-plaza tune clean-runtime</code>。探索履歴は残ります。</p>
      <button disabled={busy || active} onclick={setup}>{busy ? '準備中…' : '専用環境を確認・展開'}</button>
    {:else}<p>配布版を利用するか、開発環境で <code>make build</code> を実行してください。通常のRunはそのまま利用できます。</p>{/if}
  </details>

  <section>
    <h2>新しいチューニング</h2>
    <p>チューニングしたいパラメータの行に <code>// @tune (下限値) (上限値) step=(刻み)</code> のコメントをつけてください</p>
    <div class="fields">
      <div class="select-field"><span class="select-label">ソース</span><AppleSelect ariaLabel="ソース" value={solver} options={solverOptions} placeholder="選択してください" onChange={selectSolver} /></div>
      <div class="select-field"><span class="select-label">入力セット</span><AppleSelect ariaLabel="入力セット" bind:value={inputDir} options={inputDirOptions} placeholder="選択してください" /></div>
      <button disabled={busy || inputsLoading} onclick={() => action(loadInputDirectories)}>入力セットを再読込</button>
      <button disabled={busy || !solver} onclick={detect}>パラメータを検出</button>
    </div>
    {#if !inputsLoading && inputDirectories.length === 0}<p>入力セットがありません。例：<code>ahc-plaza/inputs/train/0000.txt</code> を用意して再読込してください。</p>{/if}
    {#if scan}
      {#if previousParameters.length}<details open><summary>前回の保存時からソースが変更されています。以前の範囲は自動適用していません。</summary><div class="table-scroll"><table><thead><tr><th>名前</th><th>以前の宣言</th><th>現在の宣言</th><th>以前の範囲</th></tr></thead><tbody>{#each previousParameters as old}<tr><td>{old.name}</td><td>{old.type} = {old.token}</td><td>{scan.parameters.find(p=>p.name===old.name)?.token ?? '見つかりません'}</td><td>{old.low} ～ {old.high}</td></tr>{/each}</tbody></table></div></details>{/if}
      <div class="table-scroll"><table><thead><tr><th>探索</th><th>名前・型</th><th>デフォルト値</th><th>下限</th><th>上限</th><th>刻み</th><th>対数</th></tr></thead><tbody>
        {#each parameters as p}<tr><td><input type="checkbox" aria-label={`${p.name}を探索`} bind:checked={p.enabled} /></td><td><button class="link" onclick={() => { const line = document.getElementById(`tune-source-${p.line}`); const block = line?.closest("details"); if (block) block.open = true; line?.scrollIntoView({ block: "center" }) }}>{p.name}</button><small>{p.type} ({p.line}行)</small></td><td>{number(p.current)}</td>
          <td><input type="number" step="any" aria-label={`${p.name}の下限`} value={p.low ?? ''} oninput={e => { p.low = e.currentTarget.value === '' ? null : +e.currentTarget.value; parameters = parameters }} /></td>
          <td><input type="number" step="any" aria-label={`${p.name}の上限`} value={p.high ?? ''} oninput={e => { p.high = e.currentTarget.value === '' ? null : +e.currentTarget.value; parameters = parameters }} /></td>
          <td><input type="number" step="any" aria-label={`${p.name}の刻み`} disabled={p.log} value={p.step ?? ''} oninput={e => { p.step = e.currentTarget.value === '' ? null : +e.currentTarget.value; parameters = parameters }} /></td>
          <td><input type="checkbox" aria-label={`${p.name}を対数探索`} bind:checked={p.log} onchange={() => { if (p.log) p.step = null; parameters = parameters }} /></td></tr>{/each}
      </tbody></table></div>
      <div class="actions"><button disabled={busy || incomplete} onclick={saveProfile}>探索設定を保存</button><button onclick={() => parameters = structuredClone(scan!.parameters)}>コメントの設定に戻す</button></div>
      <details><summary>検出したソース</summary><pre>{#each scan.source.split('\n') as line, i}<span id={`tune-source-${i + 1}`} class:annotated={parameters.some(p => p.line === i + 1)}>{i + 1}  {line}{'\n'}</span>{/each}</pre></details>
    {/if}
    <div class="fields"><label>試行回数<input type="number" min="1" max="10000" bind:value={trials} /></label><p>目的：{objective === 'min' ? '最小化' : '最大化'}</p></div>
    <fieldset class="execution-targets" disabled={busy}>
      <legend>ケースの実行先</legend>
      <div class="targets">
        <label class="inline-check"><input type="checkbox" bind:checked={includeLocal} /> ローカル</label>
        {#each enabledWorkers as worker (worker.id)}
          <label class="inline-check" title={worker.url}><input type="checkbox" bind:group={selectedWorkerIDs} value={worker.id} /> {worker.name || worker.id}</label>
        {/each}
      </div>
      {#if workersState && !enabledWorkers.length}<small>リモートは「計算資源」で追加・有効化できます。</small>{/if}
      {#if noExecutionTarget}<small role="status">実行先を1つ以上選んでください。</small>{/if}
    </fieldset>
    <details>
      <summary>詳細設定</summary>
      <div class="fields">
        {#if includeLocal}<label>ローカルのケース並列数（0＝自動）<input type="number" min="0" max="256" bind:value={threads} /></label>{/if}
        <label>タイムアウト(ミリ秒)（0＝設定値）<input type="number" min="0" bind:value={timeoutMS} /></label>
        <label>Optuna seed<input type="number" min="0" bind:value={seed} /></label>
        {#if distributed}<label class="inline-check"><input type="checkbox" bind:checked={timeScaling} /> 速度比で時間補正</label>{/if}
      </div>
    </details>
    <button class="primary" disabled={busy || detail?.can_launch === false || incomplete || !environment?.available || !inputDir || !trials || caseCount === 0 || noExecutionTarget} onclick={start}>{busy ? '準備中…' : 'チューニングを開始'}</button>
  </section>

  <section><div class="heading"><h2>保存したチューニング</h2><button onclick={() => action(loadStudies)}>一覧を更新</button></div>
    <div class="select-field"><span class="select-label">Study</span><AppleSelect ariaLabel="Study" value={selectedStudyID} disabled={busy} options={studyOptions} placeholder="選択してください" onChange={(nextID) => action(() => selectStudy(nextID))} /></div>
  </section>
  {#if detail}
    <section>
      <div class="heading"><h2>{states[detail.study.status] ?? detail.study.status}</h2><span>{detail.study.completed + detail.study.failed} / {detail.study.trials}候補</span></div>
      {#if detail.study.error}<p class="notice">{detail.study.error}</p>{#if detail.worker_log}<details><summary>Optunaのログ</summary><pre>{detail.worker_log}</pre></details>{/if}{/if}
      <div class="study-summary"><span>成功 {detail.study.completed}</span><span>失敗 {detail.study.failed}</span><span>経過 {Math.round(detail.study.elapsed)}秒</span><span>使用容量 {mb(detail.usage_bytes)}</span></div>
      <p>推定残り時間：{detail.study.completed + detail.study.failed > 0 ? `${Math.ceil(detail.study.elapsed / (detail.study.completed + detail.study.failed + 1) * Math.max(0, detail.study.trials - detail.study.completed - detail.study.failed))}秒（ビルドを含む概算）` : "デフォルト値の評価後に算出"}</p>
      <p>実行先：{studyTargets(detail.manifest.request, workersState?.workers ?? [])}</p>
      <p>固定条件：{detail.manifest.request.solver} / {detail.manifest.request.input_dir} / {detail.manifest.prepared.inputs.length}ケース{#if !detail.manifest.request.distributed || detail.manifest.request.include_local} / ローカル並列 {detail.manifest.request.threads}{/if} / {detail.manifest.request.timeout_ms} ms</p>
      <div class="metrics"><div>デフォルト値<strong>{number(detail.study.baseline_value)}</strong></div><div>{detail.study.best_run === detail.study.baseline_run ? '最良値' : '最良値'}<strong>{number(detail.study.best_value)}</strong></div><div>デフォルト値との差<strong>{baseline !== null && detail.study.best_value !== null ? number(detail.study.best_value - baseline) : '—'}</strong></div></div>
      <div class="actions">{#if active}<button disabled={busy} onclick={() => stop(false)}>候補の終了後に一時停止</button><button disabled={busy} onclick={() => stop(true)}>今すぐ停止</button>{:else}<label>追加試行数<input type="number" min="0" max="10000" bind:value={additional} /></label><button disabled={busy || !detail.can_launch} title={detail.can_launch ? undefined : '別のStudyが実行中です'} onclick={resume}>保存したソースで再開</button>{/if}</div>
      {#if chartPoints.length}<figure><svg viewBox="0 0 780 190" role="img" aria-label="候補の目的値と最良値の推移"><line x1="35" y1="155" x2="745" y2="155" stroke="currentColor" opacity=".25" /><text x="35" y="16">{number(hi)}</text><text x="35" y="180">{number(lo)}</text><polyline points={bestLine} fill="none" stroke="var(--selection, #586f55)" stroke-width="2" />{#each chartPoints as p}<circle cx={p.x} cy={p.y} r="3" fill="currentColor"><title>Trial {p.trial.number}: {p.trial.value}</title></circle>{/each}</svg><figcaption>点：各候補の生スコア平均 ／ 線：それまでの最良値。失敗は数値に含めません。</figcaption></figure>{/if}
      <div class="table-scroll"><table><thead><tr><th>Trial</th><th>状態</th><th>目的値</th><th>パラメータ</th><th>Run・失敗理由</th></tr></thead><tbody>{#each rows as t}<tr><td>{t.number}</td><td>{states[t.status] ?? t.status}</td><td>{number(t.value)}</td><td><code>{JSON.stringify(t.params)}</code></td><td><div class="trial-actions">{#if t.run_id}<button class="link" onclick={() => onOpenRun(t.run_id)}>Runの詳細</button>{/if}{#if t.status === 'COMPLETE'}<button onclick={() => selectedTrial = t.number}>選択</button>{/if}</div>{#if t.reason}<p class="trial-reason">{t.reason}</p>{/if}</td></tr>{/each}</tbody></table></div>
      <div class="actions"><button disabled={page === 0 || refreshing} onclick={() => { page--; void refresh(detail!.study.id).catch(e => message = errorMessage(e)) }}>前へ</button><span>{page + 1}ページ</span><button disabled={rows.length < 50 || refreshing} onclick={() => { page++; void refresh(detail!.study.id).catch(e => message = errorMessage(e)) }}>次へ</button></div>
      <p>選択中：{selectedTrial === null ? 'デフォルト値を含めた最良候補' : `Trial ${selectedTrial}`}</p>
      <div class="actions"><button onclick={() => selectedTrial = null}>最良候補を選択</button><button disabled={busy || detail.study.best_value === null} onclick={exportSource}>値を入れたC++を保存</button><button disabled={busy || !detail.study.baseline_run || !detail.study.best_run || bestIsBaseline} aria-describedby={bestIsBaseline ? 'best-is-baseline' : undefined} onclick={() => action(() => onCompare(detail!.study.baseline_run, detail!.study.best_run))}>デフォルト値と最良候補を比較</button></div>
      {#if bestIsBaseline}<p id="best-is-baseline">デフォルト値のRunが最良候補です。</p>{/if}
      <div class="actions"><button disabled={busy || active} onclick={deleteStudy}>このStudyを削除</button></div>
    </section>
  {/if}
</div>

<style>
  .tuning { max-width: 1180px; margin: 0 auto; display: grid; gap: 24px; }
  .study-summary { display: flex; flex-wrap: wrap; gap: 14px; font-size: 13px; color: var(--graphite-soft); }
  section, .environment { border: 1px solid var(--rule); border-radius: 12px; padding: 22px; background: var(--paper); box-shadow: 0 1px 2px rgba(28, 32, 36, .04); }
  h2 { margin: 0 0 12px; font-size: 18px; }
  p { color: var(--pencil); font-size: 13px; line-height: 1.7; overflow-wrap: anywhere; }
  label, .select-field { display: grid; gap: 7px; font-size: 12px; min-width: 0; }
  input:not([type=checkbox]) { padding: 8px 11px; border: 1px solid var(--rule-strong); border-radius: var(--radius-control); background: var(--paper); color: var(--graphite); min-width: 0; width: 100%; box-sizing: border-box; }
  .fields, .actions, .heading { display: flex; flex-wrap: wrap; gap: 14px; align-items: end; margin: 16px 0; }
  .fields label, .fields .select-field { flex: 1 1 200px; } .heading { justify-content: space-between; align-items: center; }
  .execution-targets { min-width: 0; margin: 16px 0; padding: 0; border: 0; }
  .execution-targets legend { margin-bottom: 7px; padding: 0; font-size: 12px; }
  .targets { display: flex; flex-wrap: wrap; gap: 8px 20px; }
  .execution-targets small { display: block; margin-top: 6px; color: var(--pencil); }
  .inline-check { display: flex !important; align-items: center; gap: 10px; flex: 0 1 auto !important; cursor: pointer; }
  button { padding: 8px 13px; border: 1px solid var(--rule-strong); border-radius: var(--radius-control); background: var(--paper-shade); color: var(--graphite); font-size: 12px; }
  button:hover:not(:disabled) { background: #fff; border-color: color-mix(in srgb, var(--selection) 48%, var(--rule-strong)); transform: translateY(-1px); }
  button:active:not(:disabled) { transform: scale(0.965); }
  input[type=checkbox] { width: 16px; height: 16px; min-height: 16px; padding: 0; margin: 0; }
  button:disabled { opacity: .48; }
  .primary {
    background: linear-gradient(180deg, color-mix(in srgb, var(--graphite) 90%, #fff) 0%, var(--graphite) 100%);
    border-color: transparent;
    color: var(--paper);
    padding: 11px 20px;
    box-shadow: inset 0 1px 0 rgba(255, 255, 255, .18), 0 3px 10px -4px rgba(28, 32, 36, .35);
  }
  .primary:hover:not(:disabled) { background: #111417; border-color: transparent; }
  .trial-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 12px; }
  .trial-actions button { flex: 0 0 auto; white-space: nowrap; }
  .trial-reason { margin: 8px 0 0; }
  .link { border: 0; background: none; padding: 2px 0; text-decoration: underline; }
  details { margin: 14px 0; } summary { cursor: pointer; font-size: 13px; } .table-scroll { overflow-x: auto; }
  table { width: 100%; border-collapse: collapse; font-size: 12px; } td, th { text-align: left; padding: 9px; border-bottom: 1px solid var(--rule); } td input[type=number] { min-width: 95px; }
  small { display: block; color: var(--pencil); margin-top: 4px; } pre { overflow: auto; max-height: 350px; font: 12px/1.6 var(--mono); padding: 12px; background: var(--paper-shade); } .annotated { background: #ddddaa44; }
  .metrics { display: flex; flex-wrap: wrap; gap: 30px; margin: 22px 0; font-size: 12px; } strong { display: block; font: 24px var(--mono); margin-top: 8px; }
  figure { margin: 20px 0; } svg { width: 100%; max-height: 240px; } svg text { font-size: 11px; fill: currentColor; } figcaption { font-size: 11px; color: var(--pencil); }
  @media(max-width: 650px) { section, .environment { padding: 14px; } .fields { display: grid; grid-template-columns: 1fr; } }
</style>
