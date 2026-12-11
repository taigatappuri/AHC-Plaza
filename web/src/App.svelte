<script lang="ts">
  import { tick } from 'svelte'
  import AppHeader from './components/AppHeader.svelte'
  import ComparePage from './components/ComparePage.svelte'
  import InputCreatePage from './components/InputCreatePage.svelte'
  import RunCommand from './components/RunCommand.svelte'
  import RunDetail from './components/RunDetail.svelte'
  import RunTable from './components/RunTable.svelte'
  import SettingsPage from './components/SettingsPage.svelte'
  import TuningPage from './components/TuningPage.svelte'
  import WorkersPanel from './components/WorkersPanel.svelte'
  import { errorMessage, HTTPError, requestJSON, requestText } from './lib/api'
  import { comparisonPairHint, selectComparisonRuns } from './lib/comparison-runs'
  import { shortId, statusLabel } from './lib/formatters'
  import type { CaseResult, Comparison, ConfigData, DraftCondition, InputGenerateRequest, InputGenerateResult, InputGenerator, InputFeatureDefinition, Run, RunProgress, RunStatistics, Tab, TabDefinition, FeatureCondition, FeatureData, WorkersState } from './lib/types'

  type RunDetailResponse = {
    run: Run
    cases: CaseResult[]
    statistics: RunStatistics
    feature_data: FeatureData
    result?: { error?: string } | null
  }
  type RunLogs = { stdout: string; stderr: string }
  type RunStatusEvent = Partial<Pick<Run, 'run_number' | 'created_at'>> & {
    status: string
    error?: string
    progress?: RunProgress
  }

  const applyRunStatus = (run: Run, status: RunStatusEvent): Run => ({
    ...run,
    status: status.status,
    run_number: status.run_number ?? run.run_number,
    created_at: status.created_at ?? run.created_at
  })

  let activeTab: Tab = 'overview'
  let navDirection: 'none' | 'forward' | 'backward' | 'push' | 'pop' = 'none'
  let transitionEpoch = 0
  let runs: Run[] = []
  let runsRefreshing = false
  let runListRequest = 0
  let includeTuning = false
  let detailRequest: { id: string; open: boolean; controller: AbortController } | null = null
  let selectedRun: Run | null = null
  let caseResults: CaseResult[] = []
  let runStatistics: RunStatistics | null = null
  let featureData: FeatureData | null = null
  let source = ''
  let logs = { stdout: '', stderr: '' }
  let runError = ''
  let configData: ConfigData | null = null
  let analysisFeatures: InputFeatureDefinition[] = []
  let comparison: Comparison | null = null
  let comparisonRequest: AbortController | null = null
  let comparisonError = ''
  let compareConditions: DraftCondition[] = []
  let message = ''
  let loading = false
  let solver = 'solver/main.cpp'
  let solvers: string[] = []
  let solverLoading = false
  let solverError = ''
  let inputDirectories: string[] = []
  let inputDirectoryLoading = false
  let inputDirectoryError = ''
  let inputDir = ''
  let inputGenerators: InputGenerator[] = []
  let inputGeneratorLoading = false
  let inputGeneratorError = ''
  let inputGenerationResult: InputGenerateResult | null = null
  let inputGenerating = false
  let threads = 0
  let timeoutMilliseconds = 2000
  let comment = ''
  let compareA = ''
  let compareB = ''
  let keepComparisonSelection = false
  $: if (activeTab !== 'compare' && (comparisonRequest || comparisonError)) invalidateComparison()
  let eventSource: EventSource | null = null
  let lastLogRefresh = 0
  let logRefreshInFlight = false
  let runQuery = ''
  let showingRunDetail = false
  let workersState: WorkersState | null = null
  let workersOpened = false
  $: if (activeTab === 'workers') workersOpened = true
  let executionTarget: 'local' | 'distributed_all' | 'distributed_remote' = 'local'
  let runProgress: RunProgress | null = null

  const tabs: TabDefinition[] = [
    { id: 'overview', label: '実行', hint: '実行を開始' },
    { id: 'detail', label: '履歴', hint: 'Runの履歴を確認' },
    { id: 'compare', label: '比較', hint: 'Runを比較' },
    { id: 'tuning', label: 'チューニング', hint: 'Optunaで定数を調整' },
    { id: 'input', label: '入力', hint: '入力ケースを生成' },
    { id: 'workers', label: '計算資源', hint: '分散実行ノードを管理' },
    { id: 'settings', label: '設定', hint: 'プロジェクト設定を変更' }
  ]

  $: currentPageTitle = ({
    overview: '実行',
    detail: showingRunDetail ? '実行の詳細' : '履歴',
    compare: '比較',
    input: '入力生成',
    tuning: 'チューニング',
    workers: '計算資源',
    settings: '設定'
  })[activeTab]

  $: enabledWorkerCount = workersState?.workers.filter((w) => w.enabled).length ?? 0
  $: if (enabledWorkerCount === 0 && executionTarget === 'distributed_remote') {
    executionTarget = 'local'
  }

  $: analysisFeatures = configData ? [
    ...configData.input_format.variables.map((variable) => ({ ...variable, kind: 'position' as const })),
    ...configData.input_format.features.map((feature) => ({ name: feature.name, kind: 'cpp' as const, source: feature.source }))
  ] : []

  async function loadRuns(keepIDs: string[] = activeTab === 'compare' && keepComparisonSelection ? [compareA, compareB] : []) {
    const request = ++runListRequest
    const latestRuns = await requestJSON<Run[]>(`/api/runs?include_tuning=${includeTuning}`)
    // 一覧の上限より古いRunも、比較に使用中なら詳細から統計を補う。
    for (const id of keepIDs) {
      if (!id || latestRuns.some(run => run.id === id)) continue
      try {
        const { run, statistics } = await requestJSON<RunDetailResponse>(`/api/runs/${encodeURIComponent(id)}`)
        latestRuns.push({ ...run, ...statistics })
      } catch (error) {
        if (!(error instanceof HTTPError && error.status === 404)) throw error
      }
    }
    if (request !== runListRequest) return
    runs = latestRuns
    const { a, b } = keepComparisonSelection
      ? selectComparisonRuns(runs, compareA, compareB)
      : selectComparisonRuns(runs)
    if (a !== compareA || b !== compareB) {
      invalidateComparison()
      compareA = a
      compareB = b
    }
    if (selectedRun) {
      const latest = runs.find((run) => run.id === selectedRun?.id)
      if (latest) selectedRun = latest
    }
  }

  async function compareTuningRuns(a: string, b: string) {
    if (!a || !b || a === b) return
    includeTuning = true
    await loadRuns([a, b])
    if (activeTab !== 'tuning') return
    const hint = comparisonPairHint(runs, a, b)
    if (hint) throw new Error(hint)
    compareConditions = []
    compareA = a
    compareB = b
    navigateTo('compare')
    await compareRuns(a, b)
  }
  async function refreshRuns() {
    if (runsRefreshing) return
    runsRefreshing = true
    message = ''
    try {
      await loadRuns()
    } catch (error) {
      message = errorMessage(error)
    } finally {
      runsRefreshing = false
    }
  }

  async function loadConfig() {
    configData = await requestJSON<ConfigData>('/api/config')
    resetRunDefaults()
  }

  async function loadWorkers() {
    workersState = await requestJSON<WorkersState>('/api/workers')
  }

  function resetRunDefaults() {
    if (!configData) return
    threads = configData.execution.threads
    timeoutMilliseconds = configData.execution.timeout_ms
  }

  async function loadSolvers() {
    solverLoading = true
    solverError = ''
    try {
      const response = await requestJSON<{ solvers: string[] }>('/api/solvers')
      solvers = response.solvers
      if (!solvers.includes(solver)) solver = solvers[0] ?? ''
    } catch (error) {
      solvers = []
      solver = ''
      solverError = errorMessage(error)
    } finally {
      solverLoading = false
    }
  }

  async function loadInputDirectories() {
    inputDirectoryLoading = true
    inputDirectoryError = ''
    try {
      const response = await requestJSON<{ input_directories: string[] }>('/api/input-directories')
      inputDirectories = response.input_directories
      if (!inputDirectories.includes(inputDir)) inputDir = inputDirectories[0] ?? ''
    } catch (error) {
      inputDirectories = []
      inputDirectoryError = errorMessage(error)
    } finally {
      inputDirectoryLoading = false
    }
  }

  async function loadInputGenerators() {
    inputGeneratorLoading = true
    inputGeneratorError = ''
    try {
      const response = await requestJSON<{ generators: InputGenerator[] }>('/api/input-generators')
      inputGenerators = response.generators
    } catch (error) {
      inputGenerators = []
      inputGeneratorError = errorMessage(error)
    } finally {
      inputGeneratorLoading = false
    }
  }

  async function generateInputCases(input: InputGenerateRequest) {
    inputGenerating = true
    inputGenerationResult = null
    inputGeneratorError = ''
    try {
      const result = await requestJSON<InputGenerateResult>('/api/input-generate-tool', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input)
      })
      inputGenerationResult = result
      await loadInputDirectories()
      inputDir = result.output_dir
      message = `入力を${result.case_count}件生成`
    } catch (error) {
      inputGeneratorError = errorMessage(error)
    } finally {
      inputGenerating = false
    }
  }

  async function saveConfig(config: ConfigData) {
    const saved = await requestJSON<ConfigData>('/api/config', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(config)
    })
    const scoringChanged = configData?.score.include_invalid_cases !== saved.score.include_invalid_cases
    configData = saved
    if (scoringChanged) {
      invalidateComparison()
      await loadRuns(keepComparisonSelection ? [compareA, compareB] : [])
    }
    await loadSolvers()
    await loadInputDirectories()
    return saved
  }

  async function loadRunDetail(id: string, open: boolean) {
    detailRequest?.controller.abort()
    const controller = new AbortController()
    detailRequest = { id, open, controller }
    const path = `/api/runs/${encodeURIComponent(id)}`
    try {
      const [detail, snapshot, latestLogs] = await Promise.all([
        requestJSON<RunDetailResponse>(path, { signal: controller.signal }),
        requestText(`${path}/source`, true, controller.signal).catch(() => ''),
        requestJSON<RunLogs>(`${path}/logs`, { signal: controller.signal })
      ])
      if (controller.signal.aborted) return
      selectedRun = detail.run
      caseResults = detail.cases
      runStatistics = detail.statistics
      featureData = detail.feature_data
      runError = detail.result?.error ?? ''
      source = snapshot
      logs = latestLogs
      if (open) {
        navDirection = 'push'
        showingRunDetail = true
        activeTab = 'detail'
        transitionEpoch += 1
      }
    } catch (error) {
      if (!controller.signal.aborted) message = errorMessage(error)
    } finally {
      if (detailRequest?.controller === controller) detailRequest = null
    }
  }

  function navigateTo(nextTab: Tab, detailOpen?: boolean) {
    detailRequest?.controller.abort()
    detailRequest = null
    const prevIdx = tabs.findIndex((t) => t.id === activeTab)
    const nextIdx = tabs.findIndex((t) => t.id === nextTab)
    if (nextTab === activeTab && detailOpen !== undefined && detailOpen !== showingRunDetail) {
      navDirection = detailOpen ? 'push' : 'pop'
      showingRunDetail = detailOpen
      transitionEpoch += 1
      return
    }
    if (nextTab !== activeTab) {
      navDirection = nextIdx >= prevIdx ? 'forward' : 'backward'
      activeTab = nextTab
      if (detailOpen !== undefined) showingRunDetail = detailOpen
      transitionEpoch += 1
    }
  }

  function openRunDetail(run: Run) {
    return loadRunDetail(run.id, true)
  }

  async function refreshLogs(runId: string) {
    const now = Date.now()
    if (selectedRun?.id !== runId || detailRequest || logRefreshInFlight || now - lastLogRefresh < 1000) return
    logRefreshInFlight = true
    lastLogRefresh = now
    try {
      const latestLogs = await requestJSON<RunLogs>(`/api/runs/${encodeURIComponent(runId)}/logs`)
      if (selectedRun?.id === runId && !detailRequest) logs = latestLogs
    } finally {
      logRefreshInFlight = false
    }
  }

  async function startRun() {
    if (loading) return
    loading = true
    runProgress = null
    message = ''
    const distributed = executionTarget !== 'local'
    const includeLocal = executionTarget === 'distributed_all'
    try {
      const result = await requestJSON<{ run_id: string; status: string }>('/api/runs', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          solver,
          input_dir: inputDir,
          threads,
          timeout_ms: timeoutMilliseconds,
          comment,
          distributed,
          include_local: distributed ? includeLocal : undefined,
          schedule_mode: distributed ? workersState?.settings.default_schedule_mode : undefined,
          time_scaling: distributed ? workersState?.settings.time_scaling : undefined
        })
      })
      message = `Run ${shortId(result.run_id)} を開始`
      eventSource?.close()
      const stream = new EventSource(`/api/runs/${result.run_id}/events`)
      eventSource = stream
      stream.addEventListener('status', async (event) => {
        if (eventSource !== stream) return
        const status = JSON.parse((event as MessageEvent).data) as RunStatusEvent
        if (status.progress) runProgress = status.progress
        message = status.error
          ? `Run ${shortId(result.run_id)}: ${status.error}`
          : `Run ${shortId(result.run_id)}: ${statusLabel(status.status)}`
        if (status.error && selectedRun?.id === result.run_id) runError = status.error
        runs = runs.map((item) => item.id === result.run_id ? applyRunStatus(item, status) : item)
        if (selectedRun && selectedRun.id === result.run_id) {
          selectedRun = applyRunStatus(selectedRun, status)
        }
        const finished = ['succeeded', 'partial', 'failed', 'cancelled'].includes(status.status)
        if (finished) stream.close()
        try {
          if (finished || (!runs.some(item => item.id === result.run_id) && status.status !== 'queued')) await loadRuns()
          if (eventSource !== stream) return
          if (finished) {
            const current = runs.find(item => item.id === result.run_id)
            if (current && detailRequest?.id === current.id) {
              await loadRunDetail(current.id, detailRequest.open)
            } else if (current && !detailRequest && selectedRun?.id === current.id) {
              await loadRunDetail(current.id, false)
            }
          } else {
            await refreshLogs(result.run_id)
          }
        } catch (error) {
          if (eventSource === stream) message = errorMessage(error)
        } finally {
          if (finished && eventSource === stream) {
            eventSource = null
            loading = false
            runProgress = null
          }
        }
      })
      stream.onerror = () => {
        if (eventSource !== stream) return
        if (stream.readyState === EventSource.CLOSED) {
          eventSource = null
          loading = false
          message = '実行状況を取得できません。履歴からRunを確認してください。'
        } else {
          message = '実行状況に再接続しています…'
        }
      }
    } catch (error) {
      message = errorMessage(error)
      loading = false
    }
  }

  async function cancelRun() {
    const runID = selectedRun?.id
    if (!runID) return
    try {
      await requestJSON<{ run_id: string; status: string }>(`/api/runs/${encodeURIComponent(runID)}/cancel`, { method: 'POST' })
      message = `停止要求: ${shortId(runID)}`
    } catch (error) {
      message = errorMessage(error)
    }
  }

  async function updateRunComment(comment: string) {
    if (!selectedRun) return
    const updated = await requestJSON<Run>(`/api/runs/${encodeURIComponent(selectedRun.id)}/comment`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ comment })
    })
    if (selectedRun?.id === updated.id) selectedRun = { ...selectedRun, comment: updated.comment }
    runs = runs.map((run) => run.id === updated.id ? { ...run, comment: updated.comment } : run)
    message = 'コメントを更新しました'
  }

  async function configureInputFormat() {
    navigateTo('settings')
    await tick()
    document.getElementById('config-input-format')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  }

  function invalidateComparison() {
    comparisonRequest?.abort()
    comparisonRequest = null
    comparison = null
    comparisonError = ''
  }

  function editComparison() {
    keepComparisonSelection = true
    invalidateComparison()
  }

  async function compareRuns(runA: string, runB: string, conditions: FeatureCondition[] = []) {
    invalidateComparison()
    if (comparisonPairHint(runs, runA, runB)) return
    keepComparisonSelection = true
    const request = new AbortController()
    comparisonRequest = request
    try {
      const result = await requestJSON<Comparison>('/api/compare', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        signal: request.signal,
        body: JSON.stringify({ run_a: runA, run_b: runB, conditions })
      })
      if (!request.signal.aborted && result.run_a === compareA && result.run_b === compareB) comparison = result
    } catch (error) {
      if (!request.signal.aborted) comparisonError = errorMessage(error)
    } finally {
      if (comparisonRequest === request) comparisonRequest = null
    }
  }

  void loadRuns().catch((error) => { message = errorMessage(error) })
  void loadConfig().catch((error) => { message = errorMessage(error) })
  void loadWorkers().catch((error) => { message = errorMessage(error) })
  void loadSolvers().catch((error) => { solverError = errorMessage(error) })
  void loadInputDirectories().catch((error) => { inputDirectoryError = errorMessage(error) })
  void loadInputGenerators()
</script>

<div class="app-shell">
  <AppHeader
    {tabs}
    activeTab={activeTab}
    problem={configData?.project.problem ?? ''}
    onNavigate={(tab) => navigateTo(tab, tab === 'detail' ? false : undefined)}
  />

  <main class="main-content">
    <header class="page-heading">
      {#key currentPageTitle}
        <h1 class="heading-swap">{currentPageTitle}</h1>
      {/key}
      {#if activeTab === 'compare' || (activeTab === 'detail' && !showingRunDetail)}
        <button class="context-action" type="button" onclick={refreshRuns} disabled={runsRefreshing}>{runsRefreshing ? '更新中…' : '更新'}</button>
      {/if}
    </header>

    <div>
      {#if message}<div class="notice">{message}</div>{/if}

      {#if activeTab !== 'workers'}
        {#key `${activeTab}:${activeTab === 'detail' ? showingRunDetail : ''}:${transitionEpoch}`}
          <div class="view-stage" class:dir-forward={navDirection === 'forward'} class:dir-backward={navDirection === 'backward'} class:dir-push={navDirection === 'push'} class:dir-pop={navDirection === 'pop'}>
            {#if activeTab === 'overview'}
              <RunCommand bind:solver {solvers} {solverLoading} {solverError} onRefreshSolvers={loadSolvers} {inputDirectories} inputRoot={configData?.execution.default_input_dir ?? 'ahc-plaza/inputs'} {inputDirectoryLoading} {inputDirectoryError} onRefreshInputDirectories={loadInputDirectories} bind:inputDir bind:threads bind:timeoutMilliseconds bind:comment bind:executionTarget {enabledWorkerCount} scheduleMode={workersState?.settings.default_schedule_mode ?? 'deterministic'} timeScaling={workersState?.settings.time_scaling ?? false} {runProgress} {loading} defaultsAvailable={configData !== null} onConfigureWorkers={() => navigateTo('workers')} onResetDefaults={resetRunDefaults} onSubmit={startRun} />
              <section class="recent-runs">
                <header class="section-heading"><h2>直近の実行履歴</h2><button class="context-action" type="button" onclick={refreshRuns} disabled={runsRefreshing}>{runsRefreshing ? '更新中…' : '更新'}</button></header>
                <RunTable runs={runs.slice(0, 5)} objective={configData?.project.objective ?? 'max'} compact onSelect={openRunDetail} />
              </section>

            {:else if activeTab === 'tuning'}
              <TuningPage {solvers} {workersState} objective={configData?.project.objective ?? 'max'} onOpenRun={(id) => loadRunDetail(id, true)} onCompare={compareTuningRuns} />
            {:else if activeTab === 'input'}
              <InputCreatePage generators={inputGenerators} {inputGeneratorLoading} error={inputGeneratorError} result={inputGenerationResult} defaultOutputDir={configData?.execution.default_input_dir ?? 'ahc-plaza/inputs'} loading={inputGenerating} onGenerate={generateInputCases} />
            {:else if activeTab === 'detail'}
              {#if showingRunDetail}
                <RunDetail {selectedRun} {caseResults} {runStatistics} {featureData} {source} {logs} {runError} onCancel={cancelRun} onBack={() => navigateTo('detail', false)} onUpdateComment={updateRunComment} onConfigureInputFormat={configureInputFormat} />
              {:else}
                <label class="history-tuning-toggle"><input type="checkbox" bind:checked={includeTuning} onchange={refreshRuns} /> チューニング時の実行も含む</label>
                <RunTable bind:query={runQuery} {runs} objective={configData?.project.objective ?? 'max'} onSelect={openRunDetail} />
              {/if}
            {:else if activeTab === 'compare'}
              <ComparePage bind:compareA bind:compareB bind:conditions={compareConditions} {runs} {comparison} error={comparisonError} features={analysisFeatures} objective={configData?.project.objective ?? 'max'} loading={comparisonRequest !== null} onCompare={compareRuns} onInvalidate={editComparison} onConfigureInputFormat={configureInputFormat} />
            {:else if activeTab === 'settings'}
              <SettingsPage {configData} onSave={saveConfig} />
            {/if}
          </div>
        {/key}
      {/if}
      {#if workersOpened}
        <div
          hidden={activeTab !== 'workers'}
          class="view-stage"
          class:dir-forward={activeTab === 'workers' && navDirection === 'forward'}
          class:dir-backward={activeTab === 'workers' && navDirection === 'backward'}
        >
          <WorkersPanel {workersState} onRefresh={loadWorkers} />
        </div>
      {/if}
    </div>
  </main>
</div>
