<script lang="ts">
  import { onMount } from 'svelte'
  import { errorMessage, requestJSON } from '../lib/api'
  import { applyToSelectedSource } from '../lib/tuning-source.js'
  import { mergeTrialHistory, trialHistoryLimit, trialHistoryOffset } from '../lib/tuning-history.js'
  import { buildBestParamSummaries, computeConvergenceStats, normalizeInRange, normalizeInRangeIfInside, sortTrials } from '../lib/tuning-analytics.js'
  import type { TuneParameter, TuneScan, TuneStudy, TuneTrial, TuneTrialProgress, TuneEnvironment, TuneDetail } from '../lib/tuning'
  import AppleSelect from './AppleSelect.svelte'
  import type { WorkerNode, WorkersState } from '../lib/types'

  export let solvers: string[] = []
  export let workersState: WorkersState | null = null
  export let objective = 'max'
  export let onOpenRun: (id: string) => void = () => {}
  export let onCompare: (a: string, b: string) => Promise<void> = async () => {}

  const trialPresets = [20, 50, 100, 200]
  const states: Record<string, string> = {
    preparing: '準備中',
    running: '評価中',
    stopping: '停止処理中',
    paused: '一時停止',
    completed: '完了',
    failed: '失敗',
    COMPLETE: '成功',
    FAIL: '失敗',
    RUNNING: '評価中',
    cancelled: '中断'
  }

  let activeTab: 'create' | 'studies' = 'create'
  let chartMode: 'trend' | 'slice' = 'trend'
  let sliceParamName = ''
  let trialSort: 'number' | 'score' = 'number'
  let envOpen = false
  let copiedBest = false
  let copyTimer: ReturnType<typeof setTimeout> | undefined

  let inputDirectories: string[] = [], inputsLoading = false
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
  let trialProgress: TuneTrialProgress | null = null
  let message = '', busy = false, page = 0, rowsPage = 0, additional = 0
  let events: EventSource | null = null, destroyed = false
  let refreshRequest: AbortController | null = null
  let pendingRefresh = false
  let sourceSelection = new AbortController()
  let selectedTrial: number | null = null
  let selectedStudyID = ''
  let hoveredTrialNumber: number | null = null
  let previousParameters: TuneParameter[] = [], caseCount: number | null = null, countInput = ''

  $: if (inputDir && inputDir !== countInput) {
    countInput = inputDir
    const requested = inputDir
    caseCount = null
    void requestJSON<{ count: number }>(`/api/tuning/input-count?input_dir=${encodeURIComponent(requested)}`)
      .then(r => { if (inputDir === requested) caseCount = r.count })
      .catch(e => message = errorMessage(e))
  }
  $: if (!solver && solvers.length) solver = solvers[0]
  $: if (!inputDir && inputDirectories.length) inputDir = inputDirectories[0]
  $: solverOptions = solvers.map((path) => ({ value: path, label: path }))
  $: inputDirOptions = inputDirectories.map((path) => ({ value: path, label: path }))
  $: anyStudyRunning = studies.some(s => s.status === 'preparing' || s.status === 'running' || s.status === 'stopping')
  $: cannotLaunch = detail?.can_launch === false || anyStudyRunning
  $: incomplete = parameters.length === 0 || !parameters.some(p => p.enabled) || parameters.some(p => p.enabled && (p.low == null || p.high == null || !Number.isFinite(p.low) || !Number.isFinite(p.high) || p.low > p.high))
  $: showEnvPill = environment !== null && (!environment.available || !environment.ready)

  $: direction = detail?.manifest.prepared.config.File.project.objective ?? objective
  $: baseline = detail?.study.baseline_value ?? null
  $: bestIsBaseline = Boolean(detail?.study.best_run && detail.study.best_run === detail.study.baseline_run)
  $: active = detail?.active ?? false

  // Best parameters & convergence stats
  $: enabledStudyParams = (detail?.manifest.parameters ?? []).filter(p => p.enabled)
  $: if (enabledStudyParams.length > 0 && !enabledStudyParams.some(p => p.name === sliceParamName)) {
    sliceParamName = enabledStudyParams[0].name
  }
  $: bestParamSummaries = detail
    ? buildBestParamSummaries(detail.manifest.parameters, detail.study.best_params, bestIsBaseline)
    : []
  $: convergence = detail
    ? computeConvergenceStats(history, baseline, direction, detail.study.elapsed, detail.study.completed, detail.study.failed)
    : { lastBestTrial: null, stagnantTrials: 0, avgSecondsPerTrial: null }

  // Chart calculations (Apple Stocks / Health style)
  const chartW = 760
  const chartH = 220
  const padL = 68
  const padR = 18
  const padT = 18
  const padB = 28
  const plotW = chartW - padL - padR
  const plotH = chartH - padT - padB

  $: completeHistory = history.filter(t => t.value !== null && t.status === 'COMPLETE')
  $: values = [...completeHistory.map(t => t.value!), ...(baseline === null ? [] : [baseline])]
  $: rawLo = values.length ? Math.min(...values) : 0
  $: rawHi = values.length ? Math.max(...values) : 1
  $: yPad = rawHi === rawLo ? (Math.abs(rawHi) * 0.08 || 1) : (rawHi - rawLo) * 0.1
  $: lo = rawLo - yPad
  $: hi = rawHi + yPad
  $: chartCount = Math.max(1, ...history.map(t => t.number + 1))
  const toChartX = (trialNum: number, count: number) => padL + ((trialNum + 0.5) / count) * plotW
  const toChartY = (val: number, minV: number, maxV: number) => padT + plotH - ((val - minV) / (maxV - minV || 1)) * plotH

  $: trendPoints = completeHistory.map((t) => ({
    x: toChartX(t.number, chartCount),
    y: toChartY(t.value!, lo, hi),
    trial: t
  }))
  $: bestSeries = buildBestSeries(history, baseline, direction, chartCount, lo, hi)
  $: bestLine = bestSeries.map((pt) => `${pt.x},${pt.y}`).join(' ')
  $: bestArea = bestSeries.length > 0
    ? `${bestSeries[0].x},${padT + plotH} ${bestLine} ${bestSeries[bestSeries.length - 1].x},${padT + plotH}`
    : ''
  $: baselineY = baseline !== null ? toChartY(baseline, lo, hi) : null
  $: yTicks = [0, 0.33, 0.67, 1].map((ratio) => ({
    y: padT + plotH * ratio,
    value: hi - (hi - lo) * ratio
  }))

  // Slice plot calculations
  $: activeSliceParam = enabledStudyParams.find(p => p.name === sliceParamName) ?? null
  $: sliceRawVals = activeSliceParam
    ? completeHistory.map(t => t.params[activeSliceParam.name]).filter((v): v is number => typeof v === 'number' && Number.isFinite(v))
    : []
  $: sliceMinX = activeSliceParam && activeSliceParam.low !== null
    ? activeSliceParam.low
    : (sliceRawVals.length ? Math.min(...sliceRawVals) : 0)
  $: sliceMaxX = activeSliceParam && activeSliceParam.high !== null
    ? activeSliceParam.high
    : (sliceRawVals.length ? Math.max(...sliceRawVals) : 1)
  $: slicePoints = activeSliceParam
    ? completeHistory
      .filter(t => typeof t.params[activeSliceParam.name] === 'number' && Number.isFinite(t.params[activeSliceParam.name]))
      .map((t) => {
        const ratio = normalizeInRange(t.params[activeSliceParam.name], sliceMinX, sliceMaxX, activeSliceParam.log)
        return {
          x: padL + ratio * plotW,
          y: toChartY(t.value!, lo, hi),
          trial: t
        }
      })
    : []
  $: sliceCurrentRatio = activeSliceParam
    ? normalizeInRangeIfInside(activeSliceParam.current, sliceMinX, sliceMaxX, activeSliceParam.log)
    : null
  $: sliceCurrentX = sliceCurrentRatio !== null ? padL + sliceCurrentRatio * plotW : null
  $: activeChartPoints = chartMode === 'slice' ? slicePoints : trendPoints
  $: hoveredPoint = hoveredTrialNumber !== null
    ? activeChartPoints.find(p => p.trial.number === hoveredTrialNumber) ?? null
    : null

  // Study progress & metrics
  $: totalDone = detail ? detail.study.completed + detail.study.failed : 0
  $: totalTarget = detail ? Math.max(1, detail.study.trials) : 1
  $: successPct = detail ? Math.min(100, (detail.study.completed / totalTarget) * 100) : 0
  $: failPct = detail ? Math.min(100 - successPct, (detail.study.failed / totalTarget) * 100) : 0
  $: etaSeconds = detail && totalDone > 0
    ? Math.ceil(detail.study.elapsed / (totalDone + 1) * Math.max(0, detail.study.trials - totalDone))
    : null
  $: deltaValue = baseline !== null && detail?.study.best_value != null
    ? detail.study.best_value - baseline
    : null
  $: deltaPct = deltaValue !== null && baseline !== null && baseline !== 0
    ? (deltaValue / Math.abs(baseline)) * 100
    : null
  $: deltaTone = deltaValue === null || deltaValue === 0
    ? 'neutral'
    : (direction === 'min' ? deltaValue < 0 : deltaValue > 0) ? 'improved' : 'worsened'
  $: liveCasePct = trialProgress && trialProgress.total_cases > 0
    ? Math.min(100, Math.round((trialProgress.completed_cases / trialProgress.total_cases) * 100))
    : 0

  // Trials table rows (number order via paginated API or score order via full history)
  $: sortedScoreHistory = trialSort === 'score' ? sortTrials(history, 'score', direction) : []
  $: displayedRows = trialSort === 'score'
    ? sortedScoreHistory.slice(page * 50, (page + 1) * 50)
    : rows
  $: hasNextPage = trialSort === 'score'
    ? (page + 1) * 50 < sortedScoreHistory.length
    : rows.length >= 50

  const mb = (bytes: number) => `${(bytes / 1e6).toFixed(1)} MB`
  const number = (value: number | null | undefined) => value == null ? '—' : value.toLocaleString(undefined, { maximumSignificantDigits: 7 })
  const compactNumber = (value: number) => {
    const abs = Math.abs(value)
    if (abs >= 1e9) return `${(value / 1e9).toFixed(2)}G`
    if (abs >= 1e6) return `${(value / 1e6).toFixed(2)}M`
    if (abs >= 1e4) return `${(value / 1e3).toFixed(1)}K`
    return value.toLocaleString(undefined, { maximumSignificantDigits: 5 })
  }
  const formatDurationSec = (seconds: number) => {
    const s = Math.max(0, Math.round(seconds))
    if (s < 60) return `${s}秒`
    const m = Math.floor(s / 60)
    const rem = s % 60
    return rem > 0 ? `${m}分${rem}秒` : `${m}分`
  }
  const formatPace = (seconds: number) => seconds < 10 ? `${seconds.toFixed(1)}秒` : `${Math.round(seconds)}秒`
  const formatParamValue = (val: unknown) => {
    if (typeof val === 'number') return val.toLocaleString(undefined, { maximumSignificantDigits: 6 })
    return String(val)
  }

  function workerSpeedText(worker: WorkerNode): string {
    if (worker.speed_factor > 0) return `ローカル比 ${worker.speed_factor.toFixed(1)}倍`
    const localBench = workersState?.settings.local_benchmark_score ?? 0
    if (worker.benchmark_score > 0 && localBench > 0) {
      return `ローカル比 ${(worker.benchmark_score / localBench).toFixed(1)}倍`
    }
    if (worker.threads > 0) return `${worker.threads}並列`
    return 'リモート'
  }

  function statusTone(status: string): string {
    switch (status) {
      case 'preparing':
      case 'running':
      case 'RUNNING':
      case 'stopping':
        return 'live'
      case 'completed':
      case 'COMPLETE':
        return 'ok'
      case 'failed':
      case 'FAIL':
        return 'err'
      default:
        return 'muted'
    }
  }

  function buildBestSeries(
    items: TuneTrial[],
    base: number | null,
    dir: string,
    count: number,
    minV: number,
    maxV: number
  ) {
    let best = base
    const pts: { x: number; y: number }[] = []
    items.forEach((t) => {
      if (t.status === 'COMPLETE' && t.value !== null) {
        best = best === null ? t.value : dir === 'min' ? Math.min(best, t.value) : Math.max(best, t.value)
      }
      if (best !== null) {
        pts.push({ x: toChartX(t.number, count), y: toChartY(best, minV, maxV) })
      }
    })
    return pts
  }

  async function copyBestParams() {
    if (!bestParamSummaries.length) return
    const text = bestParamSummaries.map(p => `${p.name} = ${formatParamValue(p.best)}`).join('\n')
    try {
      await navigator.clipboard.writeText(text)
      copiedBest = true
      if (copyTimer) clearTimeout(copyTimer)
      copyTimer = setTimeout(() => { copiedBest = false }, 1800)
    } catch {
      message = 'クリップボードへコピーできませんでした'
    }
  }

  function setTrialSort(mode: 'number' | 'score') {
    if (trialSort === mode) return
    trialSort = mode
    page = 0
    if (mode === 'number' && selectedStudyID && rowsPage !== 0) {
      void refresh(selectedStudyID, true).catch(e => message = errorMessage(e))
    }
  }

  async function post<T>(path: string, body: unknown = {}, signal?: AbortSignal): Promise<T> {
    return requestJSON<T>(`/api/tuning/${path}`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
      signal
    })
  }
  async function action(fn: () => Promise<void>) {
    if (busy) return
    busy = true
    message = ''
    try {
      await fn()
    } catch (e) {
      message = errorMessage(e)
    } finally {
      busy = false
    }
  }
  async function loadInputDirectories() {
    inputsLoading = true
    try {
      const response = await requestJSON<{ input_directories: string[] }>('/api/tuning/input-directories')
      inputDirectories = response.input_directories
      countInput = ''
      if (!inputDirectories.includes(inputDir)) inputDir = inputDirectories[0] ?? ''
    } finally {
      inputsLoading = false
    }
  }
  async function loadStudies() {
    studies = await requestJSON<TuneStudy[]>('/api/tuning/studies')
  }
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
    await action(() => applyToSelectedSource(
      signal,
      () => post<{ scan: TuneScan; profile: TuneParameter[] | null; previous_profile: { parameters: TuneParameter[] } | null }>('scan', { solver }, signal),
      response => {
        scan = response.scan
        previousParameters = response.previous_profile?.parameters ?? []
        parameters = structuredClone(response.profile ?? response.scan.parameters)
        message = response.profile ? '保存プロファイルを適用しました' : `${parameters.length}件のパラメータを検出しました`
      }
    ))
  }
  async function setup() {
    await action(async () => {
      environment = await post<TuneEnvironment>('environment/setup')
      envOpen = false
      message = '専用環境の準備が完了しました'
    })
  }
  async function saveProfile() {
    const signal = sourceSelection.signal
    await action(() => applyToSelectedSource(
      signal,
      () => requestJSON<TuneParameter[]>('/api/tuning/profiles', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ solver, hash: scan?.hash, parameters }),
        signal
      }),
      saved => {
        parameters = saved
        message = '探索設定を保存しました'
      }
    ))
  }
  function studyTargets(request: TuneDetail['manifest']['request'], workers: WorkerNode[]) {
    if (!request.distributed) return 'ローカル'
    if (!request.worker_ids?.length) return '分散実行'
    const targets = request.worker_ids.map(id => workers.find(worker => worker.id === id)?.name || id)
    if (request.include_local === true) targets.unshift('ローカル')
    return targets.join('、')
  }

  async function start() {
    if (noExecutionTarget) return
    await action(async () => {
      const study = await post<TuneStudy>('studies', {
        solver,
        input_dir: inputDir,
        source_hash: scan?.hash,
        parameters,
        trials,
        threads: includeLocal ? threads : 0,
        timeout_ms: timeoutMS,
        seed,
        distributed,
        ...(distributed && { worker_ids: workerIDs, include_local: includeLocal, time_scaling: timeScaling })
      })
      await loadStudies()
      await selectStudy(study.id)
      activeTab = 'studies'
    })
  }
  async function refresh(id: string, force = false) {
    if (id !== selectedStudyID || destroyed) return
    if (refreshRequest) {
      if (!force) {
        pendingRefresh = true
        return
      }
      refreshRequest.abort()
      refreshRequest = null
    }
    pendingRefresh = false
    const request = new AbortController()
    refreshRequest = request
    const requestedPage = page
    const options = { signal: request.signal }
    const path = `/api/tuning/studies/${encodeURIComponent(id)}`
    try {
      const [incoming, trials] = await Promise.all([
        requestJSON<TuneDetail>(path, options),
        requestJSON<TuneTrial[]>(`${path}/trials?offset=${requestedPage * 50}&limit=50`, options)
      ])
      if (request.signal.aborted) return
      detail = incoming
      trialProgress = incoming.trial_progress ?? null
      rows = trials
      rowsPage = requestedPage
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
      if (refreshRequest === request) {
        refreshRequest = null
        if (pendingRefresh && !destroyed && selectedStudyID === id) {
          pendingRefresh = false
          void refresh(id).catch(e => message = errorMessage(e))
        }
      }
    }
  }

  function clearStudy() {
    events?.close()
    events = null
    refreshRequest?.abort()
    refreshRequest = null
    pendingRefresh = false
    selectedStudyID = ''
    detail = null
    trialProgress = null
    rows = []
    history = []
    page = 0
    rowsPage = 0
    selectedTrial = null
    hoveredTrialNumber = null
    additional = 0
    trialSort = 'number'
    chartMode = 'trend'
  }

  async function selectStudy(id: string) {
    clearStudy()
    selectedStudyID = id
    try {
      await refresh(id, true)
    } catch (error) {
      if (selectedStudyID === id) clearStudy()
      throw error
    }
    if (destroyed || selectedStudyID !== id) return
    events = new EventSource(`/api/tuning/studies/${encodeURIComponent(id)}/events`)
    events.onopen = () => { void refresh(id).catch(e => message = errorMessage(e)) }
    events.addEventListener('status', (ev) => {
      if (destroyed || selectedStudyID !== id) return
      try {
        const payload = JSON.parse((ev as MessageEvent).data) as {
          study?: TuneStudy
          active?: boolean
          trial_progress?: TuneTrialProgress | null
        }
        const prevProgressRunID = trialProgress?.run_id ?? ''
        const nextProgressRunID = payload.trial_progress?.run_id ?? ''
        trialProgress = payload.trial_progress ?? null
        const prev = detail?.study
        const next = payload.study
        const needsFullRefresh = !prev || !next ||
          prev.completed !== next.completed ||
          prev.failed !== next.failed ||
          prev.status !== next.status ||
          prev.error !== next.error ||
          prev.baseline_value !== next.baseline_value ||
          prev.best_value !== next.best_value ||
          prevProgressRunID !== nextProgressRunID ||
          detail?.active !== payload.active
        if (detail && next) {
          detail = { ...detail, study: next, active: Boolean(payload.active), trial_progress: trialProgress }
          studies = studies.map(study => study.id === id ? next : study)
        }
        if (needsFullRefresh) {
          void refresh(id).catch(e => message = errorMessage(e))
        }
      } catch {
        void refresh(id).catch(e => message = errorMessage(e))
      }
    })
  }
  async function stop(immediate: boolean) {
    if (!detail) return
    await action(async () => {
      await post(`studies/${detail!.study.id}/${immediate ? 'cancel' : 'pause'}`)
      message = immediate ? '評価を中断しています' : '現在の候補の終了後に停止します'
    })
  }
  async function resume() {
    if (!detail) return
    await action(async () => {
      await post(`studies/${detail!.study.id}/resume`, { additional_trials: additional })
      additional = 0
      await refresh(detail!.study.id)
    })
  }
  async function exportSource() {
    if (!detail) return
    await action(async () => {
      const result = await post<{ path: string; source: string }>(`studies/${detail!.study.id}/export`, { number: selectedTrial })
      const url = URL.createObjectURL(new Blob([result.source], { type: 'text/plain;charset=utf-8' }))
      const a = document.createElement('a')
      a.href = url
      a.download = result.path.split('/').pop() ?? 'main.best.cpp'
      a.click()
      URL.revokeObjectURL(url)
      message = `保存しました: ${result.path}`
    })
  }
  async function deleteStudy() {
    if (!detail || active) return
    const id = detail.study.id
    if (!confirm(`Study ${id} を削除します。関連Runを含む約 ${mb(detail.usage_bytes)} を解放します。この操作は取り消せません。`)) return
    await action(async () => {
      await requestJSON(`/api/tuning/studies/${id}`, { method: 'DELETE' })
      clearStudy()
      await loadStudies()
      message = `Study ${id} を削除しました`
    })
  }
  function jumpToSourceLine(lineNum: number) {
    const el = document.getElementById(`tune-source-${lineNum}`)
    const block = el?.closest('details')
    if (block) block.open = true
    el?.scrollIntoView({ block: 'center', behavior: 'smooth' })
  }
  function handleTrialRowClick(t: TuneTrial) {
    if (t.status !== 'COMPLETE') return
    selectedTrial = selectedTrial === t.number ? null : t.number
  }

  onMount(() => {
    void Promise.all([
      loadStudies(),
      loadInputDirectories(),
      requestJSON<TuneEnvironment>('/api/tuning/environment').then(v => environment = v)
    ]).catch(e => message = errorMessage(e))
    return () => {
      destroyed = true
      if (copyTimer) clearTimeout(copyTimer)
      events?.close()
      refreshRequest?.abort()
      sourceSelection.abort()
    }
  })
</script>

<div class="tuning-page">
  {#if message}<div class="notice" role="status">{message}</div>{/if}

  <div class="tuning-top-bar">
    <div class="ios-segment" data-active={activeTab} role="tablist" aria-label="チューニング表示切替">
      <span class="ios-segment-pill" aria-hidden="true"></span>
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === 'create'}
        class:active={activeTab === 'create'}
        onclick={() => activeTab = 'create'}
      >
        新規作成
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={activeTab === 'studies'}
        class:active={activeTab === 'studies'}
        onclick={() => { activeTab = 'studies'; void loadStudies().catch(e => message = errorMessage(e)) }}
      >
        <span>Study</span>
        {#if studies.length > 0}<span class="seg-count mono">{studies.length}</span>{/if}
        {#if anyStudyRunning}<i class="live-dot" aria-label="実行中"></i>{/if}
      </button>
    </div>

    {#if showEnvPill}
      <button
        type="button"
        class="env-pill"
        class:warn={!environment?.available}
        aria-expanded={envOpen}
        onclick={() => envOpen = !envOpen}
      >
        <i class="env-dot" aria-hidden="true"></i>
        <span>{!environment?.available ? 'Optuna 未同梱' : 'Optuna 初回展開'}</span>
        <svg class="chevron" class:open={envOpen} width="11" height="11" viewBox="0 0 12 12" fill="none" aria-hidden="true">
          <path d="M3 4.5L6 7.5L9 4.5" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" />
        </svg>
      </button>
    {/if}
  </div>

  {#if showEnvPill && envOpen}
    <div class="env-drawer">
      {#if environment?.available}
        <div class="env-grid">
          <div class="env-stat"><span class="env-key">同梱ランタイム</span><strong class="mono">Python {environment.python} / Optuna {environment.optuna}</strong></div>
          <div class="env-stat"><span class="env-key">使用サイズ</span><strong class="mono">{mb(environment.compressed_bytes)} / 展開後 {mb(environment.unpacked_bytes)}</strong></div>
          <div class="env-stat env-path"><span class="env-key">保存先</span><code class="mono">{environment.path}</code></div>
        </div>
        <div class="env-footer">
          <span class="env-hint">初回実行時に自動展開されます</span>
          <button type="button" class="context-action" disabled={busy || active} onclick={setup}>
            {busy ? '準備中…' : '今すぐ展開'}
          </button>
        </div>
      {:else}
        <p class="env-hint">配布版を利用するか、開発環境で <code>make build</code> を実行してください。通常の Run はそのまま利用できます。</p>
      {/if}
    </div>
  {/if}

  {#if activeTab === 'create'}
    <div class="tab-view">
      <section class="ios-card">
        <div class="card-head">
          <h2>対象とパラメータ</h2>
          {#if !scan}
            <code class="syntax-chip" title="探索したいパラメータの行にコメントを記載">// @tune 下限 上限 step=刻み</code>
          {/if}
        </div>

        <div class="target-row">
          <div class="field-col">
            <span class="field-label">ソース</span>
            <AppleSelect ariaLabel="ソース" value={solver} options={solverOptions} placeholder="選択してください" onChange={selectSolver} />
          </div>
          <div class="field-col">
            <div class="label-row">
              <span class="field-label">入力セット</span>
              {#if caseCount !== null}<span class="mini-pill mono">{caseCount}ケース</span>{/if}
            </div>
            <div class="input-with-refresh">
              <div class="select-grow">
                <AppleSelect ariaLabel="入力セット" bind:value={inputDir} options={inputDirOptions} placeholder="選択してください" />
              </div>
              <button
                type="button"
                class="icon-refresh-btn"
                disabled={busy || inputsLoading}
                onclick={() => action(loadInputDirectories)}
                title="入力セットを再読込"
                aria-label="入力セットを再読込"
              >
                <svg class:spin={inputsLoading} width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                  <path d="M13.5 8a5.5 5.5 0 1 1-1.4-3.67M13.5 2.5v2.75H10.75" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
                </svg>
              </button>
            </div>
          </div>
          <button type="button" class="soft-action detect-btn" disabled={busy || !solver} onclick={detect}>
            {busy ? '検出中…' : 'パラメータ検出'}
          </button>
        </div>

        {#if !inputsLoading && inputDirectories.length === 0}
          <div class="inline-alert">入力セットがありません（例: <code>ahc-plaza/inputs/train/0000.txt</code>）</div>
        {/if}

        {#if scan}
          <div class="param-block">
            {#if previousParameters.length}
              <details class="diff-alert" open>
                <summary>ソース変更を検出（前回の範囲は自動適用していません）</summary>
                <div class="table-scroll">
                  <table class="ios-table compact">
                    <thead><tr><th>名前</th><th>以前</th><th>現在</th><th>以前の範囲</th></tr></thead>
                    <tbody>
                      {#each previousParameters as old}
                        <tr>
                          <td class="mono">{old.name}</td>
                          <td class="mono">{old.type} = {old.token}</td>
                          <td class="mono">{scan.parameters.find(p => p.name === old.name)?.token ?? 'なし'}</td>
                          <td class="mono">{old.low} ～ {old.high}</td>
                        </tr>
                      {/each}
                    </tbody>
                  </table>
                </div>
              </details>
            {/if}

            <div class="param-list">
              {#each parameters as p}
                <div class="param-row" class:disabled={!p.enabled}>
                  <div class="param-head">
                    <label class="toggle-wrap">
                      <input type="checkbox" aria-label={`${p.name}を探索`} bind:checked={p.enabled} />
                      <button type="button" class="param-name mono" onclick={() => jumpToSourceLine(p.line)}>
                        {p.name}
                      </button>
                    </label>
                    <span class="mini-pill mono">{p.type} ({p.line}行)</span>
                    <span class="param-current mono">現在 {number(p.current)}</span>
                  </div>

                  <div class="param-inputs">
                    <label class="param-num">
                      <span>下限</span>
                      <input type="number" step="any" aria-label={`${p.name}の下限`} value={p.low ?? ''} disabled={!p.enabled} oninput={e => { p.low = e.currentTarget.value === '' ? null : +e.currentTarget.value; parameters = parameters }} />
                    </label>
                    <label class="param-num">
                      <span>上限</span>
                      <input type="number" step="any" aria-label={`${p.name}の上限`} value={p.high ?? ''} disabled={!p.enabled} oninput={e => { p.high = e.currentTarget.value === '' ? null : +e.currentTarget.value; parameters = parameters }} />
                    </label>
                    <label class="param-num">
                      <span>刻み</span>
                      <input type="number" step="any" aria-label={`${p.name}の刻み`} disabled={!p.enabled || p.log} value={p.step ?? ''} placeholder="連続" oninput={e => { p.step = e.currentTarget.value === '' ? null : +e.currentTarget.value; parameters = parameters }} />
                    </label>
                    <label class="inline-check param-log">
                      <input type="checkbox" aria-label={`${p.name}を対数探索`} disabled={!p.enabled} bind:checked={p.log} onchange={() => { if (p.log) p.step = null; parameters = parameters }} />
                      <span>対数</span>
                    </label>
                  </div>
                </div>
              {/each}
            </div>

            <div class="param-toolbar">
              <details class="source-disclosure">
                <summary>ソースを表示</summary>
                <pre class="source-pre">{#each scan.source.split('\n') as line, i}<span id={`tune-source-${i + 1}`} class:annotated={parameters.some(p => p.line === i + 1)}><span class="line-no">{i + 1}</span>{line}{'\n'}</span>{/each}</pre>
              </details>
              <div class="param-actions">
                <button type="button" class="text-action" onclick={() => parameters = structuredClone(scan!.parameters)}>コメントに戻す</button>
                <button type="button" class="context-action" disabled={busy || incomplete} onclick={saveProfile}>探索設定を保存</button>
              </div>
            </div>
          </div>
        {/if}
      </section>

      <section class="ios-card">
        <div class="card-head">
          <h2>実行設定</h2>
          <span class="mini-pill">目的: {objective === 'min' ? '最小化' : '最大化'}</span>
        </div>

        <fieldset class="target-fieldset" disabled={busy}>
          <legend class="field-label">ケースの実行先</legend>
          <div class="target-chips">
            <label class="target-tile" class:selected={includeLocal}>
              <input class="sr-only" type="checkbox" bind:checked={includeLocal} />
              <span class="tile-check" aria-hidden="true">
                {#if includeLocal}
                  <svg width="12" height="12" viewBox="0 0 12 12" fill="none"><path d="M2.5 6.2L5 8.7L9.5 3.5" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" /></svg>
                {/if}
              </span>
              <span class="tile-body">
                <strong>ローカル</strong>
                <small>{workersState?.local_cpu ? `${workersState.local_cpu}コア` : 'このPC'}</small>
              </span>
            </label>

            {#each enabledWorkers as worker (worker.id)}
              {@const checked = selectedWorkerIDs.includes(worker.id)}
              <label class="target-tile" class:selected={checked} title={worker.url}>
                <input class="sr-only" type="checkbox" bind:group={selectedWorkerIDs} value={worker.id} />
                <span class="tile-check" aria-hidden="true">
                  {#if checked}
                    <svg width="12" height="12" viewBox="0 0 12 12" fill="none"><path d="M2.5 6.2L5 8.7L9.5 3.5" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" /></svg>
                  {/if}
                </span>
                <span class="tile-body">
                  <strong>{worker.name || worker.id}</strong>
                  <small>{workerSpeedText(worker)}</small>
                </span>
              </label>
            {/each}
          </div>
          {#if workersState && !enabledWorkers.length}
            <p class="field-hint">リモートは「計算資源」タブで追加・有効化できます</p>
          {/if}
          {#if noExecutionTarget}
            <p class="field-warn" role="status">実行先を1つ以上選んでください</p>
          {/if}
        </fieldset>

        <div class="trials-row">
          <label class="trials-input-col">
            <span class="field-label">試行回数</span>
            <input type="number" min="1" max="10000" bind:value={trials} />
          </label>
          <div class="preset-chips" role="group" aria-label="試行回数プリセット">
            {#each trialPresets as count}
              <button
                type="button"
                class="preset-chip mono"
                class:active={trials === count}
                onclick={() => trials = count}
              >
                {count}
              </button>
            {/each}
          </div>
        </div>

        <details class="advanced-disclosure">
          <summary>詳細設定</summary>
          <div class="advanced-grid">
            {#if includeLocal}
              <label>
                <span class="field-label">ローカル並列数</span>
                <input type="number" min="0" max="256" bind:value={threads} placeholder="0 = 自動" />
              </label>
            {/if}
            <label>
              <span class="field-label">タイムアウト (ms)</span>
              <input type="number" min="0" bind:value={timeoutMS} placeholder="0 = 設定値" />
            </label>
            <label>
              <span class="field-label">Optuna seed</span>
              <input type="number" min="0" bind:value={seed} />
            </label>
            {#if distributed}
              <label class="inline-check adv-switch">
                <input type="checkbox" bind:checked={timeScaling} />
                <span>速度比で時間補正</span>
              </label>
            {/if}
          </div>
        </details>

        <div class="launch-bar">
          <span class="launch-hint">
            {#if !scan}
              先にパラメータを検出してください
            {:else if incomplete}
              有効なパラメータの上下限を確認してください
            {:else if cannotLaunch}
              別の Study が実行中です
            {:else if caseCount === 0}
              入力セットにケースがありません
            {:else if !environment?.available}
              専用環境が未同梱です
            {:else}
              {parameters.filter(p => p.enabled).length}個のパラメータを {trials}回 探索
            {/if}
          </span>
          <button
            type="button"
            class="primary-action launch-btn"
            class:is-busy={busy}
            disabled={busy || cannotLaunch || incomplete || !environment?.available || !inputDir || !trials || caseCount === 0 || noExecutionTarget}
            onclick={start}
          >
            {busy ? '準備中…' : 'チューニングを開始'}
          </button>
        </div>
      </section>
    </div>
  {:else}
    <div class="tab-view">
      {#if !detail}
        <section class="ios-card study-list-card">
          <div class="card-head">
            <h2>保存した Study</h2>
            <button type="button" class="context-action" disabled={busy} onclick={() => action(loadStudies)}>更新</button>
          </div>

          {#if studies.length === 0}
            <div class="empty-study">
              <strong>保存された Study はありません</strong>
              <button type="button" class="text-action" onclick={() => activeTab = 'create'}>新しくチューニングを作成</button>
            </div>
          {:else}
            <div class="study-list">
              {#each studies as s (s.id)}
                <button type="button" class="study-list-row" disabled={busy} onclick={() => action(() => selectStudy(s.id))}>
                  <span class="study-list-main">
                    <strong class="mono">{s.id}</strong>
                    <span class="status-badge {statusTone(s.status)}">{states[s.status] ?? s.status}</span>
                  </span>
                  <span class="study-list-meta mono">
                    <span>{s.completed + s.failed} / {s.trials}</span>
                    {#if s.best_value !== null}<span>最良 {compactNumber(s.best_value)}</span>{/if}
                    <svg class="row-chevron" width="12" height="12" viewBox="0 0 12 12" fill="none" aria-hidden="true">
                      <path d="M4.5 2.5L8 6L4.5 9.5" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" />
                    </svg>
                  </span>
                </button>
              {/each}
            </div>
          {/if}
        </section>
      {:else}
        <section class="ios-card dashboard-card">
          <div class="ios-nav-row">
            <button type="button" class="back-btn" onclick={() => { clearStudy(); void loadStudies() }}>
              <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                <path d="M10 3.5L5.5 8L10 12.5" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" />
              </svg>
              <span>Study一覧</span>
            </button>
            <span class="study-id-crumb mono">{detail.study.id}</span>
          </div>

          <div class="dash-head">
            <div class="dash-title">
              <span class="status-badge large {statusTone(detail.study.status)}">
                {#if active}<i class="live-dot" aria-hidden="true"></i>{/if}
                {states[detail.study.status] ?? detail.study.status}
              </span>
              <span class="dash-progress-text mono">{totalDone} / {detail.study.trials}</span>
              {#if active && etaSeconds !== null}
                <span class="mini-pill">残り約 {formatDurationSec(etaSeconds)}</span>
              {/if}
              {#if convergence.avgSecondsPerTrial !== null}
                <span class="mini-pill mono">約 {formatPace(convergence.avgSecondsPerTrial)}/試行</span>
              {/if}
            </div>

            <div class="dash-controls">
              {#if active}
                <button type="button" class="context-action" disabled={busy} onclick={() => stop(false)}>この候補後に停止</button>
                <button type="button" class="danger-action" disabled={busy} onclick={() => stop(true)}>今すぐ停止</button>
              {:else}
                <label class="resume-input">
                  <span>追加</span>
                  <input type="number" min="0" max="10000" bind:value={additional} aria-label="追加試行数" />
                </label>
                <button
                  type="button"
                  class="primary-action"
                  disabled={busy || !detail.can_launch}
                  title={detail.can_launch ? undefined : '別のStudyが実行中です'}
                  onclick={resume}
                >
                  再開
                </button>
              {/if}
            </div>
          </div>

          <div class="progress-bar" role="progressbar" aria-valuenow={totalDone} aria-valuemin={0} aria-valuemax={detail.study.trials}>
            <div class="progress-ok" style={`width: ${successPct}%`}></div>
            <div class="progress-fail" style={`width: ${failPct}%`}></div>
          </div>

          {#if active && trialProgress}
            <div class="live-trial-card">
              <div class="live-trial-head">
                <div class="live-trial-title">
                  <i class="live-dot" aria-hidden="true"></i>
                  <strong>
                    {#if trialProgress.is_baseline}
                      デフォルト基準を評価中
                    {:else}
                      Trial #{trialProgress.trial_number ?? totalDone} を評価中
                    {/if}
                  </strong>
                  <span class="phase-pill">
                    {trialProgress.phase === 'running' ? 'ケース実行中' : 'ビルド・準備中'}
                  </span>
                </div>
                <div class="live-trial-count mono">
                  <strong>{trialProgress.completed_cases}</strong> / {trialProgress.total_cases} ケース
                  <span class="live-pct">({liveCasePct}%)</span>
                </div>
              </div>
              <div class="live-case-bar" role="progressbar" aria-valuenow={trialProgress.completed_cases} aria-valuemin={0} aria-valuemax={trialProgress.total_cases}>
                <div class="live-case-fill" class:indeterminate={trialProgress.phase !== 'running' && trialProgress.completed_cases === 0} style={`width: ${liveCasePct}%`}></div>
              </div>
              {#if trialProgress.workers && trialProgress.workers.length > 1}
                <div class="live-workers">
                  {#each trialProgress.workers as w}
                    <span class="live-worker-chip mono">
                      <b>{w.name}</b> {w.completed_cases}{#if w.assigned_cases > 0}/{w.assigned_cases}{/if}
                    </span>
                  {/each}
                </div>
              {/if}
            </div>
          {/if}

          {#if detail.study.error}
            <div class="error-banner" role="alert">
              <strong>エラー</strong>
              <span>{detail.study.error}</span>
            </div>
            {#if detail.worker_log}
              <details class="log-disclosure">
                <summary>Optuna のログ</summary>
                <pre class="source-pre">{detail.worker_log}</pre>
              </details>
            {/if}
          {/if}

          <div class="kpi-grid">
            <div class="kpi-tile">
              <span class="kpi-label">デフォルト値</span>
              <strong class="kpi-value mono">{number(detail.study.baseline_value)}</strong>
            </div>
            <div class="kpi-tile highlight">
              <div class="kpi-head-row">
                <span class="kpi-label">最良値</span>
                {#if bestIsBaseline}
                  <span class="mini-pill">デフォルトが最良</span>
                {:else if convergence.lastBestTrial !== null}
                  <span class="mini-pill mono">
                    #{convergence.lastBestTrial}{convergence.stagnantTrials > 0 ? ` (${convergence.stagnantTrials}回停滞)` : ' (最新更新)'}
                  </span>
                {/if}
              </div>
              <strong class="kpi-value mono">{number(detail.study.best_value)}</strong>
            </div>
            <div class="kpi-tile">
              <span class="kpi-label">デフォルト比</span>
              <strong class="kpi-value mono {deltaTone}">
                {#if deltaValue !== null}
                  {deltaValue > 0 ? '+' : ''}{number(deltaValue)}
                {:else}
                  —
                {/if}
              </strong>
              {#if deltaPct !== null}
                <span class="kpi-sub mono {deltaTone}">{deltaPct > 0 ? '+' : ''}{deltaPct.toFixed(2)}%</span>
              {/if}
            </div>
          </div>

          <div class="meta-strip">
            <span class="meta-chip">成功 <b class="mono">{detail.study.completed}</b></span>
            <span class="meta-chip">失敗 <b class="mono">{detail.study.failed}</b></span>
            <span class="meta-chip">経過 <b class="mono">{formatDurationSec(detail.study.elapsed)}</b></span>
            <span class="meta-chip">実行先 <b>{studyTargets(detail.manifest.request, workersState?.workers ?? [])}</b></span>
            <span class="meta-chip mono" title={`${detail.manifest.request.solver} / ${detail.manifest.request.input_dir}`}>
              {detail.manifest.prepared.inputs.length}ケース
            </span>
          </div>

          {#if (detail.study.best_value !== null || detail.study.baseline_value !== null) && bestParamSummaries.length > 0}
            <div class="best-params-card">
              <div class="section-subhead">
                <span class="field-label">最良パラメータ</span>
                <button type="button" class="text-action" onclick={copyBestParams}>
                  {copiedBest ? 'コピーしました' : '値をコピー'}
                </button>
              </div>
              <div class="best-param-grid">
                {#each bestParamSummaries as bp (bp.name)}
                  <div class="best-param-item">
                    <div class="bp-top">
                      <span class="bp-name mono">{bp.name}</span>
                      <div class="bp-values mono">
                        <span class="bp-old">{formatParamValue(bp.current)}</span>
                        <span class="bp-arrow" aria-hidden="true">→</span>
                        <strong class="bp-new" class:changed={bp.changed}>{formatParamValue(bp.best)}</strong>
                        {#if bp.edge === 'low'}
                          <span class="edge-warn" title="最良値が探索範囲の下限付近です。下限を広げると改善する可能性があります">下限付近</span>
                        {:else if bp.edge === 'high'}
                          <span class="edge-warn" title="最良値が探索範囲の上限付近です。上限を広げると改善する可能性があります">上限付近</span>
                        {/if}
                      </div>
                    </div>
                    {#if bp.low !== null && bp.high !== null && bp.high > bp.low && (bp.currentRatio !== null || bp.bestRatio !== null)}
                      <div class="bp-range">
                        <span class="bp-bound mono">{formatParamValue(bp.low)}</span>
                        <div class="bp-track" aria-hidden="true">
                          {#if bp.currentRatio !== null && bp.bestRatio !== null}
                            {@const spanLeft = Math.min(bp.currentRatio, bp.bestRatio) * 100}
                            {@const spanWidth = Math.abs(bp.bestRatio - bp.currentRatio) * 100}
                            <div class="bp-span" style={`left: ${spanLeft}%; width: ${spanWidth}%;`}></div>
                          {/if}
                          {#if bp.currentRatio !== null}
                            <span class="bp-dot current" style={`left: ${bp.currentRatio * 100}%`} title={`デフォルト: ${formatParamValue(bp.current)}`}></span>
                          {/if}
                          {#if bp.bestRatio !== null}
                            <span class="bp-dot best" class:edge={bp.edge !== null} style={`left: ${bp.bestRatio * 100}%`} title={`最良: ${formatParamValue(bp.best)}`}></span>
                          {/if}
                        </div>
                        <span class="bp-bound mono">{formatParamValue(bp.high)}</span>
                      </div>
                    {/if}
                  </div>
                {/each}
              </div>
            </div>
          {/if}

          {#if trendPoints.length}
            <div class="chart-card">
              <div class="chart-head">
                <div class="mini-segment" data-active={chartMode} role="tablist" aria-label="グラフ種別">
                  <span class="mini-segment-pill" aria-hidden="true"></span>
                  <button type="button" role="tab" aria-selected={chartMode === 'trend'} class:active={chartMode === 'trend'} onclick={() => { chartMode = 'trend'; hoveredTrialNumber = null }}>推移</button>
                  <button type="button" role="tab" aria-selected={chartMode === 'slice'} class:active={chartMode === 'slice'} onclick={() => { chartMode = 'slice'; hoveredTrialNumber = null }}>パラメータ別</button>
                </div>

                {#if chartMode === 'trend'}
                  <div class="chart-legend">
                    <span class="legend-item"><i class="swatch line"></i>最良値</span>
                    <span class="legend-item"><i class="swatch dot"></i>各候補</span>
                    {#if baseline !== null}<span class="legend-item"><i class="swatch base"></i>デフォルト</span>{/if}
                  </div>
                {:else if enabledStudyParams.length > 0}
                  <div class="slice-param-chips" role="group" aria-label="表示パラメータ">
                    {#each enabledStudyParams as ep}
                      <button
                        type="button"
                        class="slice-chip mono"
                        class:active={sliceParamName === ep.name}
                        onclick={() => { sliceParamName = ep.name; hoveredTrialNumber = null }}
                      >
                        {ep.name}
                      </button>
                    {/each}
                  </div>
                {/if}
              </div>

              <div class="chart-wrap">
                <svg viewBox={`0 0 ${chartW} ${chartH}`} role="img" aria-label={chartMode === 'trend' ? '候補の目的値と最良値の推移' : `${sliceParamName}とスコアの散布図`}>
                  <defs>
                    <linearGradient id="tuningBestFill" x1="0" y1="0" x2="0" y2="1">
                      <stop offset="0%" stop-color="var(--selection)" stop-opacity="0.22" />
                      <stop offset="100%" stop-color="var(--selection)" stop-opacity="0.01" />
                    </linearGradient>
                  </defs>

                  {#each yTicks as tick}
                    <line class="chart-grid" x1={padL} y1={tick.y} x2={chartW - padR} y2={tick.y} />
                    <text class="chart-axis-text mono" x={padL - 8} y={tick.y + 4} text-anchor="end">{compactNumber(tick.value)}</text>
                  {/each}

                  {#if baselineY !== null}
                    <line class="chart-baseline" x1={padL} y1={baselineY} x2={chartW - padR} y2={baselineY} />
                  {/if}

                  {#if chartMode === 'slice' && sliceCurrentX !== null}
                    <line class="chart-baseline" x1={sliceCurrentX} y1={padT} x2={sliceCurrentX} y2={padT + plotH} />
                  {/if}

                  {#if hoveredPoint}
                    <line class="chart-hover-guide" x1={hoveredPoint.x} y1={padT} x2={hoveredPoint.x} y2={padT + plotH} />
                  {/if}

                  {#if chartMode === 'trend'}
                    {#if bestArea}<polygon points={bestArea} fill="url(#tuningBestFill)" />{/if}
                    {#if bestLine}<polyline class="chart-best-line" points={bestLine} />{/if}
                  {:else}
                    <text class="chart-axis-text mono" x={padL} y={chartH - 6} text-anchor="start">{formatParamValue(sliceMinX)}</text>
                    <text class="chart-axis-text mono" x={padL + plotW / 2} y={chartH - 6} text-anchor="middle">{sliceParamName}{activeSliceParam?.log ? ' (log)' : ''}</text>
                    <text class="chart-axis-text mono" x={chartW - padR} y={chartH - 6} text-anchor="end">{formatParamValue(sliceMaxX)}</text>
                  {/if}

                  {#each activeChartPoints as p}
                    {@const isSelected = selectedTrial === p.trial.number}
                    {@const isBestPoint = Boolean(p.trial.run_id && detail.study.best_run && p.trial.run_id === detail.study.best_run)}
                    {@const isHovered = hoveredTrialNumber === p.trial.number}
                    <circle
                      class="chart-dot"
                      class:best={isBestPoint}
                      class:selected={isSelected}
                      class:hovered={isHovered}
                      cx={p.x}
                      cy={p.y}
                      r={isSelected || isHovered || isBestPoint ? 5.5 : 3.8}
                      role="button"
                      tabindex="0"
                      aria-label={`Trial ${p.trial.number}: ${number(p.trial.value)}`}
                      onmouseenter={() => hoveredTrialNumber = p.trial.number}
                      onmouseleave={() => { if (hoveredTrialNumber === p.trial.number) hoveredTrialNumber = null }}
                      onfocus={() => hoveredTrialNumber = p.trial.number}
                      onblur={() => { if (hoveredTrialNumber === p.trial.number) hoveredTrialNumber = null }}
                      onclick={() => selectedTrial = p.trial.number}
                      onkeydown={(e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); selectedTrial = p.trial.number } }}
                    />
                  {/each}
                </svg>

                {#if hoveredPoint}
                  {@const leftPct = Math.max(12, Math.min(88, (hoveredPoint.x / chartW) * 100))}
                  {@const topPct = Math.max(8, Math.min(92, (hoveredPoint.y / chartH) * 100))}
                  {@const flipBelow = topPct < 42}
                  <div class="chart-tooltip" class:below={flipBelow} style={`left: ${leftPct}%; top: ${topPct}%;`}>
                    <div class="tt-head">
                      <strong class="mono">Trial #{hoveredPoint.trial.number}</strong>
                      <span class="mono">{number(hoveredPoint.trial.value)}</span>
                    </div>
                    <div class="tt-params">
                      {#each Object.entries(hoveredPoint.trial.params).slice(0, 4) as [k, v]}
                        <span class="mono">{k}={formatParamValue(v)}</span>
                      {/each}
                    </div>
                  </div>
                {/if}
              </div>
            </div>
          {/if}

          <div class="export-dock">
            <div class="dock-left">
              <span class="dock-selected">
                選択中: <strong>{selectedTrial === null ? '最良候補' : `Trial #${selectedTrial}`}</strong>
              </span>
              {#if selectedTrial !== null}
                <button type="button" class="text-action" onclick={() => selectedTrial = null}>最良に戻す</button>
              {/if}
            </div>
            <div class="dock-actions">
              <button
                type="button"
                class="context-action"
                disabled={busy || !detail.study.baseline_run || !detail.study.best_run || bestIsBaseline}
                title={bestIsBaseline ? 'デフォルト値が最良候補です' : undefined}
                onclick={() => action(() => onCompare(detail!.study.baseline_run, detail!.study.best_run))}
              >
                デフォルトと比較
              </button>
              <button type="button" class="primary-action" disabled={busy || detail.study.best_value === null} onclick={exportSource}>
                C++を保存
              </button>
            </div>
          </div>

          <div class="table-section">
            <div class="section-subhead">
              <span class="field-label">候補一覧 <small class="sub-hint">行をクリックして選択</small></span>
              <div class="mini-segment" data-active={trialSort} role="tablist" aria-label="候補の並び順">
                <span class="mini-segment-pill" aria-hidden="true"></span>
                <button type="button" role="tab" aria-selected={trialSort === 'number'} class:active={trialSort === 'number'} onclick={() => setTrialSort('number')}>試行順</button>
                <button type="button" role="tab" aria-selected={trialSort === 'score'} class:active={trialSort === 'score'} onclick={() => setTrialSort('score')}>スコア順</button>
              </div>
            </div>

            <div class="table-scroll">
              <table class="ios-table">
                <thead>
                  <tr>
                    <th>#</th>
                    <th>状態</th>
                    <th>目的値</th>
                    <th>パラメータ</th>
                    <th>Run</th>
                  </tr>
                </thead>
                <tbody>
                  {#each displayedRows as t (t.number)}
                    {@const isBestTrial = Boolean(t.run_id && detail.study.best_run && t.run_id === detail.study.best_run)}
                    {@const selectable = t.status === 'COMPLETE'}
                    <tr
                      class:selectable-row={selectable}
                      class:selected-row={selectedTrial === t.number}
                      tabindex={selectable ? 0 : undefined}
                      aria-selected={selectable ? selectedTrial === t.number : undefined}
                      onclick={() => handleTrialRowClick(t)}
                      onkeydown={(e) => { if (selectable && (e.key === 'Enter' || e.key === ' ')) { e.preventDefault(); handleTrialRowClick(t) } }}
                    >
                      <td class="mono">
                        <span class="trial-num-cell">
                          {t.number}
                          {#if isBestTrial}<span class="best-badge">最良</span>{/if}
                          {#if selectedTrial === t.number}<span class="selected-badge">選択中</span>{/if}
                        </span>
                      </td>
                      <td><span class="status-badge {statusTone(t.status)}">{states[t.status] ?? t.status}</span></td>
                      <td class="mono value-cell">{number(t.value)}</td>
                      <td>
                        <div class="param-chips">
                          {#each Object.entries(t.params) as [k, v]}
                            <span class="param-chip mono"><em>{k}</em>={formatParamValue(v)}</span>
                          {/each}
                        </div>
                        {#if t.reason}<p class="trial-reason">{t.reason}</p>{/if}
                      </td>
                      <td>
                        {#if t.run_id}
                          <button type="button" class="text-action" onclick={(e) => { e.stopPropagation(); onOpenRun(t.run_id) }}>詳細</button>
                        {/if}
                      </td>
                    </tr>
                  {/each}
                </tbody>
              </table>
            </div>
          </div>

          <div class="dash-footer">
            <div class="pager">
              <button type="button" class="context-action" disabled={page === 0} onclick={() => { page--; if (trialSort === 'number') void refresh(detail!.study.id, true).catch(e => message = errorMessage(e)) }}>前へ</button>
              <span class="mono pager-label">{page + 1}ページ</span>
              <button type="button" class="context-action" disabled={!hasNextPage} onclick={() => { page++; if (trialSort === 'number') void refresh(detail!.study.id, true).catch(e => message = errorMessage(e)) }}>次へ</button>
            </div>
            <div class="delete-zone">
              <span class="usage-hint mono">{mb(detail.usage_bytes)}</span>
              <button type="button" class="remove-action" disabled={busy || active} onclick={deleteStudy}>削除</button>
            </div>
          </div>
        </section>
      {/if}
    </div>
  {/if}
</div>

<style>
  .tuning-page { max-width: 1180px; margin: 0 auto; display: grid; gap: 16px; }

  /* Top segmented control + environment status pill */
  .tuning-top-bar { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; }
  .ios-segment {
    position: relative;
    display: inline-grid;
    grid-template-columns: repeat(2, 118px);
    padding: 3px;
    background: color-mix(in srgb, var(--paper-shade) 92%, #dde2e6);
    border: 1px solid color-mix(in srgb, var(--rule-strong) 60%, transparent);
    border-radius: 999px;
    box-shadow: inset 0 1px 2px rgba(28, 32, 36, .06);
  }
  .ios-segment-pill {
    position: absolute;
    z-index: 0;
    top: 3px;
    bottom: 3px;
    left: 3px;
    width: 118px;
    background: #fff;
    border-radius: 999px;
    box-shadow: 0 2px 6px -1px rgba(28, 32, 36, .16), 0 0.5px 1px rgba(28, 32, 36, .08);
    transition: transform var(--dur-spring) var(--ease-spring);
    pointer-events: none;
  }
  .ios-segment[data-active='studies'] .ios-segment-pill { transform: translateX(118px); }
  .ios-segment button {
    position: relative;
    z-index: 1;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
    height: 32px;
    padding: 0 10px;
    color: var(--pencil);
    background: transparent;
    border-radius: 999px;
    font-size: 12px;
    font-weight: 500;
  }
  .ios-segment button.active { color: var(--graphite); font-weight: 600; }
  .seg-count { padding: 1px 6px; background: var(--paper-shade); border-radius: 999px; font-size: 10px; color: var(--graphite-soft); }
  .live-dot { width: 7px; height: 7px; border-radius: 50%; background: var(--pass); box-shadow: 0 0 0 3px color-mix(in srgb, var(--pass) 22%, transparent); animation: livePulse 1.6s ease-in-out infinite; }
  @keyframes livePulse { 0%, 100% { opacity: 1; transform: scale(1); } 50% { opacity: .55; transform: scale(0.85); } }

  .mini-segment {
    position: relative;
    display: inline-grid;
    grid-template-columns: repeat(2, 92px);
    padding: 2px;
    background: var(--paper-shade);
    border-radius: 999px;
    box-shadow: inset 0 1px 2px rgba(28, 32, 36, .06);
  }
  .mini-segment-pill {
    position: absolute;
    z-index: 0;
    top: 2px;
    bottom: 2px;
    left: 2px;
    width: 92px;
    background: #fff;
    border-radius: 999px;
    box-shadow: 0 1px 4px rgba(28, 32, 36, .14);
    transition: transform var(--dur-spring) var(--ease-spring);
    pointer-events: none;
  }
  .mini-segment[data-active='slice'] .mini-segment-pill,
  .mini-segment[data-active='score'] .mini-segment-pill { transform: translateX(92px); }
  .mini-segment button { position: relative; z-index: 1; height: 26px; padding: 0 8px; color: var(--pencil); background: transparent; border-radius: 999px; font-size: 11px; font-weight: 500; }
  .mini-segment button.active { color: var(--selection); font-weight: 600; }

  .env-pill {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    height: 32px;
    padding: 0 12px;
    background: rgba(255, 255, 255, .86);
    border: 1px solid var(--rule);
    border-radius: 999px;
    color: var(--graphite-soft);
    font-size: 12px;
    box-shadow: 0 1px 2px rgba(28, 32, 36, .04);
  }
  .env-pill:hover { background: #fff; border-color: var(--rule-strong); }
  .env-dot { width: 7px; height: 7px; border-radius: 50%; background: var(--selection); }
  .env-pill.warn .env-dot { background: var(--failure); }
  .chevron { color: var(--pencil); transition: transform var(--dur-fast) var(--ease-ios); }
  .chevron.open { transform: rotate(180deg); }

  .env-drawer {
    padding: 14px 18px;
    background: rgba(252, 253, 253, .92);
    border: 1px solid var(--rule);
    border-radius: 14px;
    box-shadow: 0 4px 16px -8px rgba(28, 32, 36, .14);
    animation: bannerDrop var(--dur-spring) var(--ease-spring) both;
  }
  .env-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 10px 18px; }
  .env-stat { display: grid; gap: 3px; }
  .env-key { font-size: 11px; color: var(--pencil); }
  .env-stat strong { font-size: 12px; color: var(--graphite); }
  .env-path code { font-size: 11px; color: var(--graphite-soft); word-break: break-all; }
  .env-footer { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; margin-top: 12px; padding-top: 10px; border-top: 1px solid var(--rule); }
  .env-hint { margin: 0; font-size: 11px; color: var(--pencil); }

  /* Cards */
  .tab-view { display: grid; gap: 16px; animation: detailsReveal 220ms var(--ease-ios) both; }
  .ios-card {
    padding: 20px 22px;
    background: var(--paper);
    border: 1px solid color-mix(in srgb, var(--rule) 92%, transparent);
    border-radius: 16px;
    box-shadow: 0 1px 2px rgba(28, 32, 36, .04), 0 8px 24px -18px rgba(28, 32, 36, .12);
  }
  .card-head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; margin-bottom: 16px; }
  .card-head h2 { margin: 0; font-size: 15px; font-weight: 600; color: var(--graphite); letter-spacing: -.01em; }
  .section-subhead { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; margin-bottom: 10px; }
  .sub-hint { margin-left: 6px; font-size: 11px; font-weight: 400; color: var(--pencil); }
  .syntax-chip { padding: 3px 9px; background: var(--paper-shade); border: 1px solid var(--rule); border-radius: 999px; font: 11px var(--mono); color: var(--graphite-soft); }
  .mini-pill { display: inline-flex; align-items: center; padding: 2px 8px; background: var(--paper-shade); border: 1px solid var(--rule); border-radius: 999px; font-size: 11px; color: var(--graphite-soft); }

  /* Target & parameters */
  .target-row { display: grid; grid-template-columns: minmax(220px, 1.2fr) minmax(240px, 1.3fr) auto; gap: 12px; align-items: end; }
  .field-col { display: grid; gap: 6px; min-width: 0; }
  .label-row { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
  .input-with-refresh { display: flex; align-items: stretch; gap: 6px; }
  .select-grow { flex: 1; min-width: 0; }
  .icon-refresh-btn {
    flex: 0 0 38px;
    display: grid;
    place-items: center;
    background: var(--paper);
    border: 1px solid var(--rule-strong);
    border-radius: 10px;
    color: var(--graphite-soft);
  }
  .icon-refresh-btn:hover:not(:disabled) { color: var(--selection); border-color: color-mix(in srgb, var(--selection) 55%, var(--rule-strong)); background: #fff; }
  .spin { animation: spinIcon 0.8s linear infinite; }
  @keyframes spinIcon { from { transform: rotate(0deg); } to { transform: rotate(360deg); } }

  .soft-action {
    min-height: 38px;
    padding: 8px 15px;
    background: var(--selection-soft);
    border: 1px solid color-mix(in srgb, var(--selection) 25%, transparent);
    border-radius: 10px;
    color: var(--selection);
    font-size: 12px;
    font-weight: 600;
  }
  .soft-action:hover:not(:disabled) { background: color-mix(in srgb, var(--selection) 16%, #fff); transform: translateY(-1px); }
  .detect-btn { white-space: nowrap; }

  .inline-alert { margin-top: 12px; padding: 10px 12px; background: rgba(194, 59, 50, .07); border-radius: 10px; color: var(--failure); font-size: 12px; }
  .param-block { display: grid; gap: 12px; margin-top: 16px; padding-top: 16px; border-top: 1px solid var(--rule); animation: detailsReveal 220ms var(--ease-ios) both; }
  .diff-alert { padding: 10px 14px; background: rgba(217, 119, 6, .07); border: 1px solid rgba(217, 119, 6, .24); border-radius: 12px; }
  .diff-alert summary { cursor: pointer; font-size: 12px; font-weight: 600; color: #9a5700; }

  .param-list { display: grid; gap: 8px; }
  .param-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 11px 14px;
    background: color-mix(in srgb, var(--paper-shade) 42%, var(--paper));
    border: 1px solid var(--rule);
    border-radius: 12px;
    transition: opacity var(--dur-fast) var(--ease-ios), border-color var(--dur-fast) var(--ease-ios);
  }
  .param-row:hover { border-color: var(--rule-strong); }
  .param-row.disabled { opacity: .55; }
  .param-head { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; min-width: 220px; }
  .toggle-wrap { display: inline-flex; align-items: center; gap: 10px; cursor: pointer; }
  .param-name { padding: 2px 4px; background: transparent; color: var(--graphite); font-size: 13px; font-weight: 600; }
  .param-name:hover { color: var(--selection); text-decoration: underline; }
  .param-current { font-size: 11px; color: var(--pencil); }

  .param-inputs { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; }
  .param-num { display: grid; gap: 3px; width: 104px; }
  .param-num span { font-size: 10px; color: var(--pencil); }
  .param-num input { min-height: 32px; padding: 5px 9px; font-size: 12px; border-radius: 8px; }
  .inline-check { display: inline-flex; align-items: center; gap: 8px; font-size: 12px; color: var(--graphite-soft); cursor: pointer; }
  .param-log { padding-top: 14px; }

  .param-toolbar { display: flex; flex-wrap: wrap; align-items: flex-start; justify-content: space-between; gap: 12px; }
  .param-actions { display: flex; align-items: center; gap: 12px; margin-left: auto; }
  .source-disclosure { flex: 1 1 260px; }
  .source-disclosure summary, .advanced-disclosure summary, .log-disclosure summary { cursor: pointer; font-size: 12px; color: var(--pencil); }
  .source-pre { margin: 10px 0 0; padding: 12px 14px; max-height: 300px; overflow: auto; background: var(--paper-shade); border: 1px solid var(--rule); border-radius: 10px; font: 11.5px/1.65 var(--mono); }
  .line-no { display: inline-block; width: 32px; color: var(--pencil); user-select: none; }
  .annotated { display: inline-block; width: 100%; background: rgba(18, 101, 176, .1); border-radius: 4px; }

  /* Execution targets */
  .target-fieldset { margin: 0 0 16px; padding: 0; border: 0; min-width: 0; }
  .target-fieldset legend { margin-bottom: 8px; padding: 0; }
  .target-chips { display: flex; flex-wrap: wrap; gap: 10px; }
  .sr-only { position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px; overflow: hidden; clip: rect(0, 0, 0, 0); white-space: nowrap; border: 0; }
  .target-tile {
    position: relative;
    display: inline-flex;
    align-items: center;
    gap: 10px;
    padding: 9px 14px;
    min-width: 138px;
    background: var(--paper-shade);
    border: 1.5px solid transparent;
    border-radius: 12px;
    cursor: pointer;
    user-select: none;
    transition: background-color var(--dur-fast) var(--ease-ios), border-color var(--dur-fast) var(--ease-ios), box-shadow var(--dur-fast) var(--ease-ios), transform var(--dur-press) var(--ease-press);
  }
  .target-tile:hover { background: #fff; border-color: var(--rule-strong); }
  .target-tile:active { transform: scale(0.97); }
  .target-tile:has(:focus-visible) { box-shadow: var(--focus-ring); }
  .target-tile.selected { background: var(--selection-soft); border-color: color-mix(in srgb, var(--selection) 60%, transparent); box-shadow: 0 3px 10px -6px rgba(18, 101, 176, .35); }
  .tile-check { width: 18px; height: 18px; display: grid; place-items: center; border-radius: 50%; border: 1.5px solid var(--rule-strong); background: #fff; color: #fff; transition: background-color var(--dur-fast) var(--ease-ios), border-color var(--dur-fast) var(--ease-ios); }
  .target-tile.selected .tile-check { background: var(--selection); border-color: var(--selection); }
  .tile-body { display: grid; gap: 1px; }
  .tile-body strong { font-size: 12.5px; color: var(--graphite); }
  .tile-body small { font-size: 10.5px; color: var(--pencil); }
  .target-tile.selected .tile-body strong { color: var(--selection); }
  .field-hint { margin: 8px 0 0; font-size: 11px; color: var(--pencil); }
  .field-warn { margin: 8px 0 0; font-size: 11px; color: var(--failure); }

  /* Trials & presets */
  .trials-row { display: flex; flex-wrap: wrap; align-items: end; gap: 12px; }
  .trials-input-col { display: grid; gap: 6px; width: 150px; }
  .preset-chips { display: inline-flex; align-items: center; gap: 6px; padding: 3px; background: var(--paper-shade); border-radius: 10px; }
  .preset-chip { min-width: 46px; height: 32px; padding: 0 10px; background: transparent; border-radius: 8px; color: var(--graphite-soft); font-size: 12px; font-weight: 500; }
  .preset-chip:hover { color: var(--graphite); background: rgba(255, 255, 255, .6); }
  .preset-chip.active { background: #fff; color: var(--selection); font-weight: 600; box-shadow: 0 1px 3px rgba(28, 32, 36, .12); }

  .advanced-disclosure { margin-top: 14px; }
  .advanced-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(170px, 1fr)); gap: 12px; margin-top: 10px; align-items: end; }
  .advanced-grid label:not(.inline-check) { display: grid; gap: 5px; }
  .adv-switch { min-height: 38px; }

  .launch-bar { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; margin-top: 18px; padding-top: 16px; border-top: 1px solid var(--rule); }
  .launch-hint { font-size: 12px; color: var(--pencil); }
  .launch-btn { min-width: 170px; min-height: 40px; border-radius: 11px; font-size: 13px; }

  /* Study list (iOS Master-Detail) */
  .empty-study { display: grid; place-items: center; gap: 8px; padding: 28px 12px; color: var(--pencil); font-size: 12px; }
  .study-list { display: grid; gap: 6px; }
  .study-list-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 12px 14px;
    background: color-mix(in srgb, var(--paper-shade) 45%, var(--paper));
    border: 1px solid var(--rule);
    border-radius: 12px;
    text-align: left;
  }
  .study-list-row:hover:not(:disabled) { background: #fff; border-color: color-mix(in srgb, var(--selection) 45%, var(--rule-strong)); transform: translateY(-1px); }
  .study-list-main, .study-list-meta { display: inline-flex; align-items: center; gap: 10px; font-size: 12px; }
  .study-list-main strong { color: var(--graphite); font-size: 12.5px; }
  .study-list-meta { color: var(--pencil); font-size: 11.5px; }
  .row-chevron { color: var(--pencil); opacity: .7; }

  .ios-nav-row { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding-bottom: 10px; border-bottom: 1px solid var(--rule); }
  .back-btn { display: inline-flex; align-items: center; gap: 4px; padding: 4px 8px 4px 4px; margin-left: -4px; background: transparent; border-radius: 8px; color: var(--selection); font-size: 12.5px; font-weight: 600; }
  .back-btn:hover { background: var(--selection-soft); }
  .study-id-crumb { font-size: 11.5px; color: var(--pencil); }

  /* Dashboard */
  .dashboard-card { display: grid; gap: 16px; }
  .dash-head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; }
  .dash-title { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
  .dash-progress-text { font-size: 18px; font-weight: 600; color: var(--graphite); }
  .dash-controls { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
  .resume-input { display: inline-flex; align-items: center; gap: 6px; font-size: 12px; color: var(--graphite-soft); }
  .resume-input input { width: 82px; min-height: 34px; padding: 5px 8px; }

  .status-badge { display: inline-flex; align-items: center; gap: 6px; padding: 3px 9px; border-radius: 999px; font-size: 11px; font-weight: 600; background: var(--paper-shade); color: var(--graphite-soft); }
  .status-badge.large { padding: 4px 11px; font-size: 12px; }
  .status-badge.live { background: var(--selection-soft); color: var(--selection); }
  .status-badge.ok { background: rgba(33, 131, 88, .12); color: var(--pass); }
  .status-badge.err { background: rgba(194, 59, 50, .12); color: var(--failure); }

  .progress-bar { display: flex; height: 7px; background: var(--paper-shade); border-radius: 999px; overflow: hidden; }
  .progress-ok { background: linear-gradient(90deg, color-mix(in srgb, var(--selection) 75%, #38bdf8), var(--selection)); transition: width var(--dur-spring) var(--ease-spring); }
  .progress-fail { background: var(--failure); transition: width var(--dur-spring) var(--ease-spring); }

  /* Live Trial case progress (iOS Live Activity style) */
  .live-trial-card {
    display: grid;
    gap: 8px;
    padding: 12px 15px;
    background: linear-gradient(180deg, rgba(233, 242, 250, .72) 0%, rgba(252, 253, 253, .96) 100%);
    border: 1px solid color-mix(in srgb, var(--selection) 30%, var(--rule));
    border-radius: 14px;
    box-shadow: 0 4px 14px -10px rgba(18, 101, 176, .28);
    animation: bannerDrop var(--dur-spring) var(--ease-spring) both;
  }
  .live-trial-head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; }
  .live-trial-title { display: inline-flex; align-items: center; gap: 8px; font-size: 12.5px; color: var(--graphite); }
  .phase-pill { padding: 2px 8px; background: #fff; border: 1px solid color-mix(in srgb, var(--selection) 25%, var(--rule)); border-radius: 999px; font-size: 10.5px; color: var(--selection); font-weight: 600; }
  .live-trial-count { font-size: 12.5px; color: var(--graphite-soft); }
  .live-trial-count strong { color: var(--selection); font-size: 14px; }
  .live-pct { color: var(--pencil); font-size: 11px; margin-left: 3px; }
  .live-case-bar { position: relative; height: 6px; background: color-mix(in srgb, var(--selection) 14%, var(--paper-shade)); border-radius: 999px; overflow: hidden; }
  .live-case-fill { height: 100%; background: linear-gradient(90deg, #38bdf8, var(--selection)); border-radius: 999px; transition: width 260ms var(--ease-ios); }
  .live-case-fill.indeterminate { width: 32% !important; animation: liveSlide 1.3s var(--ease-ios) infinite; }
  @keyframes liveSlide { 0% { transform: translateX(-110%); } 100% { transform: translateX(350%); } }
  .live-workers { display: flex; flex-wrap: wrap; gap: 6px; }
  .live-worker-chip { padding: 2px 8px; background: rgba(255, 255, 255, .85); border: 1px solid var(--rule); border-radius: 999px; font-size: 10.5px; color: var(--pencil); }
  .live-worker-chip b { color: var(--graphite); font-weight: 600; }

  /* KPI tiles */
  .kpi-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 12px; }
  .kpi-tile { padding: 14px 16px; background: color-mix(in srgb, var(--paper-shade) 48%, var(--paper)); border: 1px solid var(--rule); border-radius: 14px; display: grid; gap: 4px; align-content: start; }
  .kpi-tile.highlight { background: linear-gradient(180deg, rgba(233, 242, 250, .65) 0%, rgba(252, 253, 253, .95) 100%); border-color: color-mix(in srgb, var(--selection) 28%, var(--rule)); }
  .kpi-head-row { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 6px; }
  .kpi-label { font-size: 11px; font-weight: 600; color: var(--pencil); }
  .kpi-value { font-size: 22px; line-height: 1.2; color: var(--graphite); }
  .kpi-value.improved, .kpi-sub.improved { color: var(--pass); }
  .kpi-value.worsened, .kpi-sub.worsened { color: var(--failure); }
  .kpi-sub { font-size: 11px; font-weight: 600; color: var(--pencil); }

  .meta-strip { display: flex; flex-wrap: wrap; gap: 8px; }
  .meta-chip { padding: 4px 10px; background: var(--paper-shade); border-radius: 999px; font-size: 11px; color: var(--pencil); }
  .meta-chip b { color: var(--graphite); font-weight: 600; }

  /* Best parameter range bars */
  .best-params-card { padding: 14px 16px; background: color-mix(in srgb, var(--paper-shade) 34%, var(--paper)); border: 1px solid var(--rule); border-radius: 14px; }
  .best-param-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(260px, 1fr)); gap: 10px; }
  .best-param-item { display: grid; gap: 7px; padding: 10px 12px; background: var(--paper); border: 1px solid var(--rule); border-radius: 11px; }
  .bp-top { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 6px; }
  .bp-name { font-size: 12px; font-weight: 600; color: var(--graphite); }
  .bp-values { display: inline-flex; align-items: center; gap: 5px; font-size: 11.5px; }
  .bp-old { color: var(--pencil); }
  .bp-arrow { color: var(--pencil); font-size: 10px; }
  .bp-new { color: var(--graphite); font-weight: 600; }
  .bp-new.changed { color: var(--selection); }
  .edge-warn { padding: 1px 6px; background: rgba(217, 119, 6, .14); border-radius: 999px; font-family: inherit; font-size: 10px; font-weight: 600; color: #b45309; }
  .bp-range { display: grid; grid-template-columns: auto 1fr auto; align-items: center; gap: 8px; }
  .bp-bound { font-size: 10px; color: var(--pencil); }
  .bp-track { position: relative; height: 6px; background: var(--paper-shade); border-radius: 999px; }
  .bp-span { position: absolute; top: 0; bottom: 0; background: color-mix(in srgb, var(--selection) 32%, transparent); border-radius: 999px; }
  .bp-dot { position: absolute; top: 50%; transform: translate(-50%, -50%); border-radius: 50%; }
  .bp-dot.current { width: 8px; height: 8px; background: #fff; border: 1.8px solid var(--pencil); z-index: 1; }
  .bp-dot.best { width: 10px; height: 10px; background: var(--selection); border: 2px solid #fff; box-shadow: 0 1px 3px rgba(18, 101, 176, .4); z-index: 2; }
  .bp-dot.best.edge { background: #d97706; box-shadow: 0 1px 3px rgba(217, 119, 6, .45); }

  /* Chart */
  .chart-card { padding: 14px 16px; background: color-mix(in srgb, var(--paper-shade) 34%, var(--paper)); border: 1px solid var(--rule); border-radius: 14px; }
  .chart-head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; margin-bottom: 10px; }
  .chart-legend { display: inline-flex; align-items: center; gap: 14px; font-size: 11px; color: var(--pencil); }
  .legend-item { display: inline-flex; align-items: center; gap: 5px; }
  .swatch { display: inline-block; }
  .swatch.line { width: 14px; height: 2.5px; background: var(--selection); border-radius: 2px; }
  .swatch.dot { width: 7px; height: 7px; border-radius: 50%; background: var(--graphite-soft); }
  .swatch.base { width: 14px; height: 0; border-top: 1.5px dashed var(--pencil); }

  .slice-param-chips { display: flex; flex-wrap: wrap; gap: 5px; }
  .slice-chip { padding: 3px 9px; background: var(--paper); border: 1px solid var(--rule); border-radius: 999px; font-size: 11px; color: var(--graphite-soft); }
  .slice-chip:hover { border-color: color-mix(in srgb, var(--selection) 45%, var(--rule-strong)); color: var(--selection); }
  .slice-chip.active { background: var(--selection-soft); border-color: color-mix(in srgb, var(--selection) 45%, transparent); color: var(--selection); font-weight: 600; }

  .chart-wrap { position: relative; }
  .chart-wrap svg { display: block; width: 100%; height: auto; max-height: 230px; overflow: visible; }
  .chart-grid { stroke: var(--rule); stroke-width: 1; }
  .chart-axis-text { fill: var(--pencil); font-size: 10px; }
  .chart-baseline { stroke: var(--pencil); stroke-width: 1.2; stroke-dasharray: 4 4; opacity: .7; }
  .chart-hover-guide { stroke: var(--selection); stroke-width: 1; stroke-dasharray: 3 3; opacity: .45; pointer-events: none; }
  .chart-best-line { fill: none; stroke: var(--selection); stroke-width: 2.4; stroke-linecap: round; stroke-linejoin: round; }
  .chart-dot { fill: #fff; stroke: var(--graphite-soft); stroke-width: 1.8; cursor: pointer; transition: r var(--dur-fast) var(--ease-spring), stroke var(--dur-fast) var(--ease-ios), fill var(--dur-fast) var(--ease-ios); }
  .chart-dot.best { fill: var(--pass); stroke: #fff; stroke-width: 2; }
  .chart-dot:hover, .chart-dot.hovered { stroke: var(--selection); fill: var(--selection-soft); }
  .chart-dot.selected { fill: var(--selection); stroke: #fff; stroke-width: 2; }

  .chart-tooltip {
    position: absolute;
    z-index: 5;
    transform: translate(-50%, calc(-100% - 12px));
    padding: 8px 11px;
    background: rgba(255, 255, 255, .92);
    backdrop-filter: blur(16px);
    -webkit-backdrop-filter: blur(16px);
    border: 1px solid color-mix(in srgb, var(--rule-strong) 80%, transparent);
    border-radius: 10px;
    box-shadow: 0 10px 24px -10px rgba(28, 32, 36, .28);
    pointer-events: none;
    white-space: nowrap;
  }
  .chart-tooltip.below { transform: translate(-50%, 14px); }
  .tt-head { display: flex; align-items: baseline; gap: 10px; font-size: 12px; color: var(--graphite); }
  .tt-params { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 4px; font-size: 10.5px; color: var(--pencil); }

  /* Export dock */
  .export-dock { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; padding: 12px 14px; background: color-mix(in srgb, var(--selection-soft) 55%, var(--paper)); border: 1px solid color-mix(in srgb, var(--selection) 20%, var(--rule)); border-radius: 12px; }
  .dock-left, .dock-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; }
  .dock-selected { font-size: 12px; color: var(--graphite-soft); }
  .dock-selected strong { color: var(--graphite); }

  /* Trials table */
  .table-section { display: grid; }
  .table-scroll { overflow-x: auto; border: 1px solid var(--rule); border-radius: 12px; }
  .ios-table { width: 100%; border-collapse: collapse; font-size: 12px; }
  .ios-table th { padding: 9px 12px; background: color-mix(in srgb, var(--paper-shade) 55%, var(--paper)); color: var(--pencil); font-size: 11px; font-weight: 600; text-align: left; border-bottom: 1px solid var(--rule); }
  .ios-table td { padding: 10px 12px; border-bottom: 1px solid var(--rule); vertical-align: middle; }
  .ios-table tr:last-child td { border-bottom: 0; }
  .ios-table.compact td, .ios-table.compact th { padding: 7px 10px; }
  .ios-table tbody tr { transition: background-color var(--dur-fast) var(--ease-ios); }
  .ios-table tbody tr.selectable-row { cursor: pointer; }
  .ios-table tbody tr.selectable-row:hover { background: color-mix(in srgb, var(--paper-shade) 40%, transparent); }
  .ios-table tbody tr.selected-row { background: var(--selection-soft); }
  .value-cell { font-weight: 600; color: var(--graphite); }
  .trial-num-cell { display: inline-flex; align-items: center; gap: 6px; }
  .best-badge { padding: 1px 6px; background: rgba(33, 131, 88, .14); color: var(--pass); border-radius: 999px; font-family: inherit; font-size: 10px; font-weight: 600; }
  .selected-badge { padding: 1px 6px; background: var(--selection); color: #fff; border-radius: 999px; font-family: inherit; font-size: 10px; font-weight: 600; }

  .param-chips { display: flex; flex-wrap: wrap; gap: 5px; }
  .param-chip { padding: 2px 7px; background: var(--paper-shade); border-radius: 6px; font-size: 11px; color: var(--graphite); }
  .param-chip em { font-style: normal; color: var(--pencil); }
  .trial-reason { margin: 5px 0 0; font-size: 11px; color: var(--failure); }

  .dash-footer { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; }
  .pager { display: inline-flex; align-items: center; gap: 10px; }
  .pager-label { font-size: 12px; color: var(--pencil); }
  .delete-zone { display: inline-flex; align-items: center; gap: 10px; }
  .usage-hint { font-size: 11px; color: var(--pencil); }

  @media (max-width: 900px) {
    .target-row { grid-template-columns: 1fr; }
    .kpi-grid { grid-template-columns: 1fr; }
  }
</style>
