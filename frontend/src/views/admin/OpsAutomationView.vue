<template>
  <AppLayout>
    <div class="mx-auto w-full max-w-[1440px] min-w-0 space-y-5">
      <AdminPageHeader :title="t('opsAutomation.title')" :description="t('opsAutomation.description')">
        <template #actions><UButton icon="i-kubai-rotate-cw" color="neutral" variant="outline" :disabled="busy" :label="t('opsAutomation.refresh')" @click="load()" /></template>
      </AdminPageHeader>
      <UAlert v-if="error" role="alert" color="warning" variant="subtle" icon="i-kubai-triangle-alert" :title="error" />
      <UAlert v-if="notice" role="status" color="success" variant="subtle" :title="notice" />
      <UAlert v-if="draft?.ramp_suspended" role="alert" color="warning" variant="subtle" :title="t('opsAutomation.rampSuspended')" />
      <form v-if="draft" class="space-y-4" @submit.prevent="save">
        <UPageCard variant="outline" :ui="{ root: 'min-w-0 overflow-hidden', container: 'min-w-0', wrapper: 'min-w-0 w-full items-stretch', body: 'w-full min-w-0' }">
          <template #title>
            <span class="inline-flex items-center gap-1.5">
              <span>{{ t('opsAutomation.oauth') }}</span>
              <HelpTooltip :content="t('opsAutomation.oauthHint')" width-class="w-72" />
            </span>
          </template>
          <UTable :data="draft.oauth" :columns="oauthColumns" :ui="{ root: 'max-w-full overflow-x-auto', base: 'min-w-[760px]' }">
            <template #enabled-cell="{ row }"><USwitch v-model="row.original.enabled" :aria-label="`${row.original.platform} ${t('opsAutomation.enabled')}`" /></template>
            <template #concurrency-cell="{ row }"><UInput v-model.number="row.original.concurrency" type="number" min="1" max="10000" class="w-24" :aria-label="t('opsAutomation.concurrency')" /></template>
            <template #priority-cell="{ row }"><UInput v-model.number="row.original.priority" type="number" min="0" max="10000" class="w-24" :aria-label="t('opsAutomation.priority')" /></template>
            <template #load_factor-cell="{ row }"><UInput v-model.number="row.original.load_factor" type="number" min="1" max="10000" class="w-24" :aria-label="t('opsAutomation.loadFactor')" /></template>
            <template #groups-cell="{ row }"><div class="min-w-64"><GroupSelector v-model="row.original.group_ids" :groups="groupOptions.filter(g => g.platform === row.original.platform)" :searchable="true" /></div></template>
          </UTable>
        </UPageCard>
        <UPageCard variant="outline" :ui="{ container: 'gap-y-0' }">
          <SettingRow :label="t('opsAutomation.ramp')" :hint="t('opsAutomation.rampHint')" :on="draft.ramp.enabled">
            <template #control><USwitch v-model="draft.ramp.enabled" :aria-label="t('opsAutomation.ramp')" /></template>
            <template #fields>
              <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
                <UFormField :label="t('opsAutomation.groups')" class="sm:col-span-2"><GroupSelector v-model="draft.ramp.group_ids" :groups="groupOptions" :searchable="true" /></UFormField>
                <UFormField :label="t('opsAutomation.successes')"><UInput v-model.number="draft.ramp.successes_per_step" class="w-full" type="number" min="1" max="100000" /></UFormField>
                <UFormField :label="t('opsAutomation.step')"><UInput v-model.number="draft.ramp.step" class="w-full" type="number" min="1" max="1000" /></UFormField>
                <UFormField :label="t('opsAutomation.maximum')"><UInput v-model.number="draft.ramp.maximum" class="w-full" type="number" min="1" max="10000" /></UFormField>
              </div>
              <UCollapsible class="mt-3">
                <UButton type="button" color="neutral" variant="link" trailing-icon="i-kubai-chevron-down" :label="t('opsAutomation.advanced')" />
                <template #content><UFormField :label="t('opsAutomation.cooldown')" class="mt-3"><UInput v-model.number="draft.ramp.cooldown_seconds" type="number" min="1" max="86400" class="w-36" /></UFormField></template>
              </UCollapsible>
            </template>
          </SettingRow>
          <SettingRow :label="t('opsAutomation.ranking')" :hint="t('opsAutomation.rankingHint')" :on="draft.ranking.enabled">
            <template #control><USwitch v-model="draft.ranking.enabled" :aria-label="t('opsAutomation.ranking')" /></template>
            <template #fields>
              <div class="grid gap-4 sm:grid-cols-3">
                <UFormField :label="t('opsAutomation.groups')" class="sm:col-span-2"><GroupSelector v-model="draft.ranking.group_ids" :groups="groupOptions" :searchable="true" /></UFormField>
                <UFormField :label="t('opsAutomation.mode')"><USelect v-model="draft.ranking.mode" :items="['experience', 'balanced', 'cost', 'custom'].map(value => ({ value, label: t('opsAutomation.' + value) }))" class="w-full" /></UFormField>
                <UFormField :label="t('opsAutomation.window')"><UInput v-model.number="draft.ranking.window_minutes" class="w-full" type="number" min="5" max="1440" /></UFormField>
              </div>
              <UCollapsible class="mt-3">
                <UButton type="button" color="neutral" variant="link" trailing-icon="i-kubai-chevron-down" :label="t('opsAutomation.advanced')" />
                <template #content>
                  <div class="mt-3 grid gap-4 sm:grid-cols-4">
                    <UFormField :label="t('opsAutomation.samples')"><UInput v-model.number="draft.ranking.minimum_samples" class="w-full" type="number" min="1" max="100000" /></UFormField>
                    <UFormField v-for="key in ['quality_weight', 'latency_weight', 'cost_weight'] as const" :key="key" :label="t('opsAutomation.' + key)"><UInput v-model.number="draft.ranking[key]" class="w-full" type="number" min="0" max="100" :disabled="draft.ranking.mode !== 'custom'" /></UFormField>
                  </div>
                </template>
              </UCollapsible>
            </template>
          </SettingRow>
          <SettingRow :label="t('opsAutomation.fallback')" :hint="t('opsAutomation.fallbackHint')" :on="draft.oauth_fallback.enabled">
            <template #control><USwitch v-model="draft.oauth_fallback.enabled" :aria-label="t('opsAutomation.fallback')" /></template>
            <template #fields>
              <div class="grid gap-4 sm:grid-cols-4">
                <UFormField :label="t('opsAutomation.groups')" class="sm:col-span-2"><GroupSelector v-model="draft.oauth_fallback.group_ids" :groups="groupOptions" :searchable="true" /></UFormField>
                <UFormField :label="t('opsAutomation.minimumQuality')"><UInput v-model.number="draft.oauth_fallback.minimum_quality" class="w-full" type="number" min="0" max="1" step="0.01" /></UFormField>
                <UFormField :label="t('opsAutomation.minimumQuota')"><UInput v-model.number="draft.oauth_fallback.minimum_quota_percent" class="w-full" type="number" min="0" max="100" /></UFormField>
                <UFormField :label="t('opsAutomation.maximumLoad')"><UInput v-model.number="draft.oauth_fallback.maximum_load_percent" class="w-full" type="number" min="0" max="100" /></UFormField>
              </div>
            </template>
          </SettingRow>
          <SettingRow :label="t('opsAutomation.admission')" :hint="t('opsAutomation.admissionHint')" :on="draft.admission.enabled">
            <template #control><USwitch v-model="draft.admission.enabled" :aria-label="t('opsAutomation.admission')" /></template>
            <template #fields>
              <div class="grid gap-4 sm:grid-cols-2">
                <UFormField :label="t('opsAutomation.admissionPlatforms')"><UInput :model-value="draft.admission.platforms.join(', ')" class="w-full" placeholder="openai, anthropic" @update:model-value="draft.admission.platforms = String($event).split(',').map(p => p.trim()).filter(Boolean)" /></UFormField>
                <UFormField :label="t('opsAutomation.admissionModel')"><UInput v-model.trim="draft.admission.model" class="w-full" maxlength="200" /></UFormField>
              </div>
            </template>
          </SettingRow>
        </UPageCard>
        <div class="flex justify-end"><UButton type="submit" :disabled="busy" :loading="busy" :label="t('opsAutomation.save')" /></div>
      </form>
      <USkeleton v-else-if="showInitialSkeleton && !error" class="h-48 w-full" />
    </div>
  </AppLayout>
</template>
<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { TableColumn } from '@nuxt/ui'
import AppLayout from '@/components/layout/AppLayout.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import GroupSelector from '@/components/common/GroupSelector.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import SettingRow from '@/components/common/SettingRow.vue'
import * as groupsApi from '@/api/admin/groups'
import type { AdminGroup } from '@/types'
import * as api from '@/api/admin/opsAutomation'
import { extractApiErrorMessage } from '@/utils/apiError'
import { opsAutomationMessages } from '@/components/admin/operations/opsAutomationMessages'
import { getViewCache, getViewCacheGeneration, invalidateViewCache, isViewCacheGenerationCurrent, setViewCache } from '@/utils/viewCache'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
const { t } = useI18n({ useScope: 'local', messages: opsAutomationMessages })
interface OpsAutomationCache {
  config: api.OpsAutomationConfig | null
  groups?: AdminGroup[]
}
const OPS_AUTOMATION_CACHE_KEY = 'admin:ops-automation:init'
const cloneValue = <T>(value: T): T => JSON.parse(JSON.stringify(value)) as T
const cachedAutomation = getViewCache<OpsAutomationCache>(OPS_AUTOMATION_CACHE_KEY)
const oauthColumns = computed<TableColumn<api.OAuthDefaults>[]>(() => [
  { id: 'enabled', header: t('opsAutomation.enabled') }, { accessorKey: 'platform', header: t('opsAutomation.platform') },
  { id: 'concurrency', header: t('opsAutomation.concurrency') }, { id: 'priority', header: t('opsAutomation.priority') },
  { id: 'load_factor', header: t('opsAutomation.loadFactor') }, { id: 'groups', header: t('opsAutomation.groups') },
])
const serverConfigSnapshot = ref<api.OpsAutomationConfig | null>(cachedAutomation?.config ? cloneValue(cachedAutomation.config) : null)
const loadedDraftBaseline = ref<string | null>(cachedAutomation?.config ? JSON.stringify(cachedAutomation.config) : null)
const draft = ref<api.OpsAutomationConfig | null>(cachedAutomation?.config ? cloneValue(cachedAutomation.config) : null)
const loading = ref(!draft.value), busy = ref(false), error = ref(''), notice = ref('')
const showInitialSkeleton = useDelayedLoading(loading, { delayMs: 180, hasData: () => Boolean(draft.value) })
let alive = true, sequence = 0
const groupOptions = ref<AdminGroup[]>(cachedAutomation?.groups ?? [])
const hasUnsavedDraftEdits = (): boolean => (
  draft.value !== null &&
  loadedDraftBaseline.value !== null &&
  JSON.stringify(draft.value) !== loadedDraftBaseline.value
)
function persistAutomationCache(cacheGen: number, configOverride?: api.OpsAutomationConfig | null) {
  if (!isViewCacheGenerationCurrent(cacheGen)) return
  const configSnapshot = configOverride !== undefined ? configOverride : serverConfigSnapshot.value
  if (!configSnapshot) return
  setViewCache<OpsAutomationCache>(OPS_AUTOMATION_CACHE_KEY, {
    config: cloneValue(configSnapshot),
    groups: groupOptions.value,
  }, { generation: cacheGen })
}
async function loadGroups() { const cacheGen = getViewCacheGeneration(); try { const value = await groupsApi.getAll(); if (alive && isViewCacheGenerationCurrent(cacheGen)) { groupOptions.value = value; persistAutomationCache(cacheGen) } } catch (e) { if (alive && isViewCacheGenerationCurrent(cacheGen)) error.value = message(e) } }
const message = (e: unknown) => extractApiErrorMessage(e, t('opsAutomation.failedMessage'))
async function load(silent = false) {
  const current = ++sequence
  const cacheGen = getViewCacheGeneration()
  if (!silent && !draft.value) loading.value = true
  try {
    const config = await api.getAutomation()
    if (!alive || current !== sequence || !isViewCacheGenerationCurrent(cacheGen)) return
    error.value = ''
    const freshConfig = cloneValue(config)
    const shouldApplyDraft = !silent || !hasUnsavedDraftEdits()
    serverConfigSnapshot.value = cloneValue(freshConfig)
    loadedDraftBaseline.value = JSON.stringify(freshConfig)
    if (shouldApplyDraft) draft.value = freshConfig
    persistAutomationCache(cacheGen, serverConfigSnapshot.value)
  } catch (e) {
    if (!alive || current !== sequence || !isViewCacheGenerationCurrent(cacheGen)) return
    if (!silent || !draft.value) error.value = message(e)
  } finally {
    if (alive && current === sequence) loading.value = false
  }
}
async function action(fn: () => Promise<unknown>) { if (busy.value) return; busy.value = true; error.value = notice.value = ''; try { await fn(); invalidateViewCache('admin:ops-automation'); if (alive) { notice.value = t('opsAutomation.saved'); await load() } } catch (e) { if (alive) error.value = message(e) } finally { if (alive) busy.value = false } }
async function save() { if (draft.value) await action(() => api.saveAutomation(draft.value!)) }
onMounted(() => { void load(Boolean(draft.value)); void loadGroups() })
onBeforeUnmount(() => { alive = false; sequence++ })
</script>
