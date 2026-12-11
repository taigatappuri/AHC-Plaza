<script lang="ts">
  import type { RunProgress } from '../lib/types'
  import AppleSelect from './AppleSelect.svelte'

  export let solver = ''
  export let solvers: string[] = []
  export let solverLoading = false
  export let solverError = ''
  export let onRefreshSolvers: () => void = () => {}
  export let inputDirectories: string[] = []
  export let inputRoot = 'ahc-plaza/inputs'
  export let inputDirectoryLoading = false
  export let inputDirectoryError = ''
  export let onRefreshInputDirectories: () => void = () => {}
  export let inputDir = ''
  export let threads = 0
  export let timeoutMilliseconds = 2000
  export let comment = ''
  export let loading = false
  export let defaultsAvailable = false
  export let executionTarget: 'local' | 'distributed_all' | 'distributed_remote' = 'local'
  export let enabledWorkerCount = 0
  export let scheduleMode: 'deterministic' | 'dynamic' = 'deterministic'
  export let timeScaling = false
  export let runProgress: RunProgress | null = null
  export let onConfigureWorkers: () => void = () => {}
  export let onResetDefaults: () => void = () => {}
  export let onSubmit: () => void = () => {}

  $: solverOptions = solvers.map((path) => ({ value: path, label: path }))
  $: inputDirOptions = inputDirectories.map((directory) => ({ value: directory, label: directory }))
  $: executionTargetOptions = [
    { value: 'local', label: 'ローカルのみ', description: 'このPCだけで実行' },
    { value: 'distributed_all', label: `分散実行（ローカル＋リモート ${enabledWorkerCount}台）`, description: '親機と登録ノードで並列実行' },
    { value: 'distributed_remote', label: `分散実行（リモートのみ ${enabledWorkerCount}台）`, description: 'リモート計算資源のみで実行', disabled: enabledWorkerCount === 0 }
  ]
</script>

<form class="run-launcher" onsubmit={(event) => { event.preventDefault(); onSubmit() }}>
  <div class="command-form">
    <div class="field-group">
      <span class="field-label">ソースファイル</span>
      <div class="command-picker">
        <AppleSelect
          bind:value={solver}
          options={solverOptions}
          placeholder={solverLoading ? '読み込み中…' : 'ソースファイルを選択'}
          disabled={solverLoading || solvers.length === 0}
          ariaLabel="ソースファイル"
        />
        <button type="button" class="picker-refresh" aria-label="ソースファイル一覧を再読込" onclick={onRefreshSolvers} disabled={solverLoading}>再読込</button>
      </div>
      {#if solverError}<small class="command-field-error">{solverError}</small>{/if}
    </div>
    <div class="field-group">
      <span class="field-label">入力セット</span>
      <div class="command-picker">
        <AppleSelect
          bind:value={inputDir}
          options={inputDirOptions}
          placeholder={inputDirectoryLoading ? '読み込み中…' : inputDirectories.length ? '入力セットを選択' : `入力セットなし: ${inputRoot}`}
          disabled={inputDirectoryLoading || inputDirectories.length === 0}
          ariaLabel="入力ディレクトリ"
        />
        <button type="button" class="picker-refresh" aria-label="入力一覧を再読込" onclick={onRefreshInputDirectories} disabled={inputDirectoryLoading}>再読込</button>
      </div>
      {#if inputDirectoryError}<small class="command-field-error">{inputDirectoryError}</small>{/if}
    </div>
    <div class="execution-options">
      <div class="execution-options-header">
        <span class="field-label">実行設定</span>
        <button class="text-action defaults-action" type="button" onclick={onResetDefaults} disabled={!defaultsAvailable} title="ahc-plaza.tomlの実行設定に戻す">デフォルトに戻す</button>
      </div>
      <div class="execution-option-fields">
        <label><span class="option-label">各ケースのタイムアウト（ミリ秒）</span><input type="number" min="1" bind:value={timeoutMilliseconds} /></label>
        <label><span class="option-label">スレッド数</span><input type="number" min="0" bind:value={threads} title="0で自動設定" /></label>
      </div>
    </div>
    <label class="comment-field"><span class="field-label">コメント</span><input bind:value={comment} placeholder="コメント" /></label>
    <button class="primary-action launch-action" class:is-busy={loading} type="submit" disabled={loading || solverLoading || !solver || !inputDir || (executionTarget === 'distributed_remote' && enabledWorkerCount === 0)}>{loading ? '実行中…' : '実行'}</button>
  </div>

  <div class="distributed-bar">
    <div class="distributed-mode-field">
      <span class="option-label">実行先</span>
      <div class="distributed-select-wrap">
        <AppleSelect
          bind:value={executionTarget}
          options={executionTargetOptions}
          compact
          disabled={loading}
          ariaLabel="実行先"
        />
      </div>
    </div>
    {#if executionTarget !== 'local'}
      <span class="distributed-pill">
        {scheduleMode === 'deterministic' ? '決定的割り当て' : '動的割り当て'}
      </span>
      <span class="distributed-pill">
        時間補正 {timeScaling ? 'ON' : 'OFF'}
      </span>
    {/if}
    <button type="button" class="text-action" onclick={onConfigureWorkers}>計算資源を設定 ({enabledWorkerCount}台有効)</button>
  </div>

  {#if loading && runProgress}
    {@const isLocalOnly = runProgress.schedule_mode === 'local'}
    <div class="progress-panel">
      <div class="progress-header">
        <strong>{isLocalOnly ? '実行中' : '分散実行中'}: {runProgress.completed_cases} / {runProgress.total_cases} ケース</strong>
        <span class="mono">{runProgress.total_cases > 0 ? Math.round((runProgress.completed_cases / runProgress.total_cases) * 100) : 0}%</span>
      </div>
      <div class="progress-track">
        <div class="progress-fill" style={`width: ${runProgress.total_cases > 0 ? (runProgress.completed_cases / runProgress.total_cases) * 100 : 0}%`}></div>
      </div>
      {#if !isLocalOnly}
        <div class="progress-workers">
          {#each runProgress.workers as w}
            <span class="worker-chip {w.status}">
              {w.name}: {w.completed_cases}{#if w.assigned_cases > 0}/{w.assigned_cases}{/if} ({w.status})
            </span>
          {/each}
        </div>
      {/if}
    </div>
  {/if}
</form>

<style>
  .run-launcher { margin-bottom: 36px; }
  .command-form { display: grid; grid-template-columns: minmax(210px, 1.2fr) minmax(210px, 1.2fr) minmax(280px, .95fr) 132px; align-items: end; gap: 12px; }
  .command-form label, .command-form .field-group { display: grid; gap: 7px; min-width: 0; }
  .command-picker { display: flex; align-items: stretch; }
  .picker-refresh {
    flex: 0 0 60px;
    margin-left: 6px;
    color: var(--graphite-soft);
    background: linear-gradient(180deg, rgba(255, 255, 255, .94) 0%, rgba(247, 249, 250, .92) 100%);
    border: 1px solid color-mix(in srgb, var(--rule-strong) 88%, transparent);
    border-radius: 10px;
    box-shadow: inset 0 1px 0 rgba(255, 255, 255, .9), 0 1px 2px rgba(28, 32, 36, .04);
    font-size: 11px;
  }
  .picker-refresh:hover:not(:disabled) {
    color: var(--selection);
    background: #fff;
    border-color: color-mix(in srgb, var(--selection) 55%, var(--rule-strong));
  }
  .execution-options { display: grid; gap: 7px; min-width: 0; }
  .execution-options-header { display: flex; align-items: center; justify-content: space-between; gap: 12px; min-height: 18px; }
  .execution-option-fields { display: grid; grid-template-columns: minmax(180px, 1fr) 88px; gap: 8px; }
  .option-label { color: var(--pencil); font-size: 10px; white-space: nowrap; }
  .defaults-action { flex: 0 0 auto; }
  .comment-field { grid-column: 1 / 4; }
  .launch-action { grid-column: 4; grid-row: 1; min-height: 38px; }
  .command-field-error { color: var(--failure); font-size: 11px; }
  .distributed-bar { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; margin-top: 12px; padding-top: 12px; border-top: 1px solid var(--rule); }
  .distributed-mode-field { display: flex; align-items: center; gap: 8px; }
  .distributed-select-wrap { min-width: 270px; }
  .distributed-pill { padding: 3px 9px; background: var(--paper-shade); border: 1px solid var(--rule); border-radius: var(--radius-pill); color: var(--graphite-soft); font-size: 11px; }
  .progress-panel { margin-top: 14px; padding: 14px 16px; background: var(--paper); border: 1px solid var(--rule-strong); border-radius: 10px; box-shadow: 0 2px 10px -4px rgba(28, 32, 36, .1); animation: bannerDrop var(--dur-spring) var(--ease-spring) both; }
  .progress-header { display: flex; align-items: center; justify-content: space-between; font-size: 12px; margin-bottom: 8px; }
  .progress-track { height: 7px; background: var(--paper-shade); overflow: hidden; border-radius: var(--radius-pill); }
  .progress-fill { position: relative; height: 100%; background: var(--selection); border-radius: var(--radius-pill); transition: width 360ms var(--ease-spring); overflow: hidden; }
  .progress-fill::after { position: absolute; inset: 0; background: linear-gradient(105deg, transparent 20%, rgba(255, 255, 255, .38) 50%, transparent 80%); animation: iosShimmer 1.4s var(--ease-ios) infinite; content: ''; }
  .progress-workers { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 10px; }
  .worker-chip { padding: 3px 9px; border-radius: var(--radius-pill); background: var(--paper-shade); font: 11px var(--mono); color: var(--graphite-soft); transition: background-color var(--dur-fast) var(--ease-ios), color var(--dur-fast) var(--ease-ios); }
  .worker-chip.failed { color: var(--failure); }
  .worker-chip.done { color: var(--pass); }

  @media (max-width: 1150px) {
    .command-form { grid-template-columns: repeat(2, minmax(200px, 1fr)) 132px; }
    .execution-options { grid-column: 1 / 3; }
    .execution-option-fields { grid-template-columns: minmax(220px, 1fr) minmax(140px, .65fr); }
    .comment-field { grid-column: 1 / 3; }
    .launch-action { grid-column: 3; grid-row: 1; }
  }
</style>
