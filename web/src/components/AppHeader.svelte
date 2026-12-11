<script lang="ts">
  import { onMount, tick } from 'svelte'
  import type { Tab, TabDefinition } from '../lib/types'

  export let tabs: TabDefinition[] = []
  export let activeTab: Tab
  export let problem = ''
  export let onNavigate: (tab: Tab) => void = () => {}

  let navEl: HTMLElement | undefined
  let tabButtons: Record<string, HTMLButtonElement | null> = {}
  let indicatorX = 0
  let indicatorWidth = 0
  let indicatorReady = false
  let indicatorAnimated = false

  async function syncIndicator(animate: boolean) {
    await tick()
    const button = tabButtons[activeTab]
    if (!button) return
    indicatorX = button.offsetLeft
    indicatorWidth = button.offsetWidth
    if (!indicatorReady) {
      indicatorReady = true
      requestAnimationFrame(() => {
        indicatorAnimated = true
      })
    } else if (animate) {
      indicatorAnimated = true
    }
  }

  $: if (activeTab && tabs.length > 0 && navEl) {
    void syncIndicator(true)
  }

  onMount(() => {
    void syncIndicator(false)
    if (!navEl || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(() => {
      void syncIndicator(false)
    })
    observer.observe(navEl)
    return () => observer.disconnect()
  })
</script>

<header class="app-header">
  <div class="product-context">
    <strong>AHC Plaza</strong>
    <span>{problem || 'project'}</span>
  </div>

  <nav aria-label="メインナビゲーション" bind:this={navEl}>
    {#if indicatorReady}
      <span
        class="nav-pill-indicator"
        class:animated={indicatorAnimated}
        aria-hidden="true"
        style={`width:${indicatorWidth}px;transform:translate3d(${indicatorX}px,0,0)`}
      ></span>
    {/if}
    {#each tabs as tab}
      <button
        bind:this={tabButtons[tab.id]}
        class:active={activeTab === tab.id}
        title={tab.hint}
        aria-current={activeTab === tab.id ? 'page' : undefined}
        onclick={() => onNavigate(tab.id)}
      >{tab.label}</button>
    {/each}
  </nav>
</header>

<style>
  .app-header {
    position: sticky;
    z-index: 20;
    top: 0;
    display: grid;
    grid-template-columns: auto minmax(0, 1fr);
    align-items: center;
    min-height: 54px;
    padding: 0 24px;
    background: color-mix(in srgb, var(--paper) 82%, transparent);
    border-bottom: 1px solid color-mix(in srgb, var(--rule) 85%, transparent);
    box-shadow: 0 1px 0 rgba(255, 255, 255, .65) inset, 0 4px 16px -12px rgba(28, 32, 36, .18);
    backdrop-filter: blur(20px) saturate(180%);
    -webkit-backdrop-filter: blur(20px) saturate(180%);
  }
  .product-context { display: flex; align-self: stretch; align-items: center; gap: 12px; min-width: 0; padding-right: 24px; border-right: 1px solid var(--rule); }
  .product-context strong { color: var(--graphite); font-size: 16px; letter-spacing: -.02em; }
  .product-context span { overflow: hidden; color: var(--pencil); font: 11px var(--mono); text-overflow: ellipsis; white-space: nowrap; }
  nav {
    position: relative;
    display: inline-flex;
    align-items: center;
    gap: 2px;
    width: fit-content;
    margin-left: 12px;
    padding: 4px;
    background: color-mix(in srgb, var(--paper-shade) 76%, transparent);
    border: 1px solid color-mix(in srgb, var(--rule) 80%, transparent);
    border-radius: 999px;
    box-shadow: inset 0 1px 2px rgba(28, 32, 36, .05);
  }
  .nav-pill-indicator {
    position: absolute;
    z-index: 0;
    top: 4px;
    bottom: 4px;
    left: 0;
    background: linear-gradient(180deg, rgba(255, 255, 255, .96) 0%, rgba(252, 253, 253, .88) 100%);
    border: 1px solid color-mix(in srgb, var(--rule-strong) 55%, rgba(255, 255, 255, .9));
    border-radius: 999px;
    box-shadow:
      inset 0 1px 0 rgba(255, 255, 255, .95),
      0 2px 8px -2px rgba(28, 32, 36, .14),
      0 1px 2px rgba(28, 32, 36, .08);
    pointer-events: none;
    will-change: transform, width;
  }
  .nav-pill-indicator.animated {
    transition:
      transform var(--dur-spring) var(--ease-spring),
      width var(--dur-spring) var(--ease-spring);
  }
  nav button {
    position: relative;
    z-index: 1;
    min-width: 64px;
    height: 32px;
    padding: 0 14px;
    color: var(--pencil);
    background: transparent;
    border-radius: 999px;
    font-size: 13px;
    font-weight: 500;
  }
  nav button:hover:not(.active) { color: var(--graphite); }
  nav button.active { color: var(--selection); font-weight: 600; }
  nav button:active { transform: scale(0.95); }
  @media (max-width: 1050px) {
    .app-header { padding-inline: 20px; }
    .product-context { padding-right: 18px; }
  }
</style>
