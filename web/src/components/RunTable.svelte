<script lang="ts">
  import type { Run } from '../lib/types'
  import { directoryName, formatScore, formatTime, runLabel, statusLabel } from '../lib/formatters'
  import { computeScoreAxis } from '../lib/score-scale'
  import ScoreFingerprint from './ScoreFingerprint.svelte'

  export let runs: Run[] = []
  export let selectedRunId = ''
  export let query = ''
  export let compact = false
  export let objective: 'max' | 'min' = 'max'
  export let onSelect: (run: Run) => void = () => {}

  let sharedAxis = true

  $: normalizedQuery = query.trim().toLowerCase()
  $: matchingRuns = runs.filter((run) => !normalizedQuery || [run.id, run.solver_path, run.input_dir, run.comment, run.status]
    .some((value) => value?.toLowerCase().includes(normalizedQuery)))
  $: scoreAxis = computeScoreAxis(matchingRuns, objective)
  $: bestAverage = (() => {
    const scored = matchingRuns.filter((run) => (run.case_count ?? 0) > 0 && Number.isFinite(run.average_score))
    if (scored.length === 0) return null
    return scored.reduce((best, run) => {
      const value = run.average_score as number
      return objective === 'min' ? Math.min(best, value) : Math.max(best, value)
    }, scored[0].average_score as number)
  })()
</script>

<section class:compact class="run-ledger">
  {#if !compact}
  <div class="table-toolbar">
    <div class="table-actions">
      <div class="search-field" class:has-value={query.length > 0}>
        <svg class="search-icon" viewBox="0 0 16 16" fill="none" aria-hidden="true">
          <circle cx="7.2" cy="7.2" r="4.6" stroke="currentColor" stroke-width="1.5" />
          <path d="M10.8 10.8L13.8 13.8" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
        </svg>
        <input class="run-search" bind:value={query} placeholder="Runを検索…" aria-label="Runを検索" />
        {#if query}
          <button type="button" class="search-clear" aria-label="検索をクリア" onclick={() => query = ''}>
            <svg viewBox="0 0 12 12" fill="none" aria-hidden="true">
              <path d="M3.5 3.5L8.5 8.5M8.5 3.5L3.5 8.5" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
            </svg>
          </button>
        {/if}
      </div>
      <span class="count-badge">{matchingRuns.length} / {runs.length}</span>
    </div>
  </div>
  {/if}
  {#if runs.length === 0}
    <div class="empty-state"><strong>まだ実行はありません</strong></div>
  {:else}
    <div class="run-table-scroll">
      <div class="run-table-head">
        <span>実行</span>
        <span>ソースファイル / 入力</span>
        <span>コメント</span>
        <div class="dist-head">
          <div class="dist-head-top">
            <span>スコア分布</span>
            {#if scoreAxis.ready}
              <div class="axis-seg" role="group" aria-label="スコア分布の軸">
                <button type="button" class:active={sharedAxis} onclick={() => sharedAxis = true}>共通</button>
                <button type="button" class:active={!sharedAxis} onclick={() => sharedAxis = false}>個別</button>
              </div>
            {/if}
          </div>
          {#if scoreAxis.ready && sharedAxis}
            <div class="axis-scale">
              <span>{formatScore(scoreAxis.min)}</span>
              <span>{formatScore(scoreAxis.max)}</span>
            </div>
          {/if}
        </div>
        <span>平均</span>
        <span>ケース</span>
        <span>状態</span>
      </div>
      <div class="run-list">
        {#each matchingRuns as run}
          {@const hasScores = (run.case_count ?? 0) > 0}
          {@const isBestAvg = hasScores && bestAverage !== null && run.average_score === bestAverage}
          <button class:selected={selectedRunId === run.id} class="run-row" onclick={() => onSelect(run)}>
            <span class="run-primary"><strong>{runLabel(run.run_number, run.id)}</strong><small>{formatTime(run.created_at)}</small></span>
            <span class="run-setup"><strong>{run.solver_path}</strong><small>{directoryName(run.input_dir)}</small></span>
            <span class="run-comment">{run.comment || '—'}</span>
            <ScoreFingerprint
              {run}
              {sharedAxis}
              scaleMin={scoreAxis.ready ? scoreAxis.min : null}
              scaleMax={scoreAxis.ready ? scoreAxis.max : null}
              bestMedian={scoreAxis.bestMedian}
            />
            <span class="run-score" class:best={isBestAvg}>{hasScores ? formatScore(run.average_score) : '—'}</span>
            <span class="run-cases">{run.case_count ?? '—'}</span>
            <span class="run-status {run.status}">{statusLabel(run.status)}</span>
          </button>
        {/each}
      </div>
    </div>
  {/if}
</section>

<style>
  .run-ledger { overflow: hidden; background: var(--paper); border-radius: 10px; box-shadow: 0 1px 2px rgba(28, 32, 36, .04); }
  .table-toolbar { display: flex; justify-content: flex-end; padding: 12px 0; background: var(--bench); }
  .table-actions { display: flex; align-items: center; gap: 10px; }
  .search-field { position: relative; display: flex; align-items: center; }
  .search-icon {
    position: absolute;
    left: 11px;
    width: 14px;
    height: 14px;
    color: var(--pencil);
    pointer-events: none;
    transition: color var(--dur-fast) var(--ease-ios);
  }
  .search-field:focus-within .search-icon { color: var(--selection); }
  .run-search {
    width: 224px;
    min-height: 34px;
    padding: 6px 30px 6px 32px !important;
    border-radius: 999px !important;
    font-size: 12px !important;
    transition:
      width var(--dur-spring) var(--ease-spring),
      border-color var(--dur-fast) var(--ease-ios),
      background-color var(--dur-fast) var(--ease-ios),
      box-shadow var(--dur-fast) var(--ease-ios) !important;
  }
  .run-search:focus { width: 272px; }
  .search-clear {
    position: absolute;
    right: 7px;
    display: inline-grid;
    place-items: center;
    width: 18px;
    height: 18px;
    padding: 0;
    color: var(--paper);
    background: color-mix(in srgb, var(--pencil) 65%, transparent);
    border-radius: 999px;
    animation: popConfirm 220ms var(--ease-spring);
  }
  .search-clear:hover { background: var(--graphite-soft); }
  .search-clear svg { width: 10px; height: 10px; }
  .run-table-scroll { overflow-x: auto; }
  .run-table-head, .run-row {
    display: grid;
    grid-template-columns: 140px 200px minmax(110px, 1fr) 210px 106px 60px 76px;
    align-items: center;
    gap: 12px;
    min-width: 960px;
    padding: 10px 16px;
  }
  .run-table-head { color: var(--pencil); border-bottom: 1px solid var(--rule); font: 11px var(--mono); }
  .dist-head { display: grid; gap: 3px; }
  .dist-head-top { display: flex; align-items: center; justify-content: space-between; gap: 6px; }
  .axis-seg {
    display: inline-flex;
    padding: 2px;
    background: var(--paper-shade);
    border-radius: 999px;
    gap: 1px;
  }
  .axis-seg button {
    padding: 1px 7px;
    color: var(--pencil);
    background: transparent;
    border-radius: 999px;
    font: 10px var(--font-sans, "Noto Sans JP", sans-serif);
    font-weight: 600;
  }
  .axis-seg button.active {
    color: var(--selection);
    background: #fff;
    box-shadow: 0 1px 2px rgba(28, 32, 36, .12);
  }
  .axis-scale {
    display: flex;
    justify-content: space-between;
    font: 10px var(--mono);
    color: var(--pencil);
    opacity: .85;
  }
  .run-row {
    width: 100%;
    min-height: 58px;
    color: var(--graphite-soft);
    text-align: left;
    background: transparent;
    border-bottom: 1px solid var(--rule);
    transition:
      background-color var(--dur-fast) var(--ease-ios),
      box-shadow var(--dur-fast) var(--ease-ios),
      transform var(--dur-press) var(--ease-press);
  }
  .run-row:last-child { border-bottom: 0; }
  .run-row:hover, .run-row.selected { background: color-mix(in srgb, var(--paper-shade) 78%, #fff); }
  .run-row:active { transform: scale(0.996); }
  .run-row.selected { box-shadow: inset 3px 0 var(--selection); }
  .run-primary { transition: transform var(--dur-fast) var(--ease-ios); }
  .run-row:hover .run-primary { transform: translateX(2px); }
  .run-primary strong, .run-setup strong { display: block; overflow: hidden; color: var(--graphite); font: 13px var(--mono); text-overflow: ellipsis; white-space: nowrap; }
  .run-primary small, .run-setup small { display: block; overflow: hidden; margin-top: 4px; color: var(--pencil); font-size: 11px; text-overflow: ellipsis; white-space: nowrap; }
  .run-comment { overflow: hidden; color: var(--graphite-soft); font-size: 12px; text-overflow: ellipsis; white-space: nowrap; }
  .run-score { font: 13px var(--mono); font-variant-numeric: tabular-nums; }
  .run-score.best { color: var(--selection); font-weight: 600; }
  .run-cases, .run-status { font: 12px var(--mono); }
  .run-status.succeeded { color: var(--pass); }
  .run-status.failed { color: var(--failure); }
  .run-status.running, .run-status.queued { color: var(--selection); }
  .compact .run-table-head, .compact .run-row { min-width: 900px; }
</style>
