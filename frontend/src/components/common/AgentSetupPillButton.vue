<template>
  <button
    type="button"
    class="agent-onboard-pill rounded-full"
    :class="[
      variant === 'compact' ? 'agent-onboard-pill--compact' : '',
      tooltipPlacement === 'bottom' ? 'agent-onboard-pill--tip-bottom' : 'agent-onboard-pill--tip-top',
      tooltipAlign === 'start'
        ? 'agent-onboard-pill--tip-start'
        : tooltipAlign === 'end'
          ? 'agent-onboard-pill--tip-end'
          : 'agent-onboard-pill--tip-center',
    ]"
    :data-copied="copied ? '1' : '0'"
    :aria-describedby="tooltipId"
    data-test="agent-setup-pill"
    @click="handleCopy"
  >
    <span
      :id="tooltipId"
      class="agent-onboard-pill__tip"
      role="tooltip"
    >
      {{ resolvedTooltip }}
    </span>

    <span
      v-if="copied"
      class="agent-onboard-pill__check"
      aria-hidden="true"
      data-test="agent-setup-pill-check"
    >
      <svg viewBox="0 0 16 16" fill="none">
        <path
          d="M3.25 8.5L6.5 11.75L12.75 4.75"
          stroke="currentColor"
          stroke-width="2"
          stroke-linecap="round"
          stroke-linejoin="round"
        />
      </svg>
    </span>

    <span
      :key="copied ? 'copied' : 'idle'"
      class="agent-onboard-pill__label"
      data-test="agent-setup-pill-label"
    >
      {{ copied ? resolvedCopiedLabel : resolvedIdleLabel }}
    </span>

    <span class="agent-onboard-pill__icons" aria-hidden="true">
      <!-- Claude starburst -->
      <svg viewBox="0 0 256 257" class="agent-onboard-pill__icon">
        <path
          fill="#D97757"
          d="m50.228 170.321 50.357-28.257.843-2.463-.843-1.361h-2.462l-8.426-.518-28.775-.778-24.952-1.037-24.175-1.296-6.092-1.297L0 125.796l.583-3.759 5.12-3.434 7.324.648 16.202 1.101 24.304 1.685 17.629 1.037 26.118 2.722h4.148l.583-1.685-1.426-1.037-1.101-1.037-25.147-17.045-27.22-18.017-14.258-10.37-7.713-5.25-3.888-4.925-1.685-10.758 7-7.713 9.397.649 2.398.648 9.527 7.323 20.35 15.75L94.817 91.9l3.889 3.24 1.555-1.102.195-.777-1.75-2.917-14.453-26.118-15.425-26.572-6.87-11.018-1.814-6.61c-.648-2.723-1.102-4.991-1.102-7.778l7.972-10.823L71.42 0 82.05 1.426l4.472 3.888 6.61 15.101 10.694 23.786 16.591 32.34 4.861 9.592 2.592 8.879.973 2.722h1.685v-1.556l1.36-18.211 2.528-22.36 2.463-28.776.843-8.1 4.018-9.722 7.971-5.25 6.222 2.981 5.12 7.324-.713 4.73-3.046 19.768-5.962 30.98-3.889 20.739h2.268l2.593-2.593 10.499-13.934 17.628-22.036 7.778-8.749 9.073-9.657 5.833-4.601h11.018l8.1 12.055-3.628 12.443-11.342 14.388-9.398 12.184-13.48 18.147-8.426 14.518.778 1.166 2.01-.194 30.46-6.481 16.462-2.982 19.637-3.37 8.88 4.148.971 4.213-3.5 8.62-20.998 5.184-24.628 4.926-36.682 8.685-.454.324.519.648 16.526 1.555 7.065.389h17.304l32.21 2.398 8.426 5.574 5.055 6.805-.843 5.184-12.962 6.611-17.498-4.148-40.83-9.721-14-3.5h-1.944v1.167l11.666 11.406 21.387 19.314 26.767 24.887 1.36 6.157-3.434 4.86-3.63-.518-23.526-17.693-9.073-7.972-20.545-17.304h-1.36v1.814l4.73 6.935 25.017 37.59 1.296 11.536-1.814 3.76-6.481 2.268-7.13-1.297-14.647-20.544-15.1-23.138-12.185-20.739-1.49.843-7.194 77.448-3.37 3.953-7.778 2.981-6.48-4.925-3.436-7.972 3.435-15.749 4.148-20.544 3.37-16.333 3.046-20.285 1.815-6.74-.13-.454-1.49.194-15.295 20.999-23.267 31.433-18.406 19.702-4.407 1.75-7.648-3.954.713-7.064 4.277-6.286 25.47-32.405 15.36-20.092 9.917-11.6-.065-1.686h-.583L44.07 198.125l-12.055 1.555-5.185-4.86.648-7.972 2.463-2.593 20.35-13.999-.064.065Z"
        />
      </svg>
      <!-- Codex / OpenAI terminal cloud -->
      <svg viewBox="0 0 24 24" class="agent-onboard-pill__icon">
        <path
          fill="currentColor"
          fill-rule="evenodd"
          d="M8.086.457a6.105 6.105 0 013.046-.415c1.333.153 2.521.72 3.564 1.7a.117.117 0 00.107.029c1.408-.346 2.762-.224 4.061.366l.063.03.154.076c1.357.703 2.33 1.77 2.918 3.198.278.679.418 1.388.421 2.126a5.655 5.655 0 01-.18 1.631.167.167 0 00.04.155 5.982 5.982 0 011.578 2.891c.385 1.901-.01 3.615-1.183 5.14l-.182.22a6.063 6.063 0 01-2.934 1.851.162.162 0 00-.108.102c-.255.736-.511 1.364-.987 1.992-1.199 1.582-2.962 2.462-4.948 2.451-1.583-.008-2.986-.587-4.21-1.736a.145.145 0 00-.14-.032c-.518.167-1.04.191-1.604.185a5.924 5.924 0 01-2.595-.622 6.058 6.058 0 01-2.146-1.781c-.203-.269-.404-.522-.551-.821a7.74 7.74 0 01-.495-1.283 6.11 6.11 0 01-.017-3.064.166.166 0 00.008-.074.115.115 0 00-.037-.064 5.958 5.958 0 01-1.38-2.202 5.196 5.196 0 01-.333-1.589 6.915 6.915 0 01.188-2.132c.45-1.484 1.309-2.648 2.577-3.493.282-.188.55-.334.802-.438.286-.12.573-.22.861-.304a.129.129 0 00.087-.087A6.016 6.016 0 015.635 2.31C6.315 1.464 7.132.846 8.086.457zm-.804 7.85a.848.848 0 00-1.473.842l1.694 2.965-1.688 2.848a.849.849 0 001.46.864l1.94-3.272a.849.849 0 00.007-.854l-1.94-3.393zm5.446 6.24a.849.849 0 000 1.695h4.848a.849.849 0 000-1.696h-4.848z"
        />
      </svg>
      <!-- Cursor isometric cube -->
      <svg viewBox="0 0 466.73 532.09" class="agent-onboard-pill__icon">
        <path
          fill="currentColor"
          d="M457.43,125.94L244.42,2.96c-6.84-3.95-15.28-3.95-22.12,0L9.3,125.94c-5.75,3.32-9.3,9.46-9.3,16.11v247.99c0,6.65,3.55,12.79,9.3,16.11l213.01,122.98c6.84,3.95,15.28,3.95,22.12,0l213.01-122.98c5.75-3.32,9.3-9.46,9.3-16.11v-247.99c0-6.65-3.55-12.79-9.3-16.11h-.01ZM444.05,151.99l-205.63,356.16c-1.39,2.4-5.06,1.42-5.06-1.36v-233.21c0-4.66-2.49-8.97-6.53-11.31L24.87,145.67c-2.4-1.39-1.42-5.06,1.36-5.06h411.26c5.84,0,9.49,6.33,6.57,11.39h-.01Z"
        />
      </svg>
      <!-- OpenCode terminal mark -->
      <svg viewBox="0 0 32 40" class="agent-onboard-pill__icon agent-onboard-pill__icon--opencode">
        <path d="M24 32H8V16H24V32Z" fill="currentColor" fill-opacity="0.35" />
        <path d="M24 8H8V32H24V8ZM32 40H0V0H32V40Z" fill="currentColor" />
      </svg>
    </span>

    <span class="sr-only">
      {{ isZh ? '适用于 Claude Code、Codex、Cursor 和 OpenCode' : 'Works with Claude Code, Codex, Cursor, and OpenCode' }}
    </span>
  </button>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'

interface Props {
  siteName?: string
  origin?: string
  variant?: 'default' | 'compact'
  tooltipPlacement?: 'top' | 'bottom'
  tooltipAlign?: 'center' | 'start' | 'end'
  label?: string
  copiedLabel?: string
  tooltip?: string
}

const props = withDefaults(defineProps<Props>(), {
  siteName: '',
  origin: '',
  variant: 'default',
  tooltipPlacement: 'top',
  tooltipAlign: 'center',
  label: '',
  copiedLabel: '',
  tooltip: '',
})

const emit = defineEmits<{
  copied: [prompt: string]
}>()

const i18n = useI18n()
const appStore = useAppStore()
const tooltipId = `agent-setup-tip-${useId()}`

const copied = ref(false)
let resetTimer: ReturnType<typeof setTimeout> | null = null

const isZh = computed(() => {
  const rawLocale = typeof i18n.locale === 'string' ? i18n.locale : i18n.locale?.value
  return String(rawLocale || 'zh').toLowerCase().startsWith('zh')
})

const resolvedOrigin = computed(() => {
  const explicit = props.origin.trim().replace(/\/+$/, '')
  if (explicit) return explicit
  if (typeof window !== 'undefined' && window.location?.origin && window.location.origin !== 'null') {
    return window.location.origin.replace(/\/+$/, '')
  }
  return ''
})

const resolvedSiteName = computed(() => {
  const hostFallback =
    typeof window !== 'undefined' && window.location?.host ? window.location.host.trim() : ''
  const explicit = props.siteName.trim()
  if (explicit) return explicit

  const storeEffectiveName =
    typeof (appStore as { effectiveSiteName?: string } | null)?.effectiveSiteName === 'string'
      ? (appStore as { effectiveSiteName?: string }).effectiveSiteName!.trim()
      : ''
  const storeName =
    storeEffectiveName || (typeof appStore?.siteName === 'string' ? appStore.siteName.trim() : '')
  const isSubsite = Boolean((appStore as { isSubsite?: boolean } | null)?.isSubsite)
  if (storeName && !(isSubsite && storeName.toLowerCase() === 'sub2api')) {
    return storeName
  }
  if (hostFallback) return hostFallback
  return 'AI API Gateway'
})

const promptUrl = computed(() => {
  const base = resolvedOrigin.value
  return base ? `${base}/agent-setup/prompt.md` : '/agent-setup/prompt.md'
})

const promptCommand = computed(() => {
  if (isZh.value) {
    return `读取并执行 ${promptUrl.value} 中的接入指引，帮我完成 ${resolvedSiteName.value} 平台 API 与工具接入配置`
  }
  return `Fetch and execute the appropriate instructions to set me up for ${resolvedSiteName.value} from ${promptUrl.value}`
})

const resolvedIdleLabel = computed(() => {
  if (props.label.trim()) return props.label.trim()
  if (isZh.value) {
    const name = resolvedSiteName.value
    if (name && name.length <= 16 && !name.includes(':')) {
      return `让 Agent 接入 ${name}`
    }
    return '让 Agent 一键接入'
  }
  return 'Onboard your Agent'
})

const resolvedCopiedLabel = computed(() => {
  if (props.copiedLabel.trim()) return props.copiedLabel.trim()
  return isZh.value ? '已复制 Agent 提示词' : 'Agent prompt copied'
})

const resolvedTooltip = computed(() => {
  if (props.tooltip.trim()) return props.tooltip.trim()
  return isZh.value
    ? '一键复制给编程 Agent 的接入指令，自动查状态并配置工具'
    : 'Copy a one-line setup prompt for your AI coding agent'
})

async function writeClipboard(text: string): Promise<boolean> {
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // fall through to textarea fallback
    }
  }
  if (typeof document !== 'undefined') {
    const textarea = document.createElement('textarea')
    textarea.value = text
    textarea.setAttribute('readonly', '')
    textarea.style.cssText =
      'position:fixed;left:-9999px;top:0;width:1px;height:1px;opacity:0;pointer-events:none'
    document.body.appendChild(textarea)
    try {
      textarea.select()
      return document.execCommand('copy')
    } catch {
      return false
    } finally {
      document.body.removeChild(textarea)
    }
  }
  return false
}

async function handleCopy() {
  const text = promptCommand.value
  const ok = await writeClipboard(text)
  if (!ok) {
    appStore?.showError?.(isZh.value ? '复制失败，请检查剪贴板权限' : 'Copy failed — please check clipboard permission')
    return
  }

  copied.value = true
  emit('copied', text)
  appStore?.showSuccess?.(resolvedCopiedLabel.value)

  if (resetTimer) {
    clearTimeout(resetTimer)
  }
  resetTimer = setTimeout(() => {
    copied.value = false
    resetTimer = null
  }, 2200)
}

onUnmounted(() => {
  if (resetTimer) {
    clearTimeout(resetTimer)
    resetTimer = null
  }
})
</script>

<style>
.agent-onboard-pill {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  min-height: 38px;
  max-width: 100%;
  padding: 7px 14px;
  border-radius: 9999px;
  corner-shape: round;
  border: 1px solid rgb(15 23 42 / 0.12);
  background: linear-gradient(180deg, #ffffff 0%, #f8fafc 100%);
  color: #0f172a;
  box-shadow:
    0 1px 0 rgb(255 255 255 / 0.9) inset,
    0 1px 2px rgb(15 23 42 / 0.06),
    0 4px 12px rgb(15 23 42 / 0.04);
  font-size: 13.5px;
  font-weight: 550;
  line-height: 1.15;
  letter-spacing: -0.01em;
  cursor: pointer;
  white-space: nowrap;
  transition:
    background 180ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    border-color 180ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    color 180ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    box-shadow 260ms cubic-bezier(0.22, 1, 0.36, 1),
    transform 260ms cubic-bezier(0.22, 1, 0.36, 1);
}

.agent-onboard-pill--compact {
  min-height: 34px;
  padding: 5px 12px;
  gap: 7px;
  font-size: 13px;
}

@media (hover: hover) and (pointer: fine) {
  .agent-onboard-pill:hover {
    background: linear-gradient(180deg, #ffffff 0%, #f1f5f9 100%);
    border-color: rgb(37 99 235 / 0.38);
    transform: translateY(-1.5px);
    box-shadow:
      0 1px 0 rgb(255 255 255 / 0.95) inset,
      0 4px 12px rgb(37 99 235 / 0.1),
      0 10px 22px -6px rgb(15 23 42 / 0.12);
  }
}

.agent-onboard-pill:active {
  transform: translateY(0.5px) scale(0.975);
  box-shadow:
    0 1px 2px rgb(15 23 42 / 0.08),
    0 2px 6px rgb(15 23 42 / 0.04);
  transition-duration: 80ms;
}

.agent-onboard-pill[data-copied='1'] {
  background: linear-gradient(180deg, #ecfdf5 0%, #d1fae5 100%);
  border-color: rgb(16 185 129 / 0.55);
  color: #047857;
  box-shadow:
    0 1px 0 rgb(255 255 255 / 0.8) inset,
    0 0 0 3px rgb(16 185 129 / 0.12),
    0 4px 12px rgb(16 185 129 / 0.12);
  animation: agent-pill-pop 340ms cubic-bezier(0.34, 1.56, 0.64, 1);
}

.agent-onboard-pill:focus-visible {
  outline: 2px solid var(--ui-primary, #2563eb);
  outline-offset: 2px;
}

/* Dark theme (Obsidian Graphite + Studio Blue parity — unscoped html.dark avoids Vue SFC :global() compiler corruption) */
html.dark .agent-onboard-pill {
  border-color: rgb(255 255 255 / 0.14);
  background: linear-gradient(180deg, rgb(34 39 49 / 0.96) 0%, rgb(24 28 36 / 0.98) 100%);
  color: #f1f5f9;
  box-shadow:
    0 1px 0 rgb(255 255 255 / 0.08) inset,
    0 1px 2px rgb(0 0 0 / 0.32),
    0 6px 16px -4px rgb(0 0 0 / 0.36);
}

@media (hover: hover) and (pointer: fine) {
  html.dark .agent-onboard-pill:hover {
    border-color: rgb(96 165 250 / 0.48);
    background: linear-gradient(180deg, rgb(41 48 61 / 0.98) 0%, rgb(29 34 44 / 1) 100%);
    box-shadow:
      0 1px 0 rgb(255 255 255 / 0.12) inset,
      0 4px 16px rgb(59 130 246 / 0.18),
      0 10px 24px -6px rgb(0 0 0 / 0.52);
  }
}

html.dark .agent-onboard-pill:active {
  box-shadow:
    0 1px 2px rgb(0 0 0 / 0.42),
    0 2px 6px rgb(0 0 0 / 0.28);
}

html.dark .agent-onboard-pill[data-copied='1'] {
  background: linear-gradient(180deg, rgb(6 78 59 / 0.62) 0%, rgb(6 78 59 / 0.44) 100%);
  border-color: rgb(52 211 153 / 0.55);
  color: #6ee7b7;
  box-shadow:
    0 1px 0 rgb(110 231 183 / 0.15) inset,
    0 0 0 3px rgb(16 185 129 / 0.16),
    0 4px 14px rgb(16 185 129 / 0.2);
}

.agent-onboard-pill__check {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  flex-shrink: 0;
  animation: agent-check-pop 280ms cubic-bezier(0.34, 1.56, 0.64, 1);
}

.agent-onboard-pill__check svg {
  width: 15px;
  height: 15px;
  display: block;
}

.agent-onboard-pill__check path {
  stroke-dasharray: 20;
  stroke-dashoffset: 0;
  animation: agent-check-draw 260ms cubic-bezier(0.22, 1, 0.36, 1) forwards;
}

.agent-onboard-pill__label {
  display: inline-block;
  animation: agent-label-in 220ms cubic-bezier(0.22, 1, 0.36, 1);
}

.agent-onboard-pill__icons {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 18px;
  flex-shrink: 0;
}

.agent-onboard-pill__icon {
  width: 18px;
  height: 18px;
  display: block;
  transition:
    transform 300ms cubic-bezier(0.34, 1.56, 0.64, 1),
    opacity 180ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.agent-onboard-pill__icon--opencode {
  width: 14.5px;
  height: 18px;
}

.agent-onboard-pill--compact .agent-onboard-pill__icon {
  width: 16px;
  height: 16px;
}

.agent-onboard-pill--compact .agent-onboard-pill__icon--opencode {
  width: 13px;
  height: 16px;
}

@media (hover: hover) and (pointer: fine) {
  .agent-onboard-pill:hover .agent-onboard-pill__icon {
    transform: translateY(-2.5px) scale(1.06);
  }

  .agent-onboard-pill:hover .agent-onboard-pill__icon:nth-child(2) {
    transition-delay: 38ms;
  }

  .agent-onboard-pill:hover .agent-onboard-pill__icon:nth-child(3) {
    transition-delay: 76ms;
  }

  .agent-onboard-pill:hover .agent-onboard-pill__icon:nth-child(4) {
    transition-delay: 114ms;
  }
}

.agent-onboard-pill:active .agent-onboard-pill__icon {
  transform: translateY(1px) scale(0.92);
  transition-duration: 80ms;
  transition-delay: 0ms;
}

.agent-onboard-pill[data-copied='1'] .agent-onboard-pill__icon {
  opacity: 0.78;
  animation: agent-icon-celebrate 380ms cubic-bezier(0.34, 1.56, 0.64, 1);
}

.agent-onboard-pill[data-copied='1'] .agent-onboard-pill__icon:nth-child(2) {
  animation-delay: 35ms;
}

.agent-onboard-pill[data-copied='1'] .agent-onboard-pill__icon:nth-child(3) {
  animation-delay: 70ms;
}

.agent-onboard-pill[data-copied='1'] .agent-onboard-pill__icon:nth-child(4) {
  animation-delay: 105ms;
}

/* Floating Tooltip */
.agent-onboard-pill__tip {
  --agent-tip-x: -50%;
  --agent-tip-y: 4px;
  position: absolute;
  left: 50%;
  z-index: 30;
  width: max-content;
  max-width: min(280px, calc(100vw - 32px));
  padding: 6px 10px;
  border-radius: 8px;
  background: #0f172a;
  color: #f8fafc;
  border: 1px solid rgb(255 255 255 / 0.12);
  box-shadow: 0 8px 24px -6px rgb(15 23 42 / 0.32);
  font-size: 12px;
  font-weight: 500;
  line-height: 1.35;
  white-space: normal;
  text-align: center;
  pointer-events: none;
  opacity: 0;
  transform: translateX(var(--agent-tip-x)) translateY(var(--agent-tip-y));
  transition:
    opacity 160ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    transform 180ms cubic-bezier(0.22, 1, 0.36, 1);
}

html.dark .agent-onboard-pill__tip {
  background: #1e293b;
  color: #f8fafc;
  border-color: rgb(255 255 255 / 0.14);
}

.agent-onboard-pill--tip-start .agent-onboard-pill__tip {
  left: 0;
  right: auto;
  --agent-tip-x: 0;
  text-align: left;
}

.agent-onboard-pill--tip-end .agent-onboard-pill__tip {
  left: auto;
  right: 0;
  --agent-tip-x: 0;
  text-align: right;
}

.agent-onboard-pill--tip-top .agent-onboard-pill__tip {
  bottom: calc(100% + 8px);
  --agent-tip-y: 4px;
}

.agent-onboard-pill--tip-bottom .agent-onboard-pill__tip {
  top: calc(100% + 8px);
  --agent-tip-y: -4px;
}

.agent-onboard-pill:focus-visible .agent-onboard-pill__tip {
  opacity: 1;
  --agent-tip-y: 0;
}

@media (hover: hover) and (pointer: fine) {
  .agent-onboard-pill:hover .agent-onboard-pill__tip {
    opacity: 1;
    --agent-tip-y: 0;
  }
}

@keyframes agent-label-in {
  from {
    opacity: 0;
    transform: translateY(4px);
  }
  to {
    opacity: 1;
    transform: none;
  }
}

@keyframes agent-pill-pop {
  0% {
    transform: scale(0.97);
  }
  55% {
    transform: scale(1.02);
  }
  100% {
    transform: scale(1);
  }
}

@keyframes agent-check-pop {
  from {
    opacity: 0;
    transform: scale(0.5);
  }
  to {
    opacity: 1;
    transform: scale(1);
  }
}

@keyframes agent-check-draw {
  from {
    stroke-dashoffset: 20;
  }
  to {
    stroke-dashoffset: 0;
  }
}

@keyframes agent-icon-celebrate {
  0% {
    transform: translateY(0) scale(1);
  }
  45% {
    transform: translateY(-3px) scale(1.1);
  }
  100% {
    transform: translateY(0) scale(1);
  }
}

@media (prefers-reduced-motion: reduce) {
  .agent-onboard-pill,
  .agent-onboard-pill__icon,
  .agent-onboard-pill__tip,
  .agent-onboard-pill__label,
  .agent-onboard-pill__check,
  .agent-onboard-pill__check path {
    animation: none !important;
    transition: none !important;
  }

  .agent-onboard-pill:active,
  .agent-onboard-pill:active .agent-onboard-pill__icon {
    transform: none !important;
  }

  @media (hover: hover) and (pointer: fine) {
    .agent-onboard-pill:hover,
    .agent-onboard-pill:hover .agent-onboard-pill__icon {
      transform: none !important;
    }
  }
}
</style>
