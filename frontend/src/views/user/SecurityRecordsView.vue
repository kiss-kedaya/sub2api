<template>
  <AppLayout>
    <div class="mx-auto max-w-5xl space-y-5">
      <UserPageHeader
        flush
        :title="t('securityRecords.title')"
        :description="t('securityRecords.description')"
      >
        <template #actions>
          <UButton color="neutral" variant="outline" icon="i-lucide-refresh-cw" class="max-sm:min-h-11" :disabled="loading" @click="load">
            {{ t('common.refresh') }}
          </UButton>
        </template>
      </UserPageHeader>
      <UAlert v-if="error" role="alert" color="error" variant="subtle" icon="i-lucide-circle-alert" :description="error" />
      <section v-if="summary" class="space-y-3 rounded-lg bg-default p-5 shadow-xs ring ring-default dark:shadow-none">
        <h2 class="text-base font-semibold text-highlighted">
          {{ summary.restricted ? t('securityRecords.statusRestricted') : t('securityRecords.statusClear') }}
        </h2>
        <p v-if="summary.observe_only" class="text-sm text-muted">
          {{ t('securityRecords.observeOnlyNotice') }}
        </p>
        <div v-for="state in summary.states" :key="state.scope + state.subject_key" class="rounded-lg border border-default p-3 text-sm">
          <div class="flex flex-wrap justify-between gap-3">
            <span class="tabular-nums">{{ scopeLabel(state.scope) }} · {{ state.count }} / {{ summary.threshold }}</span>
            <span>{{ actionLabel(state.action) }}</span>
          </div>
          <p class="mt-2">{{ t('securityRecords.reason') }}: {{ reasonLabel(state.reason) }}</p>
          <p v-if="state.blocked_until || state.route_until" class="mt-1 tabular-nums text-muted">
            {{ t('securityRecords.expires') }}: {{ date(state.blocked_until || state.route_until) }}
          </p>
        </div>
      </section>
      <section class="overflow-hidden rounded-lg bg-default shadow-xs ring ring-default dark:shadow-none">
        <h2 class="border-b border-default px-5 py-4 text-base font-semibold text-highlighted">
          {{ t('securityRecords.historyTitle') }}
        </h2>
        <div class="overflow-x-auto">
          <table class="w-full text-left text-sm">
            <thead class="bg-muted text-muted">
              <tr>
                <th class="p-3 font-medium">{{ t('securityRecords.columns.time') }}</th>
                <th class="p-3 font-medium">{{ t('securityRecords.columns.reason') }}</th>
                <th class="p-3 font-medium">{{ t('securityRecords.columns.scope') }}</th>
                <th class="p-3 font-medium">{{ t('securityRecords.columns.strikes') }}</th>
                <th class="p-3 font-medium">{{ t('securityRecords.columns.request') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="event in events" :key="event.id" class="border-t border-default">
                <td class="p-3 whitespace-nowrap tabular-nums">{{ date(event.created_at) }}</td>
                <td class="p-3">{{ reasonLabel(event.reason) }}</td>
                <td class="p-3">{{ scopeLabel(event.scope) }}</td>
                <td class="p-3 tabular-nums">{{ event.count }}</td>
                <td class="p-3"><code class="wrap-anywhere text-xs">{{ event.request_id }}</code></td>
              </tr>
              <tr v-if="!events.length">
                <td colspan="5" class="p-8 text-center text-muted">{{ t('securityRecords.empty') }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="flex justify-end gap-2 border-t border-default px-5 py-3">
          <UButton color="neutral" variant="outline" class="min-h-11 sm:min-h-9" :disabled="loading || page <= 1" @click="page--; load()">
            {{ t('pagination.previous') }}
          </UButton>
          <span class="self-center px-1 text-sm tabular-nums text-muted">{{ page }}</span>
          <UButton color="neutral" variant="outline" class="min-h-11 sm:min-h-9" :disabled="loading || page * 20 >= total" @click="page++; load()">
            {{ t('pagination.next') }}
          </UButton>
        </div>
      </section>
    </div>
  </AppLayout>
</template>
<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import { myPenaltySummary, myPenaltyEvents, type PenaltySummary, type PenaltyEvent } from '@/api/securityPenalties'

const { t } = useI18n()
const summary = ref<PenaltySummary>()
const events = ref<PenaltyEvent[]>([])
const page = ref(1)
const total = ref(0)
const loading = ref(false)
const error = ref('')
let disposed = false

const date = (value?: string) => (value ? new Date(value).toLocaleString() : '—')
const scopeLabel = (scope: string) =>
  scope === 'user'
    ? t('securityRecords.scope.user')
    : scope === 'session'
      ? t('securityRecords.scope.session')
      : t('securityRecords.scope.anonymousSession')
const actionLabel = (action: string) =>
  action === 'block'
    ? t('securityRecords.action.block')
    : action === 'route'
      ? t('securityRecords.action.route')
      : t('securityRecords.action.record')
const reasonLabel = (reason: string) =>
  reason === 'prompt_audit_blocked'
    ? t('securityRecords.reasonType.promptAuditBlocked')
    : reason === 'content_policy_violation'
      ? t('securityRecords.reasonType.contentPolicyViolation')
      : reason || '—'

async function load() {
  if (loading.value) return
  loading.value = true
  error.value = ''
  try {
    const [state, records] = await Promise.all([myPenaltySummary(), myPenaltyEvents(page.value)])
    if (!disposed) {
      summary.value = state
      events.value = records.items
      total.value = records.total
    }
  } catch (cause) {
    if (!disposed) error.value = (cause as Error).message || t('securityRecords.loadFailed')
  } finally {
    if (!disposed) loading.value = false
  }
}

onMounted(load)
onUnmounted(() => { disposed = true })
</script>
