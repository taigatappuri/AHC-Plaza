<script module lang="ts">
  export type SelectOption = {
    value: string
    label: string
    note?: string
    disabled?: boolean
    description?: string
  }
  let nextListboxSeq = 0
</script>

<script lang="ts">
  import { onDestroy, tick } from 'svelte'
  import { portal } from '../lib/portal'

  const listboxID = `apple-select-listbox-${++nextListboxSeq}`

  export let value = ''
  export let options: SelectOption[] = []
  export let placeholder = '選択してください'
  export let disabled = false
  export let invalid = false
  export let compact = false
  export let accent: 'default' | 'run-a' | 'run-b' = 'default'
  export let ariaLabel = ''
  export let ariaDescribedBy: string | undefined = undefined
  export let onChange: (nextValue: string) => void = () => {}

  let open = false
  let triggerEl: HTMLButtonElement | undefined
  let menuEl: HTMLDivElement | undefined
  let highlightedIndex = -1
  let openUpward = false
  let menuStyle = ''

  $: selectedOption = options.find((opt) => opt.value === value) ?? null
  $: displayLabel = selectedOption ? selectedOption.label : placeholder
  $: isPlaceholder = !selectedOption || (selectedOption.value === '' && selectedOption.disabled)

  const optionID = (index: number) => `${listboxID}-option-${index}`
  $: activeOptionID = open && options[highlightedIndex] && !options[highlightedIndex].disabled
    ? optionID(highlightedIndex)
    : undefined

  function firstEnabledIndex(from = 0, step = 1): number {
    if (options.length === 0) return -1
    for (let i = 0; i < options.length; i++) {
      const idx = (from + i * step + options.length) % options.length
      if (!options[idx].disabled) return idx
    }
    return -1
  }

  function updateMenuPosition() {
    if (!triggerEl) return
    const rect = triggerEl.getBoundingClientRect()
    const viewportH = window.innerHeight
    const viewportW = window.innerWidth
    const spaceBelow = viewportH - rect.bottom - 12
    const spaceAbove = rect.top - 12
    const estimatedH = Math.min(280, Math.max(80, options.length * 36 + 16))
    openUpward = spaceBelow < estimatedH && spaceAbove > spaceBelow
    const maxH = Math.max(120, Math.min(300, openUpward ? spaceAbove - 8 : spaceBelow - 8))
    const minWidth = Math.min(rect.width, viewportW - 16)
    const width = Math.max(minWidth, compact ? 92 : 160)
    const left = Math.min(Math.max(8, rect.left), Math.max(8, viewportW - width - 8))
    const maxWidth = Math.min(540, viewportW - left - 8)
    const sizeStyle = `left:${left}px;min-width:${minWidth}px;max-width:${maxWidth}px;max-height:${maxH}px;`
    if (openUpward) {
      const bottom = viewportH - rect.top + 6
      menuStyle = `${sizeStyle}bottom:${bottom}px;`
    } else {
      const top = rect.bottom + 6
      menuStyle = `${sizeStyle}top:${top}px;`
    }
  }

  async function openMenu() {
    if (disabled) return
    open = true
    const currentIdx = options.findIndex((o) => o.value === value && !o.disabled)
    highlightedIndex = currentIdx >= 0 ? currentIdx : firstEnabledIndex(0, 1)
    updateMenuPosition()
    addGlobalListeners()
    await tick()
    scrollHighlightedIntoView()
  }

  function closeMenu(focusTrigger = false) {
    if (!open) return
    open = false
    highlightedIndex = -1
    removeGlobalListeners()
    if (focusTrigger) triggerEl?.focus()
  }

  function toggleMenu() {
    if (open) closeMenu(false)
    else void openMenu()
  }

  function selectOption(opt: SelectOption) {
    if (opt.disabled) return
    const changed = value !== opt.value
    value = opt.value
    closeMenu(true)
    if (changed) onChange(opt.value)
  }

  function scrollHighlightedIntoView() {
    if (!menuEl || highlightedIndex < 0) return
    const target = menuEl.querySelector(`[data-option-index="${highlightedIndex}"]`) as HTMLElement | null
    target?.scrollIntoView({ block: 'nearest' })
  }

  function handleKeydown(event: KeyboardEvent) {
    if (disabled) return
    if (!open) {
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp' || event.key === 'Enter' || event.key === ' ') {
        event.preventDefault()
        void openMenu()
      }
      return
    }
    switch (event.key) {
      case 'Escape':
        event.preventDefault()
        closeMenu(true)
        break
      case 'Tab':
        closeMenu(false)
        break
      case 'ArrowDown':
        event.preventDefault()
        highlightedIndex = firstEnabledIndex(highlightedIndex < 0 ? 0 : highlightedIndex + 1, 1)
        scrollHighlightedIntoView()
        break
      case 'ArrowUp':
        event.preventDefault()
        highlightedIndex = firstEnabledIndex(highlightedIndex < 0 ? options.length - 1 : highlightedIndex - 1, -1)
        scrollHighlightedIntoView()
        break
      case 'Home':
        event.preventDefault()
        highlightedIndex = firstEnabledIndex(0, 1)
        scrollHighlightedIntoView()
        break
      case 'End':
        event.preventDefault()
        highlightedIndex = firstEnabledIndex(options.length - 1, -1)
        scrollHighlightedIntoView()
        break
      case 'Enter':
      case ' ':
        event.preventDefault()
        if (highlightedIndex >= 0 && options[highlightedIndex] && !options[highlightedIndex].disabled) {
          selectOption(options[highlightedIndex])
        }
        break
    }
  }

  function handlePointerDown(event: PointerEvent) {
    const target = event.target as Node | null
    if (!target) return
    if (triggerEl?.contains(target) || menuEl?.contains(target)) return
    closeMenu(false)
  }

  function handleViewportChange() {
    if (open) updateMenuPosition()
  }

  function handleWindowScroll(event: Event) {
    if (!open) return
    const target = event.target as Node | null
    if (target && menuEl?.contains(target)) return
    updateMenuPosition()
  }

  function addGlobalListeners() {
    window.addEventListener('pointerdown', handlePointerDown, true)
    window.addEventListener('resize', handleViewportChange)
    window.addEventListener('scroll', handleWindowScroll, true)
  }

  function removeGlobalListeners() {
    window.removeEventListener('pointerdown', handlePointerDown, true)
    window.removeEventListener('resize', handleViewportChange)
    window.removeEventListener('scroll', handleWindowScroll, true)
  }

  onDestroy(() => {
    removeGlobalListeners()
  })
</script>

<div class="apple-select" class:compact class:open class:disabled class:invalid class:accent-a={accent === 'run-a'} class:accent-b={accent === 'run-b'}>
  <button
    bind:this={triggerEl}
    type="button"
    class="select-trigger"
    role="combobox"
    aria-haspopup="listbox"
    aria-expanded={open}
    aria-controls={open ? listboxID : undefined}
    aria-activedescendant={activeOptionID}
    aria-label={ariaLabel || undefined}
    aria-describedby={ariaDescribedBy}
    {disabled}
    onclick={toggleMenu}
    onkeydown={handleKeydown}
  >
    <span class="select-value" class:placeholder={isPlaceholder} title={selectedOption?.note || undefined}>
      {displayLabel}
      {#if selectedOption?.note}<span class="selected-note">{selectedOption.note}</span>{/if}
    </span>
    <span class="select-chevron" aria-hidden="true">
      <svg viewBox="0 0 12 16" fill="none">
        <path d="M3 6.25L6 3.25L9 6.25" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
        <path d="M3 9.75L6 12.75L9 9.75" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
      </svg>
    </span>
  </button>

  {#if open}
    <div
      use:portal
      id={listboxID}
      bind:this={menuEl}
      class="select-popover"
      class:upward={openUpward}
      role="listbox"
      aria-label={ariaLabel || undefined}
      style={menuStyle}
    >
      {#if options.length === 0}
        <div class="select-empty">候補がありません</div>
      {:else}
        {#each options as opt, index (opt.value + '::' + index)}
          {@const selected = opt.value === value}
          <button
            type="button"
            role="option"
            id={optionID(index)}
            tabindex="-1"
            data-option-index={index}
            aria-selected={selected}
            disabled={opt.disabled}
            class="select-option"
            class:selected
            class:highlighted={index === highlightedIndex}
            onmouseenter={() => { if (!opt.disabled) highlightedIndex = index }}
            onclick={() => selectOption(opt)}
          >
            <span class="option-text">
              <span class="option-label">{opt.label}</span>
              {#if opt.note}<span class="option-note">{opt.note}</span>{/if}
              {#if opt.description}<small class="option-desc">{opt.description}</small>{/if}
            </span>
            <span class="option-check" aria-hidden="true">
              {#if selected}
                <svg viewBox="0 0 14 14" fill="none">
                  <path d="M2.8 7.4L5.6 10.2L11.4 3.8" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" />
                </svg>
              {/if}
            </span>
          </button>
        {/each}
      {/if}
    </div>
  {/if}
</div>

<style>
  .apple-select {
    position: relative;
    width: 100%;
    min-width: 0;
  }
  .select-trigger {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    width: 100%;
    min-height: 38px;
    padding: 7px 10px 7px 12px;
    color: var(--graphite);
    background: linear-gradient(180deg, rgba(255, 255, 255, .96) 0%, rgba(248, 250, 251, .92) 100%);
    border: 1px solid color-mix(in srgb, var(--rule-strong) 88%, transparent);
    border-radius: 10px;
    box-shadow:
      inset 0 1px 0 rgba(255, 255, 255, .95),
      0 1px 2px rgba(28, 32, 36, .05);
    font-size: 13px;
    text-align: left;
  }
  .apple-select.compact .select-trigger {
    min-height: 34px;
    padding: 5px 8px 5px 10px;
    border-radius: 9px;
    font-size: 12px;
  }
  .select-trigger:hover:not(:disabled) {
    background: #fff;
    border-color: color-mix(in srgb, var(--graphite-soft) 38%, var(--rule-strong));
    box-shadow:
      inset 0 1px 0 #fff,
      0 2px 6px -2px rgba(28, 32, 36, .1);
  }
  .apple-select.open .select-trigger,
  .select-trigger:focus-visible {
    background: #fff;
    border-color: var(--selection);
    box-shadow:
      0 0 0 3.5px color-mix(in srgb, var(--selection) 18%, transparent),
      0 2px 8px -2px rgba(18, 101, 176, .16);
  }
  .select-trigger:active:not(:disabled) {
    transform: scale(0.988);
  }
  .apple-select.invalid .select-trigger {
    border-color: var(--failure);
    box-shadow: 0 0 0 3px rgba(194, 59, 50, .14);
  }
  .apple-select.accent-a .select-trigger {
    border-color: color-mix(in srgb, var(--run-a) 48%, var(--rule-strong));
    box-shadow: inset 3px 0 0 var(--run-a), inset 0 1px 0 rgba(255, 255, 255, .9), 0 1px 2px rgba(28, 32, 36, .05);
  }
  .apple-select.accent-a.open .select-trigger {
    border-color: var(--run-a);
    box-shadow: inset 3px 0 0 var(--run-a), 0 0 0 3.5px color-mix(in srgb, var(--run-a) 18%, transparent);
  }
  .apple-select.accent-b .select-trigger {
    border-color: color-mix(in srgb, var(--run-b) 48%, var(--rule-strong));
    box-shadow: inset 3px 0 0 var(--run-b), inset 0 1px 0 rgba(255, 255, 255, .9), 0 1px 2px rgba(28, 32, 36, .05);
  }
  .apple-select.accent-b.open .select-trigger {
    border-color: var(--run-b);
    box-shadow: inset 3px 0 0 var(--run-b), 0 0 0 3.5px color-mix(in srgb, var(--run-b) 18%, transparent);
  }

  .select-value {
    flex: 1 1 auto;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .select-value.placeholder {
    color: #8b9297;
  }
  .selected-note {
    margin-inline-start: .4em;
    color: var(--graphite-soft);
  }
  .select-chevron {
    display: inline-grid;
    place-items: center;
    flex: 0 0 20px;
    width: 20px;
    height: 20px;
    color: var(--pencil);
    background: color-mix(in srgb, var(--paper-shade) 70%, transparent);
    border-radius: 6px;
    transition:
      background-color var(--dur-fast) var(--ease-ios),
      color var(--dur-fast) var(--ease-ios),
      transform var(--dur-spring) var(--ease-spring);
  }
  .select-chevron svg {
    width: 11px;
    height: 14px;
  }
  .apple-select.open .select-chevron {
    color: #fff;
    background: var(--selection);
    transform: scale(1.06);
  }
  .apple-select.accent-a.open .select-chevron { background: var(--run-a); }
  .apple-select.accent-b.open .select-chevron { background: var(--run-b); }

  .select-popover {
    position: fixed;
    z-index: 1000;
    display: grid;
    gap: 2px;
    padding: 6px;
    overflow-y: auto;
    background: rgba(252, 253, 254, .86);
    border: 1px solid rgba(255, 255, 255, .9);
    border-radius: 14px;
    box-shadow:
      0 0 0 1px rgba(28, 32, 36, .08),
      0 18px 42px -10px rgba(15, 23, 32, .24),
      0 6px 16px -6px rgba(15, 23, 32, .12),
      inset 0 1px 0 rgba(255, 255, 255, .95);
    backdrop-filter: blur(26px) saturate(190%);
    -webkit-backdrop-filter: blur(26px) saturate(190%);
    transform-origin: top center;
    animation: popoverSpringDown 240ms var(--ease-spring) both;
  }
  .select-popover.upward {
    transform-origin: bottom center;
    animation: popoverSpringUp 240ms var(--ease-spring) both;
  }
  .select-option {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    width: 100%;
    padding: 8px 10px;
    color: var(--graphite);
    background: transparent;
    border-radius: 9px;
    font-size: 13px;
    text-align: left;
    transition:
      background-color 140ms var(--ease-ios),
      color 140ms var(--ease-ios),
      transform var(--dur-press) var(--ease-press);
  }
  .select-option:active:not(:disabled) {
    transform: scale(0.98);
  }
  .select-option.highlighted:not(:disabled) {
    background: color-mix(in srgb, var(--selection) 11%, transparent);
    color: var(--graphite);
  }
  .select-option.selected {
    color: var(--selection);
    font-weight: 600;
  }
  .select-option.selected.highlighted {
    background: color-mix(in srgb, var(--selection) 15%, transparent);
  }
  .select-option:disabled {
    color: var(--pencil);
    opacity: .45;
  }
  .option-text {
    display: grid;
    gap: 2px;
    min-width: 0;
  }
  .option-label {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .option-note {
    color: var(--graphite-soft);
    font-size: .8125rem;
    font-weight: 400;
    line-height: 1.4;
    white-space: pre-line;
    overflow-wrap: anywhere;
  }
  .option-desc {
    color: var(--pencil);
    font-size: 11px;
    font-weight: 400;
  }
  .option-check {
    display: inline-grid;
    place-items: center;
    flex: 0 0 16px;
    width: 16px;
    height: 16px;
    color: var(--selection);
  }
  .option-check svg {
    width: 14px;
    height: 14px;
    animation: checkPop 240ms var(--ease-spring) both;
  }
  .select-empty {
    padding: 12px 10px;
    color: var(--pencil);
    font-size: 12px;
    text-align: center;
  }

  @keyframes popoverSpringDown {
    from { opacity: 0; transform: translate3d(0, -6px, 0) scale(0.96); }
    to { opacity: 1; transform: translate3d(0, 0, 0) scale(1); }
  }
  @keyframes popoverSpringUp {
    from { opacity: 0; transform: translate3d(0, 6px, 0) scale(0.96); }
    to { opacity: 1; transform: translate3d(0, 0, 0) scale(1); }
  }
  @keyframes checkPop {
    from { opacity: 0; transform: scale(0.6); }
    to { opacity: 1; transform: scale(1); }
  }
</style>
