<!-- Adapted from ranxi2001/sub2api @ 9620d315, licensed under LGPL-3.0-or-later. -->
<template>
  <div class="flex w-full flex-wrap items-end gap-3 lg:w-auto">
    <div ref="userRoot" class="relative w-full sm:w-60">
      <label for="traffic-user-filter" class="input-label">{{ t('admin.usage.userFilter') }}</label>
      <UInput
        id="traffic-user-filter"
        v-model="userKeyword"
        type="search"
        name="traffic-filter-user"
        autocomplete="off"
        autocorrect="off"
        autocapitalize="off"
        spellcheck="false"
        data-lpignore="true"
        data-1p-ignore="true"
        data-bwignore="true"
        data-form-type="other"
        icon="i-lucide-user"
        :ui="searchInputUi(Boolean(modelValue.user_id || userKeyword))"
        class="w-full"
        :placeholder="t('admin.usage.searchUserPlaceholder')"
        @update:model-value="scheduleUsers"
        @focus="userOpen = true"
        @keydown.esc="dismissUserDropdown"
      >
        <template v-if="modelValue.user_id || userKeyword" #trailing>
          <button
            type="button"
            :class="CLEAR_BUTTON_CLASS"
            :aria-label="t('common.clear')"
            :title="t('common.clear')"
            data-testid="traffic-filter-clear-user"
            @mousedown.prevent
            @click="clearUser"
          >
            <UIcon name="i-lucide-x" class="size-3.5" aria-hidden="true" />
          </button>
        </template>
      </UInput>
      <div v-if="userOpen && userResults.length" role="listbox" :class="DROPDOWN_PANEL_CLASS">
        <button
          v-for="user in userResults"
          :key="user.id"
          type="button"
          role="option"
          :aria-selected="modelValue.user_id === user.id"
          :class="dropdownOptionClass(modelValue.user_id === user.id)"
          @click="selectUser(user)"
        >
          <span class="min-w-0 truncate" :title="user.email">{{ user.email }}</span>
          <span
            class="ml-auto shrink-0 font-mono text-xs tabular-nums"
            :class="modelValue.user_id === user.id ? 'text-primary/80' : 'text-dimmed'"
          >#{{ user.id }}</span>
          <UIcon v-if="modelValue.user_id === user.id" name="i-lucide-check" class="size-3.5 shrink-0 text-primary" aria-hidden="true" />
        </button>
      </div>
      <p v-if="userError" role="alert" class="mt-1 text-xs text-red-600 dark:text-red-400">{{ t('traffic.identityFailed') }}</p>
    </div>
    <div ref="keyRoot" class="relative w-full sm:w-60">
      <label for="traffic-key-filter" class="input-label">{{ t('usage.apiKeyFilter') }}</label>
      <UInput
        id="traffic-key-filter"
        v-model="keyKeyword"
        type="search"
        name="traffic-filter-apikey"
        autocomplete="off"
        autocorrect="off"
        autocapitalize="off"
        spellcheck="false"
        data-lpignore="true"
        data-1p-ignore="true"
        data-bwignore="true"
        data-form-type="other"
        icon="i-lucide-key-round"
        :ui="searchInputUi(Boolean(modelValue.api_key_id || keyKeyword))"
        class="w-full"
        :placeholder="t('admin.usage.searchApiKeyPlaceholder')"
        @update:model-value="scheduleKeys"
        @focus="openKeys"
        @keydown.esc="dismissKeyDropdown"
      >
        <template v-if="modelValue.api_key_id || keyKeyword" #trailing>
          <button
            type="button"
            :class="CLEAR_BUTTON_CLASS"
            :aria-label="t('common.clear')"
            :title="t('common.clear')"
            data-testid="traffic-filter-clear-key"
            @mousedown.prevent
            @click="clearKey"
          >
            <UIcon name="i-lucide-x" class="size-3.5" aria-hidden="true" />
          </button>
        </template>
      </UInput>
      <div v-if="keyOpen && keyResults.length" role="listbox" :class="DROPDOWN_PANEL_CLASS">
        <button
          v-for="key in keyResults"
          :key="key.id"
          type="button"
          role="option"
          :aria-selected="modelValue.api_key_id === key.id"
          :class="dropdownOptionClass(modelValue.api_key_id === key.id)"
          @click="selectKey(key)"
        >
          <span class="min-w-0 truncate" :title="key.name || `#${key.id}`">{{ key.name || `#${key.id}` }}</span>
          <span v-if="key.deleted" class="shrink-0 text-xs text-dimmed">({{ t('traffic.deletedKey') }})</span>
          <span
            class="ml-auto shrink-0 font-mono text-xs tabular-nums"
            :class="modelValue.api_key_id === key.id ? 'text-primary/80' : 'text-dimmed'"
          >#{{ key.id }}</span>
          <UIcon v-if="modelValue.api_key_id === key.id" name="i-lucide-check" class="size-3.5 shrink-0 text-primary" aria-hidden="true" />
        </button>
      </div>
      <p v-if="keyError" role="alert" class="mt-1 text-xs text-red-600 dark:text-red-400">{{ t('traffic.keysFailed') }}</p>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { SimpleUser } from '@/api/admin/usage'
import type { TrafficKeyOption } from '@/api/traffic'
import trafficZh from '@/i18n/locales/zh/traffic'
import trafficEn from '@/i18n/locales/en/traffic'

type Filters = { user_id?: number; api_key_id?: number | null }
const props = defineProps<{
  modelValue: Filters
  apiKeySearch: (userId: number | undefined, query: string) => Promise<TrafficKeyOption[]>
}>()
const emit = defineEmits<{ 'update:modelValue': [value: Filters]; change: [] }>()
const { t } = useI18n({ useScope: 'local', messages: { zh: { traffic: trafficZh }, en: { traffic: trafficEn } } })
const userKeyword = ref(''), keyKeyword = ref('')
const userResults = ref<SimpleUser[]>([]), keyResults = ref<TrafficKeyOption[]>([])
const userRoot = ref<HTMLElement | null>(null), keyRoot = ref<HTMLElement | null>(null)
const userOpen = ref(false), keyOpen = ref(false), userError = ref(false), keyError = ref(false)
let userTimer: ReturnType<typeof setTimeout> | undefined, keyTimer: ReturnType<typeof setTimeout> | undefined
let userSequence = 0, keySequence = 0, alive = true

const FILTER_INPUT_BASE =
  'h-10 rounded-xl focus:outline-none focus-visible:outline-3 focus-visible:outline-offset-0 focus-visible:outline-primary/20 focus-visible:ring-primary'
const searchInputUi = (hasClear: boolean) => ({
  base: hasClear ? `${FILTER_INPUT_BASE} pe-10` : FILTER_INPUT_BASE,
  trailing: 'pe-2'
})
const CLEAR_BUTTON_CLASS =
  'inline-flex size-6 max-sm:min-h-11 max-sm:min-w-11 items-center justify-center rounded-md text-dimmed transition-colors duration-150 [@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated [@media(hover:hover)_and_(pointer:fine)]:hover:text-highlighted active:scale-95 focus-visible:outline-2 focus-visible:outline-primary'
const DROPDOWN_PANEL_CLASS =
  'absolute inset-x-0 top-full z-50 mt-1.5 max-h-60 overflow-y-auto overscroll-contain rounded-xl border border-default bg-default p-1 shadow-(--app-shadow-popover) ring-1 ring-black/[0.04] dark:border-accented/80 dark:ring-white/[0.06]'
const dropdownOptionClass = (selected: boolean) => [
  'flex min-h-9 w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-sm transition-colors duration-150 focus:outline-none focus-visible:bg-elevated focus-visible:text-highlighted',
  selected
    ? 'bg-primary/10 font-medium text-primary dark:bg-primary/15'
    : 'text-default [@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated/80 [@media(hover:hover)_and_(pointer:fine)]:hover:text-highlighted'
]

function update(value: Filters) {
  emit('update:modelValue', value)
  emit('change')
}
function scheduleUsers() {
  clearTimeout(userTimer)
  const sequence = ++userSequence, query = userKeyword.value.trim()
  userResults.value = []; userError.value = false
  if (!query) return
  userTimer = setTimeout(async () => {
    try {
      const result = await adminAPI.usage.searchUsers(query)
      if (alive && sequence === userSequence) { userResults.value = result; userOpen.value = true }
    } catch { if (alive && sequence === userSequence) userError.value = true }
  }, 300)
}
async function lookupKeys(query: string, userId = props.modelValue.user_id) {
  const sequence = ++keySequence
  keyResults.value = []; keyError.value = false
  try {
    const result = await props.apiKeySearch(userId, query)
    if (alive && sequence === keySequence && props.modelValue.user_id === userId) keyResults.value = result
  } catch { if (alive && sequence === keySequence) keyError.value = true }
}
function scheduleKeys() {
  clearTimeout(keyTimer); keySequence++
  const query = keyKeyword.value.trim()
  keyResults.value = []
  keyTimer = setTimeout(() => { keyOpen.value = true; void lookupKeys(query) }, 300)
}
function dismissUserDropdown() { clearTimeout(userTimer); userSequence++; userOpen.value = false }
function dismissKeyDropdown() { clearTimeout(keyTimer); keySequence++; keyOpen.value = false }
function openKeys() { keyOpen.value = true; void lookupKeys(props.modelValue.api_key_id ? '' : keyKeyword.value.trim()) }
function selectUser(user: SimpleUser) {
  clearTimeout(userTimer); userSequence++; clearTimeout(keyTimer); keySequence++
  userKeyword.value = user.email; userOpen.value = false; userResults.value = []
  keyKeyword.value = ''; keyResults.value = []
  update({ user_id: user.id, api_key_id: null })
  // The parent model update is synchronous, but this child's props are patched
  // on the next render. Carry the chosen identity into the immediate lookup.
  void lookupKeys('', user.id)
}
function clearUser() {
  const hadSelectedUser = props.modelValue.user_id != null
  clearTimeout(userTimer); userSequence++
  userKeyword.value = ''; userResults.value = []; userOpen.value = false
  if (hadSelectedUser) {
    clearTimeout(keyTimer); keySequence++
    keyKeyword.value = ''; keyResults.value = []; keyOpen.value = false
    update({ api_key_id: null })
  }
}
function selectKey(key: TrafficKeyOption) { keyKeyword.value = key.name; keyOpen.value = false; update({ ...props.modelValue, api_key_id: key.id }) }
function clearKey() {
  const hadSelectedKey = props.modelValue.api_key_id != null
  clearTimeout(keyTimer); keySequence++
  keyKeyword.value = ''; keyResults.value = []; keyOpen.value = false
  if (hadSelectedKey) {
    update({ ...props.modelValue, api_key_id: null })
  }
}
function outside(event: MouseEvent) {
  if (!userRoot.value?.contains(event.target as Node)) userOpen.value = false
  if (!keyRoot.value?.contains(event.target as Node)) keyOpen.value = false
}
onMounted(() => document.addEventListener('click', outside))
onUnmounted(() => { alive = false; userSequence++; keySequence++; clearTimeout(userTimer); clearTimeout(keyTimer); document.removeEventListener('click', outside) })
</script>
