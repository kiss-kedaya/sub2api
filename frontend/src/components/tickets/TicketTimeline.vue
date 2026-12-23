<template>
  <div ref="scroller" class="ticket-timeline-scroll" tabindex="0" :aria-label="t('tickets.conversation')" @scroll="handleScroll">
    <div v-if="hasMore" class="timeline-older">
      <button type="button" class="ticket-text-button" :disabled="loadingOlder" @click="emit('older')">
        <Icon :name="loadingOlder ? 'refresh' : 'chevronUp'" size="sm" :class="{ 'animate-spin': loadingOlder }" />{{ t('tickets.older') }}
      </button>
    </div>
    <ol class="ticket-timeline" role="log" aria-live="polite" :aria-label="t('tickets.conversation')">
      <li v-for="message in visibleMessages" :key="message.id" class="timeline-entry" :class="message.kind === 'event' ? 'timeline-event' : isSelf(message) ? 'timeline-self' : 'timeline-other'" :data-message-id="message.id" :data-author-role="message.author_role">
        <template v-if="message.kind === 'event'">
          <span class="timeline-event-label">{{ eventText(message) }}</span>
          <time :datetime="message.created_at" :title="fullTime(message.created_at)">{{ fullTime(message.created_at) }}</time>
        </template>
        <template v-else>
          <div class="timeline-marker" aria-hidden="true"><Icon :name="message.author_role === 'admin' ? 'shield' : 'user'" size="sm" /></div>
          <article class="timeline-message rounded-xl">
            <div class="timeline-author">
              <span class="timeline-author-badge" aria-hidden="true"><Icon :name="message.author_role === 'admin' ? 'shield' : 'user'" size="xs" /></span>
              <strong>{{ author(message) }}</strong>
              <span>{{ t(message.author_role === 'admin' ? 'tickets.admin' : 'tickets.user') }}</span>
              <button
                v-if="canRecall && admin && message.kind === 'reply' && message.author_role === 'admin'"
                type="button"
                class="timeline-recall-btn"
                :data-testid="`ticket-recall-btn-${message.id}`"
                @click="emit('recall', message)"
              >
                <Icon name="trash" size="xs" />
                <span>{{ t('tickets.recall') }}</span>
              </button>
            </div>
            <!-- eslint-disable-next-line vue/no-v-html -- sanitized via renderTicketMarkdown (escaped HTML + DOMPurify) -->
            <div v-if="showMessageText(message)" class="ticket-markdown" v-html="formatMessageContent(message.content)" />
            <div v-if="message.attachments?.length" class="timeline-attachments">
              <TicketMessageImage
                v-for="attachment in message.attachments"
                :key="attachment.id"
                :ticket-id="message.ticket_id"
                :attachment="attachment"
                :admin="admin"
                @preview="openLightbox"
                @loaded="onAttachmentLoaded"
              />
            </div>
            <time :datetime="message.created_at" :title="fullTime(message.created_at)">{{ fullTime(message.created_at) }}</time>
          </article>
        </template>
      </li>
    </ol>
    <TicketImageLightbox :item="lightbox" @close="closeLightbox" />
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import TicketImageLightbox from '@/components/tickets/TicketImageLightbox.vue'
import TicketMessageImage from '@/components/tickets/TicketMessageImage.vue'
import { renderTicketMarkdown } from '@/utils/ticketMarkdown'
import type { TicketAttachment, TicketMessage } from '@/api/tickets'

const props = withDefaults(defineProps<{ messages: TicketMessage[]; admin: boolean; hasMore: boolean; loadingOlder: boolean; canRecall?: boolean }>(), {
  canRecall: false
})
const emit = defineEmits<{ older: []; bottom: [value: boolean]; recall: [message: TicketMessage] }>()
const { t, locale } = useI18n()
const scroller = ref<HTMLElement | null>(null)
const pinnedToBottom = ref(true)
const lightbox = ref<{ url: string; attachment: TicketAttachment } | null>(null)
const visibleMessages = computed(() => props.messages.filter(message => {
  if (message.kind !== 'event') return true
  if (message.event_type === 'assignment_changed' || message.event_type === 'priority_changed') return false
  if (message.event_type === 'status_changed') return message.event_data?.from === 'closed' || message.event_data?.to === 'closed'
  return true
}))
const showMessageText = (message: TicketMessage) => {
  if (!message.content) return false
  if (message.attachments?.length && message.event_data?.image_only) return false
  return true
}
const formatMessageContent = (content: string) => renderTicketMarkdown(content)
const isSelf = (message: TicketMessage) => message.author_role === (props.admin ? 'admin' : 'user')
const author = (message: TicketMessage) => {
  if (!props.admin && message.author_role === 'admin') return t('tickets.team')
  return message.author_name || t(isSelf(message) ? 'tickets.you' : 'tickets.user')
}
const eventText = (message: TicketMessage) => {
  if (message.event_type === 'status_changed') {
    return t(message.event_data?.to === 'closed' ? 'tickets.closed' : 'tickets.reopened')
  }
  return message.content
}
const fullTime = (value: string) => {
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return '—'
  return new Intl.DateTimeFormat(locale.value === 'zh' ? 'zh-CN' : 'en-GB', {
    month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false
  }).format(d)
}

function openLightbox(payload: { url: string; attachment: TicketAttachment }) {
  lightbox.value = payload
}
function closeLightbox() {
  lightbox.value = null
}
watch(visibleMessages, (messages) => {
  const openID = lightbox.value?.attachment.id
  if (!openID) return
  const stillPresent = messages.some((message) => message.attachments?.some((att) => att.id === openID))
  if (!stillPresent) closeLightbox()
})

function handleScroll() {
  const el = scroller.value
  if (!el) return
  const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 64
  pinnedToBottom.value = nearBottom
  emit('bottom', nearBottom)
}
function onAttachmentLoaded() {
  if (pinnedToBottom.value) {
    void scrollToBottom(false)
  }
}
async function scrollToBottom(smooth = false) {
  await nextTick()
  const el = scroller.value
  if (!el) return
  pinnedToBottom.value = true
  const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  el.scrollTo({ top: el.scrollHeight, behavior: smooth && !reduced ? 'smooth' : 'instant' })
  handleScroll()
}
function capturePosition() {
  const el = scroller.value
  return el ? { height: el.scrollHeight, top: el.scrollTop } : null
}
async function restorePosition(position: ReturnType<typeof capturePosition>) {
  await nextTick()
  const el = scroller.value
  if (el && position) el.scrollTop = position.top + el.scrollHeight - position.height
}
defineExpose({ scrollToBottom, capturePosition, restorePosition })
</script>

<style scoped>
.ticket-timeline-scroll { position: relative; min-height: 140px; flex: 1; overflow: auto; overscroll-behavior: contain; padding: 14px 20px 24px; scrollbar-gutter: stable; }
.timeline-older { position: relative; z-index: 1; text-align: center; margin: 0 0 14px; }
.ticket-timeline { position: relative; display: flex; flex-direction: column; gap: 16px; margin: 0; padding: 0; list-style: none; }
.timeline-entry { position: relative; display: flex; align-items: flex-start; gap: 10px; animation: ticket-entry-in 180ms var(--motion-out, cubic-bezier(0.23, 1, 0.32, 1)); }
.timeline-other { justify-content: flex-start; }
.timeline-self { flex-direction: row-reverse; justify-content: flex-start; }
.timeline-marker { flex-shrink: 0; display: grid; place-items: center; width: 28px; height: 28px; border: 1px solid var(--signal-line); border-radius: 50%; background: var(--signal-surface); color: var(--signal-muted); margin-top: 4px; }
.timeline-self .timeline-marker { color: var(--signal-accent); border-color: color-mix(in srgb, var(--signal-accent) 45%, var(--signal-line)); background: var(--signal-accent-soft); }
.timeline-message { flex: 0 1 auto; min-width: 0; max-width: min(82%, 720px); padding: 14px 16px; border: 1px solid var(--signal-line); background: var(--signal-surface); box-shadow: 0 1px 2px #00000008; }
.timeline-self .timeline-message { background: var(--signal-accent-soft); border-color: color-mix(in srgb, var(--signal-accent) 24%, var(--signal-line)); }
.timeline-author { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; margin-bottom: 8px; overflow-wrap: anywhere; }
.timeline-author-badge { display: none; align-items: center; justify-content: center; width: 18px; height: 18px; border-radius: 50%; border: 1px solid var(--signal-line); background: var(--signal-bg); color: var(--signal-muted); flex-shrink: 0; }
.timeline-self .timeline-author-badge { color: var(--signal-accent); border-color: color-mix(in srgb, var(--signal-accent) 40%, var(--signal-line)); }
.timeline-author strong { font-size: 12px; font-weight: 600; color: var(--signal-text); }
.timeline-author span:not(.timeline-author-badge) { font-size: 11px; color: var(--signal-muted); }
.timeline-recall-btn { margin-left: auto; display: inline-flex; align-items: center; gap: 4px; border: 0; background: transparent; padding: 2px 6px; border-radius: 6px; color: var(--signal-muted); font-size: 11px; line-height: 1.4; cursor: pointer; transition: color 140ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)), background-color 140ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)); }
.timeline-recall-btn:focus-visible,
.timeline-recall-btn:active { color: var(--color-error, #dc2626); background: color-mix(in srgb, var(--color-error, #dc2626) 10%, transparent); outline: none; }
@media (hover: hover) and (pointer: fine) {
  .timeline-recall-btn:hover { color: var(--color-error, #dc2626); background: color-mix(in srgb, var(--color-error, #dc2626) 10%, transparent); }
}
.timeline-attachments { display: flex; flex-wrap: wrap; gap: 8px; margin: 10px 0 8px; }
.timeline-entry time { display: block; margin-top: 8px; color: var(--signal-muted); font-size: 11px; font-variant-numeric: tabular-nums; line-height: 1.5; }
.timeline-self .timeline-message time { text-align: right; }
.timeline-event { display: flex; align-items: center; flex-direction: column; align-self: center; gap: 3px; text-align: center; max-width: 92%; }
.timeline-event-label { padding: 4px 12px; border-radius: 999px; border: 1px solid var(--signal-line); background: var(--signal-surface); color: var(--signal-muted); font-size: 11px; overflow-wrap: anywhere; }
.timeline-event time { margin-top: 2px; padding-inline: 8px; }
@keyframes ticket-entry-in { from { opacity: 0; transform: translateY(5px); } to { opacity: 1; transform: translateY(0); } }
@keyframes ticket-entry-fade { from { opacity: 0; } to { opacity: 1; } }
@media (prefers-reduced-motion: reduce) { .timeline-entry { animation: ticket-entry-fade 120ms ease; } }
@media (max-width: 768px) {
  .ticket-timeline-scroll { padding: 12px 12px 20px; scrollbar-gutter: auto; }
  .timeline-participants { display: none; }
  .timeline-marker { display: none; }
  .timeline-author-badge { display: inline-flex; }
  .timeline-entry { gap: 0; }
  .timeline-message { max-width: 94%; padding: 12px 14px; }
  .timeline-other .timeline-message { border-top-left-radius: 6px; }
  .timeline-self .timeline-message { border-top-right-radius: 6px; }
  .ticket-timeline { gap: 14px; margin-top: 0; }
}
</style>
