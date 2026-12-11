<script lang="ts">
  import { formatScore } from '../lib/formatters'
  import { portal } from '../lib/portal'
  import type { Run } from '../lib/types'

  export let run: Run
  export let scaleMin: number | null = null
  export let scaleMax: number | null = null
  export let bestMedian: number | null = null
  export let sharedAxis = true

  let wrapEl: HTMLSpanElement | undefined
  let hovering = false
  let tipStyle = ''
  let tipBelow = false

  const position = (value: number | undefined, lo: number, hi: number) => {
    if (value == null || !Number.isFinite(value)) return 50
    if (lo >= hi) return 50
    return Math.max(0, Math.min(100, ((value - lo) / (hi - lo)) * 100))
  }

  $: min = run.min_score ?? 0
  $: max = run.max_score ?? 0
  $: ready = (run.case_count ?? 0) > 0 && [min, run.q1_score, run.median_score, run.q3_score, max].every(Number.isFinite)
  $: useShared = sharedAxis && scaleMin !== null && scaleMax !== null && scaleMax > scaleMin
  $: lo = useShared ? (scaleMin as number) : min
  $: hi = useShared ? (scaleMax as number) : max
  $: clippedLeft = useShared && min < lo
  $: clippedRight = useShared && max > hi
  $: whiskerStart = position(min, lo, hi)
  $: whiskerEnd = position(max, lo, hi)
  $: q1 = position(run.q1_score, lo, hi)
  $: median = position(run.median_score, lo, hi)
  $: q3 = position(run.q3_score, lo, hi)
  $: bestGuide = useShared && bestMedian !== null ? position(bestMedian, lo, hi) : null
  $: description = ready
    ? `最小 ${formatScore(min)}、Q1 ${formatScore(run.q1_score)}、中央値 ${formatScore(run.median_score)}、Q3 ${formatScore(run.q3_score)}、最大 ${formatScore(max)}`
    : 'スコアなし'

  function showTooltip() {
    if (!ready || !wrapEl) return
    const rect = wrapEl.getBoundingClientRect()
    const centerX = Math.max(160, Math.min(window.innerWidth - 160, rect.left + rect.width / 2))
    tipBelow = rect.top < 72
    if (tipBelow) {
      tipStyle = `left:${centerX}px;top:${rect.bottom + 8}px;`
    } else {
      tipStyle = `left:${centerX}px;top:${rect.top - 8}px;`
    }
    hovering = true
  }

  function hideTooltip() {
    hovering = false
  }
</script>

<span
  bind:this={wrapEl}
  class:empty={!ready}
  class="score-fingerprint"
  role="img"
  aria-label={description}
  onmouseenter={showTooltip}
  onmouseleave={hideTooltip}
>
  {#if ready}
    <span class="weather-track">
      {#if bestGuide !== null}
        <i class="best-guide" style={`left:${bestGuide}%;`}></i>
      {/if}
      <i class="whisker" style={`left:${whiskerStart}%;width:${Math.max(1, whiskerEnd - whiskerStart)}%;`}></i>
      <i class="quartile" style={`left:${q1}%;width:${Math.max(3, q3 - q1)}%;`}></i>
      <i class="median" style={`left:${median}%;`}></i>
      {#if clippedLeft}<em class="clip-indicator left" aria-hidden="true">◀</em>{/if}
      {#if clippedRight}<em class="clip-indicator right" aria-hidden="true">▶</em>{/if}
    </span>
    {#if hovering}
      <span use:portal class="glass-tooltip" class:below={tipBelow} style={tipStyle} aria-hidden="true">
        <span>最小 {formatScore(min)}</span>
        <span>Q1–Q3 {formatScore(run.q1_score)}–{formatScore(run.q3_score)}</span>
        <span>中央値 <b>{formatScore(run.median_score)}</b></span>
        <span>最大 {formatScore(max)}</span>
        {#if run.stddev_score != null && Number.isFinite(run.stddev_score)}
          <span>±{formatScore(run.stddev_score)}</span>
        {/if}
      </span>
    {/if}
  {:else}
    <span>スコアなし</span>
  {/if}
</span>

<style>
  .score-fingerprint {
    position: relative;
    display: flex;
    align-items: center;
    width: 100%;
    height: 26px;
  }
  .weather-track {
    position: relative;
    display: block;
    width: 100%;
    height: 6px;
    border-radius: 999px;
    background: color-mix(in srgb, var(--graphite) 8%, transparent);
  }
  .weather-track i {
    position: absolute;
    display: block;
  }
  .best-guide {
    top: -6px;
    bottom: -6px;
    width: 1px;
    border-left: 1px dashed color-mix(in srgb, var(--selection) 42%, transparent);
    pointer-events: none;
  }
  .whisker {
    top: 2px;
    height: 2px;
    border-radius: 999px;
    background: color-mix(in srgb, var(--selection) 34%, transparent);
    transition: left 300ms var(--ease-spring), width 300ms var(--ease-spring);
  }
  .quartile {
    top: 0;
    height: 6px;
    min-width: 6px;
    border-radius: 999px;
    background: linear-gradient(90deg, color-mix(in srgb, var(--selection) 64%, #6cb4ee) 0%, var(--selection) 100%);
    box-shadow: 0 1px 4px color-mix(in srgb, var(--selection) 28%, transparent);
    transition: left 300ms var(--ease-spring), width 300ms var(--ease-spring);
  }
  .median {
    top: 50%;
    width: 11px;
    height: 11px;
    margin-left: -5.5px;
    transform: translateY(-50%);
    border-radius: 999px;
    background: #fff;
    border: 2.5px solid var(--selection);
    box-shadow: 0 1px 4px rgba(28, 32, 36, .26);
    transition: left 300ms var(--ease-spring), transform 180ms var(--ease-spring);
  }
  .score-fingerprint:hover .median {
    transform: translateY(-50%) scale(1.22);
  }
  .clip-indicator {
    position: absolute;
    top: 50%;
    transform: translateY(-50%);
    font-style: normal;
    font-size: 9px;
    line-height: 1;
    color: var(--failure);
    pointer-events: none;
  }
  .clip-indicator.left { left: -2px; }
  .clip-indicator.right { right: -2px; }
  .glass-tooltip {
    position: fixed;
    z-index: 1100;
    display: inline-flex;
    align-items: center;
    gap: 10px;
    padding: 6px 11px;
    border-radius: 10px;
    white-space: nowrap;
    pointer-events: none;
    color: var(--graphite);
    font: 11px var(--mono);
    background: rgba(252, 253, 254, .88);
    border: 1px solid rgba(255, 255, 255, .92);
    box-shadow:
      0 0 0 1px rgba(28, 32, 36, .08),
      0 12px 28px -8px rgba(15, 23, 32, .22),
      0 4px 10px -4px rgba(15, 23, 32, .1);
    backdrop-filter: blur(22px) saturate(190%);
    -webkit-backdrop-filter: blur(22px) saturate(190%);
    transform: translate(-50%, -100%);
    animation: tipRevealUp 200ms var(--ease-spring) both;
  }
  .glass-tooltip.below {
    transform: translate(-50%, 0);
    animation: tipRevealDown 200ms var(--ease-spring) both;
  }
  .glass-tooltip b {
    color: var(--selection);
    font-weight: 600;
  }
  .score-fingerprint.empty {
    color: var(--pencil);
    font: 11px var(--mono);
  }
  @keyframes tipRevealUp {
    from { opacity: 0; transform: translate(-50%, calc(-100% + 5px)) scale(0.96); }
    to { opacity: 1; transform: translate(-50%, -100%) scale(1); }
  }
  @keyframes tipRevealDown {
    from { opacity: 0; transform: translate(-50%, -5px) scale(0.96); }
    to { opacity: 1; transform: translate(-50%, 0) scale(1); }
  }
</style>
