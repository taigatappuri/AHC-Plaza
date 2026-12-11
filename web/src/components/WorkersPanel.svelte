<script lang="ts">
  import { onDestroy, onMount } from 'svelte'
  import { errorMessage, HTTPError, requestJSON } from '../lib/api'
  import type { DiscoveredPeer, WorkerActionJob, WorkerHealth, WorkerNode, WorkersGlobalSettings, WorkersState } from '../lib/types'

  export let workersState: WorkersState | null = null
  export let onRefresh: () => Promise<void> = async () => {}

  let message = ''
  let error = ''
  let busy = false

  // グローバル設定ドラフト
  let settingsDraft: WorkersGlobalSettings = {
    default_schedule_mode: 'deterministic',
    include_local: true,
    time_scaling: false,
    local_threads: 0,
    local_benchmark_score: 0,
    local_benchmark_at: ''
  }
  let syncedSettings = ''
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
  let editDraft = { name: '', url: '', token: '', threads: 0, speed_factor: 0, group: '' }
  let uninstallRemoveData = false

  $: if (workersState) {
    const serialized = JSON.stringify(workersState.settings)
    if (serialized !== syncedSettings) {
      syncedSettings = serialized
      settingsDraft = { ...workersState.settings }
    }
  }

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
      message = '分散実行設定を保存しました'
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
      const res = await requestJSON<{ benchmark: { score: number; threads: number; method: string } }>('/api/workers/benchmark-local', { method: 'POST' })
      await onRefresh()
      message = `ローカル基準ベンチマーク完了: ${res.benchmark.score.toLocaleString()} (${res.benchmark.threads}スレッド / ${res.benchmark.method})`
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
        message = job.kind === 'setup' ? '自動セットアップが完了しました' : 'リモートワーカーをアンインストールしました'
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
      message = `ノード ${res.worker.name} を登録しました`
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
      message = `${node.name}: 接続 OK (${res.health.os}/${res.health.arch}, ${res.health.num_cpu} cores)`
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
      const res = await requestJSON<{ benchmark: { score: number; threads: number; method: string }; worker: WorkerNode }>(`/api/workers/${encodeURIComponent(node.id)}/benchmark`, { method: 'POST' })
      await onRefresh()
      message = `${node.name}: ベンチマーク完了 (score=${res.benchmark.score.toLocaleString()}, ${res.benchmark.threads}スレッド)`
    } catch (reason) {
      error = `${node.name}: ${errorMessage(reason)}`
    } finally {
      busyNodeID = ''
    }
  }

  function startEdit(node: WorkerNode) {
    editingNodeID = node.id
    editDraft = {
      name: node.name,
      url: node.url,
      token: '',
      threads: node.threads,
      speed_factor: node.speed_factor,
      group: node.group
    }
  }

  async function saveEdit(node: WorkerNode) {
    const parsedThreads = Number(editDraft.threads)
    const parsedSpeed = Number(editDraft.speed_factor)
    if (!editDraft.name.trim() || !editDraft.url.trim()) {
      error = '表示名と URL は必須です'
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
          speed_factor: parsedSpeed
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
    if (!confirm(`ノード "${node.name}" を手元の設定から解除しますか？（リモート側のプロセスは停止しません）`)) return
    busyNodeID = node.id
    error = ''
    try {
      await requestJSON(`/api/workers/${encodeURIComponent(node.id)}`, { method: 'DELETE' })
      await onRefresh()
      message = `${node.name} の登録を解除しました`
    } catch (reason) {
      error = errorMessage(reason)
    } finally {
      busyNodeID = ''
    }
  }

  async function uninstallNode(node: WorkerNode) {
    if (startingJob || jobRunning) return
    const dataNote = uninstallRemoveData ? '（キャッシュデータも削除）' : '（キャッシュは保持）'
    if (!confirm(`SSH 経由で "${node.name}" (${node.ssh_host}) 上のワーカーを停止・削除し、設定からも解除しますか？${dataNote}`)) return
    startingJob = true
    error = ''
    message = ''
    try {
      const job = await requestJSON<WorkerActionJob>(`/api/workers/${encodeURIComponent(node.id)}/uninstall`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ remove_data: uninstallRemoveData })
      })
      trackJob(job)
    } catch (reason) {
      error = errorMessage(reason)
    } finally {
      startingJob = false
    }
  }

  function displaySpeedFactor(node: WorkerNode): string {
    if (node.speed_factor > 0) return `${node.speed_factor.toFixed(2)}x`
    const localBench = workersState?.settings.local_benchmark_score ?? 0
    if (node.benchmark_score > 0 && localBench > 0) return `${(node.benchmark_score / localBench).toFixed(2)}x`
    return '1.00x (未計測)'
  }

  $: jobRunning = activeJob !== null && ['running', 'needs_ssh_password', 'needs_sudo_password'].includes(activeJob.status)
  $: needsPassword = activeJob !== null && (activeJob.status === 'needs_ssh_password' || activeJob.status === 'needs_sudo_password')
</script>

<div class="workers-page">
  {#if message}<div class="notice" role="status">{message}</div>{/if}
  {#if error}<div class="error-banner" role="alert"><strong>エラー</strong><span>{error}</span></div>{/if}

  <section class="panel-card">
    <div class="card-header">
      <div>
        <h2 id="worker-setup-title">新しい計算資源を自動セットアップ（SSH）</h2>
        <p>接続先を入力して「セットアップ」を押すと、SSH 経由でリモート環境を診断し、ワーカー（Docker 優先 / ネイティブ対応）の起動・疎通テスト・ベンチマークまで自動完了します。</p>
      </div>
      <button type="button" class="text-action" onclick={loadPeers} disabled={discoveringPeers}>
        {discoveringPeers ? '候補を検索中…' : 'ネットワーク候補を再取得'}
      </button>
    </div>

    {#if peers.length > 0}
      <div class="peer-chips">
        <span class="chip-label">検出された候補:</span>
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
        <span class="field-label">SSH 接続先（<code>user@host</code> または <code>~/.ssh/config</code> ホスト名）</span>
        <input required bind:value={setupTarget} placeholder="例: ubuntu@100.80.12.34 または home-server" disabled={jobRunning || startingJob} />
      </label>
      <label class="name-input">
        <span class="field-label">表示名（任意）</span>
        <input bind:value={setupName} placeholder="自動設定" disabled={jobRunning} />
      </label>
      <label class="mode-select">
        <span class="field-label">起動方式</span>
        <select bind:value={setupMode} disabled={jobRunning}>
          <option value="auto">自動（Docker 優先）</option>
          <option value="docker">Docker コンテナ</option>
          <option value="native">ネイティブ直接</option>
        </select>
      </label>
      <button type="submit" class="primary-action setup-submit" disabled={startingJob || jobRunning}>
        {jobRunning ? 'セットアップ中…' : 'セットアップ'}
      </button>
    </form>

    <details class="advanced-options">
      <summary>詳細オプション（ポート・SSH鍵・スレッド数・Dockerイメージ）</summary>
      <div class="advanced-grid">
        <label>ワーカーポート<input form="worker-setup" required type="number" min="1" max="65535" bind:value={setupWorkerPort} /></label>
        <label>HTTP 公開ホスト（空=自動解決）<input bind:value={setupPublicHost} placeholder="例: 100.80.12.34" /></label>
        <label>使用スレッド数（0=自動）<input form="worker-setup" type="number" min="0" bind:value={setupThreads} /></label>
        <label>SSH ポート（0=既定）<input form="worker-setup" type="number" min="0" max="65535" bind:value={setupSSHPort} /></label>
        <label>SSH ユーザー（任意）<input bind:value={setupSSHUser} placeholder="user@host未指定時" /></label>
        <label>SSH 秘密鍵パス（任意）<input bind:value={setupSSHKeyPath} placeholder="例: ~/.ssh/id_ed25519" /></label>
        <label>Docker イメージ（空=自動ビルド）<input bind:value={setupDockerImage} placeholder="例: ghcr.io/.../ahc-plaza-worker:latest" /></label>
        <label class="checkbox-inline"><input type="checkbox" bind:checked={setupRunBenchmark} /> セットアップ後に並列ベンチマークを自動計測</label>
      </div>
    </details>

    {#if activeJob}
      <div class="job-box" class:needs-auth={needsPassword}>
        <div class="job-header">
          <div>
            <strong>{activeJob.kind === 'setup' ? 'セットアップ' : 'アンインストール'}ジョブ</strong>
            <span class="job-status {activeJob.status}">{activeJob.status}</span>
          </div>
          {#if jobRunning}
            <button type="button" class="danger-action" onclick={cancelJob}>中止</button>
          {:else}
            <button type="button" class="text-action" onclick={() => activeJob = null}>閉じる</button>
          {/if}
        </div>

        {#if needsPassword}
          <form class="password-prompt-box" onsubmit={(e) => { e.preventDefault(); void submitJobPassword(false) }}>
            <p class="prompt-title">{activeJob.prompt || 'パスワードを入力してください'}</p>
            <p class="prompt-note">※ 入力されたパスワードはこの操作の実行中のみメモリ上で使用され、ファイルやログには保存されません。</p>
            <div class="password-row">
              <input type="password" bind:value={passwordInput} placeholder="パスワードを入力" autocomplete="off" disabled={submittingPassword} />
              <button type="submit" class="primary-action" disabled={submittingPassword || !passwordInput}>送信して続行</button>
              <button type="button" class="text-action" onclick={() => submitJobPassword(true)} disabled={submittingPassword}>キャンセル</button>
            </div>
          </form>
        {/if}

        <pre class="job-log">{activeJob.logs.join('\n')}</pre>
      </div>
    {/if}
  </section>

  <section class="panel-card">
    <div class="card-header">
      <div>
        <h2>登録済み計算資源（{workersState?.workers.length ?? 0}台）</h2>
        <p>ここで有効にした計算資源が分散実行に参加します。設定は全プロジェクト共通（<code>~/.config/ahc-plaza/workers.toml</code>）に保存されます。</p>
      </div>
      <label class="checkbox-inline small-check">
        <input type="checkbox" bind:checked={uninstallRemoveData} /> アンインストール時にキャッシュも削除
      </label>
    </div>

    {#if !workersState || workersState.workers.length === 0}
      <div class="empty-state compact">
        <strong>リモートの計算資源はまだ登録されていません</strong>
        <span>上のフォームから接続先を入力して「セットアップ」するか、下の「手動登録」から追加してください。</span>
      </div>
    {:else}
      <div class="worker-list">
        {#each workersState.workers as node (node.id)}
          <div class="worker-row" class:disabled={!node.enabled}>
            <div class="worker-main">
              <div class="worker-title-line">
                <label class="toggle-wrap">
                  <input type="checkbox" checked={node.enabled} disabled={busyNodeID === node.id} onchange={() => toggleEnabled(node)} />
                  <strong>{node.name}</strong>
                </label>
                <span class="badge mono">{node.deploy_mode || 'http'}</span>
                <span class="badge mono">速度比 {displaySpeedFactor(node)}</span>
                <span class="badge mono">{node.threads > 0 ? `${node.threads}スレッド` : 'スレッド自動'}</span>
                {#if node.group}<span class="badge">{node.group}</span>{/if}
              </div>
              <div class="worker-meta mono">
                <span>{node.url}</span>
                {#if node.ssh_host}<span>SSH: {node.ssh_host}</span>{/if}
                {#if node.benchmark_score > 0}<span>bench: {node.benchmark_score.toLocaleString()} ({node.benchmark_threads}T)</span>{/if}
              </div>
              {#if healthByID[node.id]}
                {@const h = healthByID[node.id]}
                <div class="health-line">
                  接続 OK · {h.os}/{h.arch} · {h.num_cpu} cores · pahcer={h.has_pahcer ? 'OK' : 'NG'} · g++={h.has_gxx ? 'OK' : 'NG'} · cargo={h.has_cargo ? 'OK' : 'NG'} · cache {(h.cache_bytes / 1e6).toFixed(1)} MB
                </div>
              {/if}
            </div>

            <div class="worker-actions">
              <button type="button" class="text-action" disabled={busyNodeID === node.id} onclick={() => testNode(node)}>接続テスト</button>
              <button type="button" class="text-action" disabled={busyNodeID === node.id} onclick={() => benchmarkNode(node)}>ベンチマーク</button>
              <button type="button" class="text-action" disabled={busyNodeID === node.id} onclick={() => startEdit(node)}>編集</button>
              {#if node.ssh_host}
                <button type="button" class="danger-link" disabled={busyNodeID === node.id || startingJob || jobRunning} onclick={() => uninstallNode(node)}>アンインストール</button>
              {/if}
              <button type="button" class="remove-action" disabled={busyNodeID === node.id} onclick={() => removeNode(node)}>解除</button>
            </div>

            {#if editingNodeID === node.id}
              <form class="edit-box" onsubmit={(e) => { e.preventDefault(); void saveEdit(node) }}>
                <label>表示名<input bind:value={editDraft.name} /></label>
                <label>URL<input bind:value={editDraft.url} /></label>
                <label>トークン（変更時のみ）<input type="password" bind:value={editDraft.token} placeholder="空欄で維持" /></label>
                <label>スレッド数（0=自動）<input type="number" min="0" bind:value={editDraft.threads} /></label>
                <label>速度比（0=自動計算）<input type="number" min="0" step="0.01" bind:value={editDraft.speed_factor} /></label>
                <label>グループ<input bind:value={editDraft.group} /></label>
                <div class="edit-actions">
                  <button type="submit" class="primary-action" disabled={busyNodeID === node.id}>保存</button>
                  <button type="button" class="text-action" onclick={() => editingNodeID = ''}>キャンセル</button>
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
      <div>
        <h2>異種スペック対策・デフォルト実行ポリシー</h2>
        <p>性能の異なる計算資源が混在しても比較精度を保つための割り当て・ベンチマーク・時間補正ポリシーです。</p>
      </div>
      <button type="button" class="text-action" onclick={benchmarkLocal} disabled={benchLocalRunning}>
        {benchLocalRunning ? '計測中…' : 'ローカル基準ベンチマークを計測'}
      </button>
    </div>

    <div class="policy-grid">
      <label>
        <span class="field-label">割り当て方式</span>
        <select bind:value={settingsDraft.default_schedule_mode}>
          <option value="deterministic">決定的割り当て（推奨：毎回同じケースを同じ計算資源で実行）</option>
          <option value="dynamic">動的割り当て（空きノードから順に消化）</option>
        </select>
      </label>
      <label>
        <span class="field-label">ローカル並列数（0 = 自動 / {workersState?.local_cpu ?? '-'} CPU）</span>
        <input type="number" min="0" bind:value={settingsDraft.local_threads} />
      </label>
    </div>

    <div class="policy-checks">
      <label class="checkbox-inline">
        <input type="checkbox" bind:checked={settingsDraft.include_local} />
        分散実行時にローカルマシン（親機）も参加させる
      </label>
      <label class="checkbox-inline">
        <input type="checkbox" bind:checked={settingsDraft.time_scaling} />
        速度比による時間スケーリングを有効化（<code>AHC_PLAZA_TIME_SCALE</code> 環境変数を渡し、タイムアウトを自動補正）
      </label>
    </div>

    <div class="policy-footer">
      <span class="mono muted-text">
        ローカル基準スコア: {settingsDraft.local_benchmark_score > 0 ? settingsDraft.local_benchmark_score.toLocaleString() : '未計測（計測すると全ノードの速度比を自動算出）'}
      </span>
      <button type="button" class="primary-action" onclick={saveSettings} disabled={savingSettings}>
        {savingSettings ? '保存中…' : 'ポリシーを保存'}
      </button>
    </div>
  </section>

  <details class="panel-card manual-card">
    <summary>起動済みワーカーを手動登録（接続文字列 <code>ahc-worker://...</code> または URL 直接入力）</summary>
    <form class="manual-form" onsubmit={(e) => { e.preventDefault(); void addManualWorker() }}>
      <label>
        <span class="field-label">クイック接続文字列（<code>ahc-plaza worker serve</code> の出力を1行貼り付け）</span>
        <input bind:value={connectURI} placeholder="ahc-worker://100.80.12.34:9090?token=...&name=home-server" />
      </label>
      <div class="divider-label">または個別に指定</div>
      <div class="advanced-grid">
        <label>表示名<input bind:value={manualName} placeholder="例: home-server" disabled={Boolean(connectURI.trim())} /></label>
        <label>URL<input bind:value={manualURL} placeholder="http://100.80.12.34:9090" disabled={Boolean(connectURI.trim())} /></label>
        <label>認証トークン<input type="password" bind:value={manualToken} disabled={Boolean(connectURI.trim())} /></label>
        <label>スレッド数（0=自動）<input type="number" min="0" bind:value={manualThreads} disabled={Boolean(connectURI.trim())} /></label>
      </div>
      <div class="manual-footer">
        <label class="checkbox-inline"><input type="checkbox" bind:checked={manualTestFirst} /> 登録前に接続テストを実行</label>
        <button type="submit" class="primary-action" disabled={busy || (!connectURI.trim() && !manualURL.trim())}>{busy ? '登録中…' : '追加'}</button>
      </div>
    </form>
  </details>
</div>

<style>
  .workers-page { display: grid; gap: 20px; }
  .panel-card { padding: 20px 22px; background: var(--paper); border: 1px solid var(--rule); }
  .card-header { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 16px; }
  .card-header h2 { margin: 0; font-size: 16px; color: var(--graphite); }
  .card-header p { margin: 6px 0 0; color: var(--pencil); font-size: 12px; line-height: 1.6; }
  .peer-chips { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-bottom: 14px; }
  .chip-label { color: var(--pencil); font-size: 11px; }
  .peer-chip { display: inline-flex; align-items: baseline; gap: 6px; padding: 4px 10px; background: var(--paper-shade); border: 1px solid var(--rule-strong); border-radius: 4px; color: var(--graphite); font-size: 12px; }
  .peer-chip:hover { border-color: var(--selection); color: var(--selection); }
  .peer-chip small { color: var(--pencil); font: 11px var(--mono); }
  .setup-primary-row { display: grid; grid-template-columns: minmax(240px, 2fr) minmax(140px, 1fr) 180px 132px; gap: 12px; align-items: end; }
  .setup-primary-row label { display: grid; gap: 6px; min-width: 0; }
  .setup-submit { min-height: 38px; }
  .advanced-options { margin-top: 14px; }
  .advanced-options summary { cursor: pointer; color: var(--graphite-soft); font-size: 12px; }
  .advanced-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(210px, 1fr)); gap: 12px; margin-top: 12px; }
  .advanced-grid label, .policy-grid label, .manual-form > label { display: grid; gap: 6px; color: var(--graphite-soft); font-size: 12px; }
  .checkbox-inline { display: flex !important; align-items: center; gap: 8px; color: var(--graphite-soft); font-size: 12px; }
  .checkbox-inline input { width: 16px; min-height: 16px; margin: 0; }
  .small-check { white-space: nowrap; }
  .job-box { margin-top: 16px; padding: 14px; background: var(--paper-shade); border: 1px solid var(--rule-strong); }
  .job-box.needs-auth { border-color: var(--selection); }
  .job-header { display: flex; align-items: center; justify-content: space-between; margin-bottom: 10px; }
  .job-status { margin-left: 8px; padding: 2px 7px; border-radius: 3px; background: var(--paper); font: 11px var(--mono); }
  .job-status.succeeded { color: var(--pass); }
  .job-status.failed { color: var(--failure); }
  .job-status.needs_ssh_password, .job-status.needs_sudo_password { color: var(--selection); font-weight: 600; }
  .password-prompt-box { margin: 10px 0 12px; padding: 12px; background: var(--paper); border: 1px solid var(--selection); }
  .prompt-title { margin: 0; font-size: 13px; font-weight: 600; color: var(--graphite); }
  .prompt-note { margin: 4px 0 10px; font-size: 11px; color: var(--pencil); }
  .password-row { display: flex; gap: 8px; align-items: center; }
  .password-row input { flex: 1; max-width: 340px; }
  .job-log { margin: 0; padding: 10px; max-height: 240px; overflow: auto; background: var(--paper); border: 1px solid var(--rule); font: 11px/1.6 var(--mono); white-space: pre-wrap; }
  .worker-list { display: grid; gap: 10px; }
  .worker-row { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; padding: 12px 14px; border: 1px solid var(--rule); background: var(--paper); }
  .worker-row.disabled { opacity: 0.6; }
  .worker-main { display: grid; gap: 4px; min-width: 0; flex: 1 1 360px; }
  .worker-title-line { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
  .toggle-wrap { display: inline-flex; align-items: center; gap: 8px; cursor: pointer; }
  .toggle-wrap input { width: 16px; min-height: 16px; margin: 0; }
  .badge { padding: 2px 6px; background: var(--paper-shade); border: 1px solid var(--rule); border-radius: 3px; font-size: 11px; color: var(--graphite-soft); }
  .worker-meta { display: flex; flex-wrap: wrap; gap: 12px; color: var(--pencil); font-size: 11px; }
  .health-line { color: var(--pass); font: 11px var(--mono); }
  .worker-actions { display: flex; flex-wrap: wrap; gap: 10px; align-items: center; }
  .danger-link { background: transparent; color: var(--failure); font-size: 12px; padding: 4px 6px; }
  .edit-box { flex: 1 0 100%; display: grid; grid-template-columns: repeat(auto-fit, minmax(170px, 1fr)); gap: 10px; padding-top: 12px; border-top: 1px dashed var(--rule-strong); }
  .edit-box label { display: grid; gap: 5px; font-size: 11px; color: var(--graphite-soft); }
  .edit-actions { display: flex; align-items: end; gap: 8px; }
  .policy-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 16px; }
  .policy-checks { display: grid; gap: 10px; margin-top: 14px; }
  .policy-footer { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-top: 16px; padding-top: 14px; border-top: 1px solid var(--rule); }
  .manual-card summary { cursor: pointer; font-size: 13px; color: var(--graphite); font-weight: 500; }
  .manual-form { display: grid; gap: 12px; margin-top: 14px; }
  .divider-label { color: var(--pencil); font-size: 11px; }
  .manual-footer { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
  @media (max-width: 980px) {
    .setup-primary-row, .policy-grid { grid-template-columns: 1fr; }
  }
</style>
