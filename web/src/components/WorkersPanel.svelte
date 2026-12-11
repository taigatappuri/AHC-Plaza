<script lang="ts">
  import { onDestroy, onMount } from 'svelte'
  import { errorMessage, HTTPError, requestJSON } from '../lib/api'
  import type { DiscoveredPeer, WorkerActionJob, WorkerHealth, WorkerNode, WorkersGlobalSettings, WorkersState } from '../lib/types'
  import AppleSelect from './AppleSelect.svelte'

  const setupModeOptions = [
    { value: 'auto', label: '自動', description: 'Docker 優先' },
    { value: 'docker', label: 'Docker', description: 'コンテナ実行' },
    { value: 'native', label: 'ネイティブ', description: '直接実行' }
  ]
  const scheduleModeOptions = [
    { value: 'deterministic', label: '決定的（推奨）', description: '同じケースを同じノードで実行' },
    { value: 'dynamic', label: '動的', description: '空きノードから順に実行' }
  ]

  export let workersState: WorkersState | null = null
  export let onRefresh: () => Promise<void> = async () => {}

  let message = ''
  let error = ''
  let busy = false
  let addMode: 'ssh' | 'manual' = 'ssh'

  // グローバル設定ドラフト
  let settingsDraft: WorkersGlobalSettings = {
    default_schedule_mode: 'deterministic',
    include_local: true,
    time_scaling: false,
    local_threads: 0,
    local_benchmark_score: 0,
    local_benchmark_at: ''
  }
  let syncedSettings: WorkersGlobalSettings | null = null
  let savingSettings = false
  let benchLocalRunning = false

  // SSH 自動セットアップフォーム
  let setupTarget = ''
  let setupName = ''
  let setupMode: 'auto' | 'docker' | 'native' = 'auto'
  let setupWorkerPort = 9090
  let setupPublicHost = ''
  let setupThreads = 0
  let setupSSHPort = 0
  let setupSSHUser = ''
  let setupSSHKeyPath = ''
  let setupDockerImage = ''
  let setupRunBenchmark = true
  let peers: DiscoveredPeer[] = []
  let discoveringPeers = false

  // 手動追加フォーム
  let connectURI = ''
  let manualName = ''
  let manualURL = ''
  let manualToken = ''
  let manualThreads = 0
  let manualTestFirst = true

  // ジョブ監視（セットアップ・アンインストール共通）
  let activeJob: WorkerActionJob | null = null
  let jobPollTimer: ReturnType<typeof setTimeout> | undefined
  let passwordInput = ''
  let submittingPassword = false
  let startingJob = false
  let destroyed = false
  const jobStorageKey = 'ahc-plaza.worker-job-id'

  // ノード別状態
  let healthByID: Record<string, WorkerHealth> = {}
  let busyNodeID = ''
  let editingNodeID = ''
  let editInitialSpeed = 0
  let editDraft = { name: '', url: '', token: '', threads: 0, speed_factor: 0, group: '' }
  let uninstallRemoveData = false

  function syncSettings(next: WorkersGlobalSettings) {
    const previous = syncedSettings
    if (previous === next) return
    settingsDraft = {
      ...next,
      // 再計測や一覧更新の途中でも、保存前の編集は保持する。
      local_threads: previous && settingsDraft.local_threads !== previous.local_threads ? settingsDraft.local_threads : next.local_threads,
      default_schedule_mode: previous && settingsDraft.default_schedule_mode !== previous.default_schedule_mode ? settingsDraft.default_schedule_mode : next.default_schedule_mode,
      include_local: previous && settingsDraft.include_local !== previous.include_local ? settingsDraft.include_local : next.include_local,
      time_scaling: previous && settingsDraft.time_scaling !== previous.time_scaling ? settingsDraft.time_scaling : next.time_scaling
    }
    syncedSettings = next
  }

  $: if (workersState) syncSettings(workersState.settings)
  $: validLocalThreads = Number.isInteger(settingsDraft.local_threads) && settingsDraft.local_threads >= 0

  onMount(() => {
    void loadPeers()
    const id = sessionStorage.getItem(jobStorageKey)
    if (id) {
      startingJob = true
      void pollJob(id)
    }
  })

  onDestroy(() => {
    destroyed = true
    if (jobPollTimer) clearTimeout(jobPollTimer)
  })

  async function loadPeers() {
    discoveringPeers = true
    try {
      const res = await requestJSON<{ peers: DiscoveredPeer[] }>('/api/workers/discover')
      peers = res.peers ?? []
    } catch {
      peers = []
    } finally {
      discoveringPeers = false
    }
  }

  async function saveSettings() {
    savingSettings = true
    error = ''
    message = ''
    try {
      await requestJSON('/api/workers/settings', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(settingsDraft)
      })
      await onRefresh()
      message = '設定を保存しました'
    } catch (reason) {
      error = errorMessage(reason)
    } finally {
      savingSettings = false
    }
  }

  async function benchmarkLocal() {
    benchLocalRunning = true
    error = ''
    message = ''
    try {
      const res = await requestJSON<{ benchmark: { score: number; threads: number; method: string } }>('/api/workers/benchmark-local', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ local_threads: settingsDraft.local_threads })
      })
      await onRefresh()
      message = `ローカル基準を計測しました（${res.benchmark.threads}並列）`
    } catch (reason) {
      error = errorMessage(reason)
    } finally {
      benchLocalRunning = false
    }
  }

  async function startSetup() {
    if (!setupTarget.trim() || startingJob || jobRunning) return
    startingJob = true
    error = ''
    message = ''
    try {
      const job = await requestJSON<WorkerActionJob>('/api/workers/setup', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          target: setupTarget.trim(),
          name: setupName.trim(),
          mode: setupMode,
          worker_port: setupWorkerPort,
          public_host: setupPublicHost.trim(),
          threads: setupThreads,
          ssh_port: setupSSHPort,
          ssh_user: setupSSHUser.trim(),
          ssh_key_path: setupSSHKeyPath.trim(),
          docker_image: setupDockerImage.trim(),
          run_benchmark: setupRunBenchmark
        })
      })
      trackJob(job)
    } catch (reason) {
      error = errorMessage(reason)
    } finally {
      startingJob = false
    }
  }

  function trackJob(job: WorkerActionJob) {
    activeJob = job
    passwordInput = ''
    sessionStorage.setItem(jobStorageKey, job.id)
    scheduleJobPoll(job.id)
  }

  function scheduleJobPoll(jobID: string) {
    if (destroyed) return
    if (jobPollTimer) clearTimeout(jobPollTimer)
    jobPollTimer = setTimeout(() => { void pollJob(jobID) }, 800)
  }

  async function pollJob(jobID: string) {
    try {
      const job = await requestJSON<WorkerActionJob>(`/api/workers/jobs/${encodeURIComponent(jobID)}`)
      if (destroyed || sessionStorage.getItem(jobStorageKey) !== jobID) return
      activeJob = job
      startingJob = false
      if (job.status === 'running' || job.status === 'needs_ssh_password' || job.status === 'needs_sudo_password') {
        scheduleJobPoll(jobID)
        return
      }
      sessionStorage.removeItem(jobStorageKey)
      if (job.status === 'succeeded') {
        message = job.kind === 'setup' ? 'セットアップ完了' : 'アンインストール完了'
        if (job.kind === 'setup') {
          setupTarget = ''
          setupName = ''
          setupPublicHost = ''
        }
        await onRefresh()
      } else if (job.error) {
        error = job.error
      }
    } catch (reason) {
      if (destroyed) return
      error = errorMessage(reason)
      if (reason instanceof HTTPError && reason.status === 404) {
        sessionStorage.removeItem(jobStorageKey)
        activeJob = null
        startingJob = false
      } else if (sessionStorage.getItem(jobStorageKey) === jobID) {
        scheduleJobPoll(jobID)
      }
    }
  }

  async function submitJobPassword(cancel = false) {
    if (!activeJob || submittingPassword) return
    submittingPassword = true
    error = ''
    try {
      await requestJSON(`/api/workers/jobs/${encodeURIComponent(activeJob.id)}/credentials`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ password: cancel ? '' : passwordInput, cancel })
      })
      passwordInput = ''
      activeJob = { ...activeJob, status: 'running', prompt: '' }
      scheduleJobPoll(activeJob.id)
    } catch (reason) {
      error = errorMessage(reason)
    } finally {
      submittingPassword = false
    }
  }

  async function cancelJob() {
    if (!activeJob) return
    try {
      await requestJSON(`/api/workers/jobs/${encodeURIComponent(activeJob.id)}/cancel`, { method: 'POST' })
    } catch (reason) {
      error = errorMessage(reason)
    }
  }

  async function addManualWorker() {
    busy = true
    error = ''
    message = ''
    try {
      const body = connectURI.trim()
        ? { connect_uri: connectURI.trim(), test_first: manualTestFirst }
        : { name: manualName.trim(), url: manualURL.trim(), token: manualToken.trim(), threads: manualThreads, test_first: manualTestFirst }
      const res = await requestJSON<{ worker: WorkerNode; health?: WorkerHealth }>('/api/workers', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body)
      })
      if (res.health) healthByID = { ...healthByID, [res.worker.id]: res.health }
      connectURI = ''
      manualName = ''
      manualURL = ''
      manualToken = ''
      await onRefresh()
      message = `${res.worker.name} を追加しました`
    } catch (reason) {
      error = errorMessage(reason)
    } finally {
      busy = false
    }
  }

  async function toggleEnabled(node: WorkerNode) {
    busyNodeID = node.id
    error = ''
    try {
      await requestJSON(`/api/workers/${encodeURIComponent(node.id)}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ enabled: !node.enabled })
      })
      await onRefresh()
    } catch (reason) {
      error = errorMessage(reason)
    } finally {
      busyNodeID = ''
    }
  }

  async function testNode(node: WorkerNode) {
    busyNodeID = node.id
    error = ''
    message = ''
    try {
      const res = await requestJSON<{ health: WorkerHealth }>(`/api/workers/${encodeURIComponent(node.id)}/test`, { method: 'POST' })
      healthByID = { ...healthByID, [node.id]: res.health }
      message = `${node.name}: 接続 OK (${res.health.os}/${res.health.arch}, ${res.health.num_cpu}コア)`
    } catch (reason) {
      error = `${node.name}: ${errorMessage(reason)}`
    } finally {
      busyNodeID = ''
    }
  }

  async function benchmarkNode(node: WorkerNode) {
    busyNodeID = node.id
    error = ''
    message = ''
    try {
      const res = await requestJSON<{ benchmark: { score: number; threads: number; method: string } }>(`/api/workers/${encodeURIComponent(node.id)}/benchmark`, { method: 'POST' })
      await onRefresh()
      const localBench = workersState?.settings.local_benchmark_score ?? 0
      const ratio = localBench > 0 ? res.benchmark.score / localBench : 0
      message = ratio > 0
        ? `${node.name}: 計測完了（ローカル比 ${ratio.toFixed(1)}倍 / ${res.benchmark.threads}並列）`
        : `${node.name}: 計測完了（${res.benchmark.threads}並列・ローカル計測後に速度比を算出）`
    } catch (reason) {
      error = `${node.name}: ${errorMessage(reason)}`
    } finally {
      busyNodeID = ''
    }
  }

  function toggleEdit(node: WorkerNode) {
    if (editingNodeID === node.id) {
      editingNodeID = ''
      return
    }
    editingNodeID = node.id
    editInitialSpeed = node.speed_factor_mode === 'auto' ? 0 : node.speed_factor
    editDraft = {
      name: node.name,
      url: node.url,
      token: '',
      threads: node.threads,
      speed_factor: editInitialSpeed,
      group: node.group
    }
  }

  async function saveEdit(node: WorkerNode) {
    const parsedThreads = Number(editDraft.threads)
    const parsedSpeed = Number(editDraft.speed_factor)
    if (!editDraft.name.trim() || !editDraft.url.trim()) {
      error = '名前と URL は必須です'
      return
    }
    if (!Number.isInteger(parsedThreads) || parsedThreads < 0) {
      error = 'スレッド数は 0 以上の整数にしてください'
      return
    }
    if (!Number.isFinite(parsedSpeed) || parsedSpeed < 0) {
      error = '速度比は 0 以上の数値にしてください'
      return
    }
    busyNodeID = node.id
    error = ''
    try {
      await requestJSON(`/api/workers/${encodeURIComponent(node.id)}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          ...editDraft,
          threads: parsedThreads,
          speed_factor: parsedSpeed === editInitialSpeed ? undefined : parsedSpeed,
          speed_factor_mode: parsedSpeed === editInitialSpeed ? undefined : (parsedSpeed > 0 ? 'manual' : 'auto')
        })
      })
      editingNodeID = ''
      await onRefresh()
      message = `${editDraft.name} を更新しました`
    } catch (reason) {
      error = errorMessage(reason)
    } finally {
      busyNodeID = ''
    }
  }

  async function removeNode(node: WorkerNode) {
    if (!confirm(`"${node.name}" の登録を解除しますか？（リモートプロセスは停止しません）`)) return
    busyNodeID = node.id
    error = ''
    try {
      await requestJSON(`/api/workers/${encodeURIComponent(node.id)}`, { method: 'DELETE' })
      if (editingNodeID === node.id) editingNodeID = ''
      await onRefresh()
      message = `${node.name} を解除しました`
    } catch (reason) {
      error = errorMessage(reason)
    } finally {
      busyNodeID = ''
    }
  }

  async function uninstallNode(node: WorkerNode) {
    if (startingJob || jobRunning) return
    const dataNote = uninstallRemoveData ? '（キャッシュも削除）' : '（キャッシュ保持）'
    if (!confirm(`"${node.name}" (${node.ssh_host}) のワーカーを停止・削除しますか？${dataNote}`)) return
    startingJob = true
    error = ''
    message = ''
    try {
      const job = await requestJSON<WorkerActionJob>(`/api/workers/${encodeURIComponent(node.id)}/uninstall`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ remove_data: uninstallRemoveData })
      })
      editingNodeID = ''
      trackJob(job)
    } catch (reason) {
      error = errorMessage(reason)
    } finally {
      startingJob = false
    }
  }

  function resolveSpeedRatio(node: WorkerNode, localBench: number): number | null {
    if (node.speed_factor > 0) return node.speed_factor
    if (node.benchmark_score > 0 && localBench > 0) return node.benchmark_score / localBench
    return null
  }

  function formatThreads(node: WorkerNode): string {
    if (node.threads > 0) return `${node.threads}並列`
    if (node.benchmark_threads > 0) return `自動 (${node.benchmark_threads}並列)`
    return '並列 自動'
  }

  function speedTooltip(node: WorkerNode, ratio: number | null, localBench: number): string {
    if (ratio !== null) {
      const detail = node.speed_factor_mode === 'manual' ? '（手動設定）' : `（計測並列数: ${node.benchmark_threads}）`
      return `このPC（ローカル）を 1.0倍 とした処理速度比: ${ratio.toFixed(2)}倍 ${detail}`
    }
    if (node.benchmark_score > 0 && localBench === 0) {
      return '下の「ローカル計測」を実行すると、このPCとの速度比を表示します'
    }
    return '「計測」を押すとこのPCとの処理速度比を測定します'
  }

  function formatEndpoint(rawURL: string): string {
    return rawURL.replace(/^http:\/\//, '')
  }

  function formatSSHShort(sshHost: string, rawURL: string): string {
    if (!sshHost) return ''
    try {
      const urlHost = new URL(rawURL).hostname
      const at = sshHost.indexOf('@')
      if (at > 0 && sshHost.slice(at + 1) === urlHost) {
        return `SSH: ${sshHost.slice(0, at)}`
      }
    } catch {
      // ignore URL parse error
    }
    return `SSH: ${sshHost}`
  }

  function missingTools(h: WorkerHealth): string[] {
    const missing: string[] = []
    if (!h.has_pahcer) missing.push('pahcer')
    if (!h.has_gxx) missing.push('g++')
    if (!h.has_cargo) missing.push('cargo')
    return missing
  }

  function jobStatusLabel(status: WorkerActionJob['status']): string {
    switch (status) {
      case 'running': return '実行中'
      case 'needs_ssh_password':
      case 'needs_sudo_password': return '認証待ち'
      case 'succeeded': return '完了'
      case 'failed': return '失敗'
      case 'cancelled': return '中止'
      default: return status
    }
  }

  $: jobRunning = activeJob !== null && ['running', 'needs_ssh_password', 'needs_sudo_password'].includes(activeJob.status)
  $: needsPassword = activeJob !== null && (activeJob.status === 'needs_ssh_password' || activeJob.status === 'needs_sudo_password')
  $: workerCount = workersState?.workers.length ?? 0
  $: localBenchScore = workersState?.settings.local_benchmark_score ?? 0
  $: maxSpeedRatio = Math.max(
    1,
    ...(workersState?.workers ?? []).map((node) => resolveSpeedRatio(node, localBenchScore) ?? 0)
  )
</script>

<div class="workers-page">
  {#if message}<div class="notice" role="status">{message}</div>{/if}
  {#if error}<div class="error-banner" role="alert"><strong>エラー</strong><span>{error}</span></div>{/if}

  {#if activeJob}
    <section class="panel-card job-card" class:needs-auth={needsPassword}>
      <div class="job-header">
        <div class="job-title">
          <strong>{activeJob.kind === 'setup' ? 'セットアップ' : 'アンインストール'}</strong>
          <span class="job-status {activeJob.status}">{jobStatusLabel(activeJob.status)}</span>
        </div>
        {#if jobRunning}
          <button type="button" class="danger-action" onclick={cancelJob}>中止</button>
        {:else}
          <button type="button" class="text-action" onclick={() => activeJob = null}>閉じる</button>
        {/if}
      </div>

      {#if needsPassword}
        <form class="password-prompt-box" onsubmit={(e) => { e.preventDefault(); void submitJobPassword(false) }}>
          <div class="prompt-head">
            <span class="prompt-title">{activeJob.prompt || 'パスワードを入力'}</span>
            <span class="prompt-note">保存されません</span>
          </div>
          <div class="password-row">
            <input type="password" bind:value={passwordInput} placeholder="パスワード" autocomplete="off" disabled={submittingPassword} />
            <button type="submit" class="primary-action" disabled={submittingPassword || !passwordInput}>送信</button>
            <button type="button" class="text-action" onclick={() => submitJobPassword(true)} disabled={submittingPassword}>キャンセル</button>
          </div>
        </form>
      {/if}

      <pre class="job-log">{activeJob.logs.join('\n')}</pre>
    </section>
  {/if}

  <section class="panel-card">
    <div class="card-header">
      <h2 id="worker-setup-title">ノードを追加</h2>
      <div class="header-tools">
        {#if addMode === 'ssh'}
          <button
            type="button"
            class="text-action"
            onclick={loadPeers}
            disabled={discoveringPeers}
            title="ネットワーク候補を再取得"
          >
            {discoveringPeers ? '検索中…' : '候補を更新'}
          </button>
        {/if}
        <div class="mode-switch" data-active={addMode} role="tablist" aria-label="追加方法">
          <span class="mode-switch-pill" aria-hidden="true"></span>
          <button type="button" role="tab" aria-selected={addMode === 'ssh'} class:active={addMode === 'ssh'} onclick={() => addMode = 'ssh'}>SSH</button>
          <button type="button" role="tab" aria-selected={addMode === 'manual'} class:active={addMode === 'manual'} onclick={() => addMode = 'manual'}>手動</button>
        </div>
      </div>
    </div>

    {#if addMode === 'ssh'}
      {#if peers.length > 0}
        <div class="peer-chips">
          <span class="chip-label">候補</span>
          {#each peers as peer}
            <button
              type="button"
              class="peer-chip"
              onclick={() => { setupTarget = peer.host; if (!setupName) setupName = peer.name }}
              title={`${peer.source}: ${peer.ip} (${peer.os})`}
            >
              <strong>{peer.name}</strong>
              <small>{peer.ip}</small>
            </button>
          {/each}
        </div>
      {/if}

      <form id="worker-setup" class="setup-primary-row" aria-labelledby="worker-setup-title" onsubmit={(e) => { e.preventDefault(); void startSetup() }}>
        <label class="grow">
          <span class="field-label">接続先</span>
          <input required bind:value={setupTarget} placeholder="user@host" disabled={jobRunning || startingJob} />
        </label>
        <label class="name-input">
          <span class="field-label">名前</span>
          <input bind:value={setupName} placeholder="自動" disabled={jobRunning} />
        </label>
        <div class="mode-select">
          <span class="field-label">方式</span>
          <AppleSelect
            bind:value={setupMode}
            options={setupModeOptions}
            disabled={jobRunning}
            ariaLabel="起動方式"
          />
        </div>
        <button type="submit" class="primary-action setup-submit" class:is-busy={jobRunning || startingJob} disabled={startingJob || jobRunning}>
          {jobRunning ? '実行中…' : 'セットアップ'}
        </button>
      </form>

      <details class="advanced-options">
        <summary>詳細設定</summary>
        <div class="advanced-grid">
          <label>ポート<input form="worker-setup" required type="number" min="1" max="65535" bind:value={setupWorkerPort} /></label>
          <label>公開ホスト<input bind:value={setupPublicHost} placeholder="自動" /></label>
          <label>スレッド<input form="worker-setup" type="number" min="0" bind:value={setupThreads} placeholder="0 = 自動" /></label>
          <label>SSH ポート<input form="worker-setup" type="number" min="0" max="65535" bind:value={setupSSHPort} placeholder="既定" /></label>
          <label>SSH ユーザー<input bind:value={setupSSHUser} placeholder="任意" /></label>
          <label>SSH 鍵<input bind:value={setupSSHKeyPath} placeholder="~/.ssh/id_ed25519" /></label>
          <label>Docker イメージ<input bind:value={setupDockerImage} placeholder="自動ビルド" /></label>
          <label class="checkbox-inline"><input type="checkbox" bind:checked={setupRunBenchmark} /> 自動ベンチマーク</label>
        </div>
      </details>
    {:else}
      <form class="manual-form" onsubmit={(e) => { e.preventDefault(); void addManualWorker() }}>
        <label>
          <span class="field-label">接続文字列</span>
          <input bind:value={connectURI} placeholder="ahc-worker://host:9090?token=..." />
        </label>
        <div class="advanced-grid">
          <label>名前<input bind:value={manualName} placeholder="任意" disabled={Boolean(connectURI.trim())} /></label>
          <label>URL<input bind:value={manualURL} placeholder="http://host:9090" disabled={Boolean(connectURI.trim())} /></label>
          <label>トークン<input type="password" bind:value={manualToken} disabled={Boolean(connectURI.trim())} /></label>
          <label>スレッド<input type="number" min="0" bind:value={manualThreads} placeholder="0 = 自動" disabled={Boolean(connectURI.trim())} /></label>
        </div>
        <div class="manual-footer">
          <label class="checkbox-inline"><input type="checkbox" bind:checked={manualTestFirst} /> 接続テスト</label>
          <button type="submit" class="primary-action" disabled={busy || (!connectURI.trim() && !manualURL.trim())}>{busy ? '追加中…' : '追加'}</button>
        </div>
      </form>
    {/if}
  </section>

  <section class="panel-card">
    <div class="card-header">
      <div class="heading-with-count">
        <h2>登録済みノード</h2>
        <span class="count-pill mono">{workerCount}</span>
      </div>
    </div>

    {#if !workersState || workersState.workers.length === 0}
      <div class="empty-inline">登録済みノードはありません</div>
    {:else}
      <div class="worker-list">
        {#each workersState.workers as node (node.id)}
          {@const ratio = resolveSpeedRatio(node, localBenchScore)}
          {@const sshShort = formatSSHShort(node.ssh_host, node.url)}
          <div class="worker-row" class:disabled={!node.enabled}>
            <div class="worker-main">
              <div class="worker-title-line">
                <label class="toggle-wrap">
                  <input type="checkbox" checked={node.enabled} disabled={busyNodeID === node.id} onchange={() => toggleEnabled(node)} />
                  <strong>{node.name}</strong>
                </label>
                <span class="badge mono">{node.deploy_mode || 'http'}</span>
                <span class="badge">{formatThreads(node)}</span>
                {#if node.group}<span class="badge">{node.group}</span>{/if}
              </div>

              <div class="worker-meta">
                <span class="mono" title={node.url}>{formatEndpoint(node.url)}</span>
                {#if sshShort}<span class="mono" title={node.ssh_host}>{sshShort}</span>{/if}
                <span class="speed-summary" title={speedTooltip(node, ratio, localBenchScore)}>
                  {#if ratio !== null}
                    <span class="speed-track" aria-hidden="true">
                      <span class="speed-fill" class:faster={ratio >= 1} style={`width: ${Math.max(8, Math.min(100, (ratio / maxSpeedRatio) * 100))}%`}></span>
                      <span class="speed-baseline" style={`left: ${(1 / maxSpeedRatio) * 100}%`}></span>
                    </span>
                    <span class="speed-label" class:faster={ratio >= 1}>ローカル比 {ratio.toFixed(1)}倍</span>
                  {:else if node.benchmark_score > 0}
                    <span class="speed-muted">計測済み（ローカル未計測）</span>
                  {:else}
                    <span class="speed-muted">未計測</span>
                  {/if}
                </span>
              </div>

              {#if healthByID[node.id]}
                {@const h = healthByID[node.id]}
                {@const missing = missingTools(h)}
                <div
                  class="health-line"
                  title={`pahcer=${h.has_pahcer ? 'OK' : 'NG'} / g++=${h.has_gxx ? 'OK' : 'NG'} / cargo=${h.has_cargo ? 'OK' : 'NG'}`}
                >
                  <span>接続 OK</span>
                  <span>{h.os}/{h.arch}</span>
                  <span>{h.num_cpu}コア</span>
                  <span>キャッシュ {(h.cache_bytes / 1e6).toFixed(1)} MB</span>
                  {#if missing.length > 0}<span class="health-warn">不足: {missing.join(', ')}</span>{/if}
                </div>
              {/if}
            </div>

            <div class="worker-actions">
              <button type="button" class="text-action" disabled={busyNodeID === node.id} onclick={() => testNode(node)}>テスト</button>
              <button type="button" class="text-action" disabled={busyNodeID === node.id} onclick={() => benchmarkNode(node)}>計測</button>
              <button type="button" class="text-action" class:active-toggle={editingNodeID === node.id} disabled={busyNodeID === node.id} onclick={() => toggleEdit(node)}>
                {editingNodeID === node.id ? '閉じる' : '編集'}
              </button>
            </div>

            {#if editingNodeID === node.id}
              <form class="edit-box" onsubmit={(e) => { e.preventDefault(); void saveEdit(node) }}>
                <div class="edit-fields">
                  <label>名前<input bind:value={editDraft.name} /></label>
                  <label>URL<input bind:value={editDraft.url} /></label>
                  <label>トークン<input type="password" bind:value={editDraft.token} placeholder="変更時のみ" /></label>
                  <label>スレッド<input type="number" min="0" bind:value={editDraft.threads} placeholder="0 = 自動" /></label>
                  <label>速度比<input type="number" min="0" step="any" bind:value={editDraft.speed_factor} placeholder="0 = 自動" /></label>
                  <label>グループ<input bind:value={editDraft.group} /></label>
                </div>
                <div class="edit-footer">
                  <div class="danger-zone">
                    <button type="button" class="remove-action" disabled={busyNodeID === node.id} onclick={() => removeNode(node)}>解除</button>
                    {#if node.ssh_host}
                      <button type="button" class="danger-link" disabled={busyNodeID === node.id || startingJob || jobRunning} onclick={() => uninstallNode(node)}>アンインストール</button>
                      <label class="checkbox-inline cache-check">
                        <input type="checkbox" bind:checked={uninstallRemoveData} /> キャッシュ削除
                      </label>
                    {/if}
                  </div>
                  <div class="edit-actions">
                    <button type="button" class="text-action" onclick={() => editingNodeID = ''}>キャンセル</button>
                    <button type="submit" class="primary-action" disabled={busyNodeID === node.id}>保存</button>
                  </div>
                </div>
              </form>
            {/if}
          </div>
        {/each}
      </div>
    {/if}
  </section>

  <section class="panel-card">
    <div class="card-header">
      <h2>実行設定</h2>
      <div class="header-tools">
        <span
          class="bench-pill"
          class:measured={settingsDraft.local_benchmark_score > 0}
          title={settingsDraft.local_benchmark_score > 0 ? 'ローカル基準（1.0倍）を計測済みです' : '計測すると各ノードの速度比（ローカル比）を算出します'}
        >
          <i class="bench-dot" aria-hidden="true"></i>
          {settingsDraft.local_benchmark_score > 0 ? 'ローカル基準 計測済み' : 'ローカル基準 未計測'}
        </span>
        <button type="button" class="text-action" onclick={benchmarkLocal} disabled={benchLocalRunning || savingSettings || !validLocalThreads}>
          {benchLocalRunning ? '計測中…' : 'ローカル計測'}
        </button>
      </div>
    </div>

    <div class="policy-grid">
      <div class="policy-field">
        <span class="field-label">割り当て</span>
        <AppleSelect
          bind:value={settingsDraft.default_schedule_mode}
          options={scheduleModeOptions}
          ariaLabel="割り当て方式"
        />
      </div>
      <label>
        <span class="field-label">ローカル並列数 <small class="label-hint">0 = 自動 ({workersState?.local_cpu ?? '-'}コア)</small></span>
        <input type="number" min="0" bind:value={settingsDraft.local_threads} disabled={benchLocalRunning || savingSettings} />
      </label>
    </div>

    <div class="policy-footer">
      <div class="policy-switches">
        <label class="checkbox-inline">
          <input type="checkbox" bind:checked={settingsDraft.include_local} />
          ローカルも参加
        </label>
        <label class="checkbox-inline" title="AHC_PLAZA_TIME_SCALE を渡しタイムアウトを自動補正">
          <input type="checkbox" bind:checked={settingsDraft.time_scaling} />
          速度比で時間補正
        </label>
      </div>
      <button type="button" class="primary-action" onclick={saveSettings} disabled={savingSettings || benchLocalRunning || !validLocalThreads}>
        {savingSettings ? '保存中…' : '保存'}
      </button>
    </div>
  </section>
</div>

<style>
  .workers-page { display: grid; gap: 16px; }
  .panel-card { padding: 18px 20px; background: var(--paper); border: 1px solid var(--rule); border-radius: 12px; box-shadow: 0 1px 2px rgba(28, 32, 36, .04); }
  .card-header { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 14px; }
  .card-header h2 { margin: 0; font-size: 15px; font-weight: 600; color: var(--graphite); }
  .heading-with-count { display: inline-flex; align-items: center; gap: 8px; }
  .count-pill { padding: 1px 8px; background: var(--paper-shade); border: 1px solid var(--rule); border-radius: var(--radius-pill); font-size: 11px; color: var(--graphite-soft); }
  .header-tools { display: inline-flex; align-items: center; gap: 12px; }
  .bench-pill { display: inline-flex; align-items: center; gap: 6px; padding: 3px 10px; background: var(--paper-shade); border: 1px solid var(--rule); border-radius: var(--radius-pill); font-size: 11px; color: var(--pencil); }
  .bench-pill.measured { color: var(--graphite-soft); }
  .bench-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--rule-strong); }
  .bench-pill.measured .bench-dot { background: var(--pass); }

  .mode-switch {
    position: relative;
    display: inline-grid;
    grid-template-columns: repeat(2, 56px);
    padding: 3px;
    background: var(--paper-shade);
    border-radius: 999px;
    box-shadow: inset 0 1px 2px rgba(28, 32, 36, .06);
  }
  .mode-switch-pill {
    position: absolute;
    z-index: 0;
    top: 3px;
    bottom: 3px;
    left: 3px;
    width: 56px;
    background: #fff;
    border-radius: 999px;
    box-shadow: 0 1px 4px rgba(28, 32, 36, .14);
    transition: transform var(--dur-spring) var(--ease-spring);
    pointer-events: none;
  }
  .mode-switch[data-active='manual'] .mode-switch-pill { transform: translateX(56px); }
  .mode-switch button { position: relative; z-index: 1; height: 26px; padding: 0 8px; color: var(--pencil); background: transparent; border-radius: 999px; font-size: 11px; font-weight: 500; }
  .mode-switch button.active { color: var(--selection); font-weight: 600; }

  .peer-chips { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin-bottom: 12px; }
  .chip-label { color: var(--pencil); font-size: 11px; margin-right: 2px; }
  .peer-chip { display: inline-flex; align-items: baseline; gap: 6px; padding: 4px 11px; background: var(--paper-shade); border: 1px solid var(--rule-strong); border-radius: var(--radius-pill); color: var(--graphite); font-size: 12px; }
  .peer-chip:hover { border-color: var(--selection); background: #fff; color: var(--selection); transform: translateY(-1px); box-shadow: 0 3px 8px -4px rgba(18, 101, 176, .28); }
  .peer-chip small { color: var(--pencil); font: 11px var(--mono); }

  .setup-primary-row { display: grid; grid-template-columns: minmax(220px, 2fr) minmax(130px, 1fr) 150px 124px; gap: 10px; align-items: end; }
  .setup-primary-row label, .setup-primary-row .mode-select, .policy-field { display: grid; gap: 5px; min-width: 0; }
  .setup-submit { min-height: 38px; }
  .advanced-options { margin-top: 12px; }
  .advanced-options summary { cursor: pointer; color: var(--pencil); font-size: 12px; user-select: none; }
  .advanced-options summary:hover { color: var(--graphite); }
  .advanced-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(175px, 1fr)); gap: 10px; margin-top: 10px; }
  .advanced-grid label, .policy-grid label, .manual-form > label { display: grid; gap: 5px; color: var(--graphite-soft); font-size: 12px; }
  .label-hint { margin-left: 4px; color: var(--pencil); font-size: 11px; font-weight: 400; }
  .checkbox-inline { display: inline-flex !important; align-items: center; gap: 8px; color: var(--graphite-soft); font-size: 12px; cursor: pointer; }

  .manual-form { display: grid; gap: 12px; }
  .manual-footer { display: flex; align-items: center; justify-content: space-between; gap: 12px; }

  .job-card { background: var(--paper-shade); border-color: var(--rule-strong); animation: bannerDrop var(--dur-spring) var(--ease-spring) both; }
  .job-card.needs-auth { border-color: var(--selection); box-shadow: var(--focus-ring); }
  .job-header { display: flex; align-items: center; justify-content: space-between; margin-bottom: 10px; }
  .job-title { display: inline-flex; align-items: center; gap: 8px; font-size: 13px; color: var(--graphite); }
  .job-status { padding: 2px 8px; border-radius: var(--radius-pill); background: var(--paper); font: 11px var(--mono); color: var(--graphite-soft); }
  .job-status.succeeded { color: var(--pass); }
  .job-status.failed { color: var(--failure); }
  .job-status.needs_ssh_password, .job-status.needs_sudo_password { color: var(--selection); font-weight: 600; }
  .password-prompt-box { margin: 8px 0 10px; padding: 12px 14px; background: var(--paper); border: 1px solid var(--selection); border-radius: 10px; animation: bannerDrop var(--dur-spring) var(--ease-spring) both; }
  .prompt-head { display: flex; align-items: baseline; justify-content: space-between; gap: 10px; margin-bottom: 8px; }
  .prompt-title { font-size: 13px; font-weight: 600; color: var(--graphite); }
  .prompt-note { font-size: 11px; color: var(--pencil); }
  .password-row { display: flex; gap: 8px; align-items: center; }
  .password-row input { flex: 1; max-width: 320px; }
  .job-log { margin: 0; padding: 10px 12px; max-height: 220px; overflow: auto; background: var(--paper); border: 1px solid var(--rule); border-radius: 8px; font: 11px/1.6 var(--mono); white-space: pre-wrap; }

  .empty-inline { padding: 14px 4px; color: var(--pencil); font-size: 12px; text-align: center; }
  .worker-list { display: grid; gap: 8px; }
  .worker-row { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; padding: 12px 14px; border: 1px solid var(--rule); border-radius: 10px; background: var(--paper); transition: border-color var(--dur-fast) var(--ease-ios), box-shadow var(--dur-fast) var(--ease-ios), opacity var(--dur-fast) var(--ease-ios); }
  .worker-row:hover { border-color: var(--rule-strong); box-shadow: 0 3px 10px -6px rgba(28, 32, 36, .14); }
  .worker-row.disabled { opacity: 0.58; }
  .worker-main { display: grid; gap: 4px; min-width: 0; flex: 1 1 320px; }
  .worker-title-line { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
  .toggle-wrap { display: inline-flex; align-items: center; gap: 9px; margin-right: 4px; cursor: pointer; }
  .badge { padding: 2px 8px; background: var(--paper-shade); border: 1px solid var(--rule); border-radius: var(--radius-pill); font-size: 11px; color: var(--graphite-soft); }
  .worker-meta { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; color: var(--pencil); font-size: 11px; }
  .speed-summary { display: inline-flex; align-items: center; gap: 7px; }
  .speed-track { position: relative; display: inline-block; width: 58px; height: 6px; background: color-mix(in srgb, var(--rule-strong) 45%, transparent); border-radius: 999px; overflow: visible; }
  .speed-fill { position: absolute; left: 0; top: 0; bottom: 0; border-radius: 999px; background: var(--pencil); transition: width var(--dur-spring) var(--ease-spring); }
  .speed-fill.faster { background: linear-gradient(90deg, color-mix(in srgb, var(--selection) 72%, #38bdf8), var(--selection)); }
  .speed-baseline { position: absolute; top: -2px; bottom: -2px; width: 1.5px; background: var(--graphite); opacity: 0.45; border-radius: 1px; }
  .speed-label { color: var(--graphite-soft); font-weight: 500; }
  .speed-label.faster { color: var(--selection); font-weight: 600; }
  .speed-muted { color: var(--pencil); }
  .health-line { display: flex; flex-wrap: wrap; gap: 10px; color: var(--pass); font: 11px var(--mono); animation: bannerDrop var(--dur-spring) var(--ease-spring) both; }
  .health-warn { color: var(--failure); }
  .worker-actions { display: flex; flex-wrap: wrap; gap: 12px; align-items: center; }
  .active-toggle { color: var(--graphite); font-weight: 600; }

  .edit-box { flex: 1 0 100%; display: grid; gap: 12px; padding-top: 12px; border-top: 1px dashed var(--rule-strong); animation: detailsReveal 220ms var(--ease-ios) both; }
  .edit-fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(160px, 1fr)); gap: 10px; }
  .edit-fields label { display: grid; gap: 5px; font-size: 11px; color: var(--graphite-soft); }
  .edit-footer { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; padding-top: 10px; border-top: 1px solid var(--rule); }
  .danger-zone { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; }
  .danger-link { background: transparent; color: var(--failure); font-size: 12px; padding: 4px 8px; border-radius: 6px; }
  .danger-link:hover:not(:disabled) { background: rgba(194, 59, 50, .1); }
  .cache-check { font-size: 11px; color: var(--pencil); }
  .edit-actions { display: flex; align-items: center; gap: 10px; }

  .policy-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 14px; }
  .policy-footer { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; margin-top: 14px; padding-top: 12px; border-top: 1px solid var(--rule); }
  .policy-switches { display: flex; flex-wrap: wrap; align-items: center; gap: 18px; }

  @media (max-width: 980px) {
    .setup-primary-row, .policy-grid { grid-template-columns: 1fr; }
  }
</style>
