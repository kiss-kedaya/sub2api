<template>
  <BaseDialog
    :show="show"
    width="wide"
    :title="account ? t('subsiteAdmin.selfOperated.accounts.modelsModalTitle', { name: account.name }) : ''"
    @close="emit('close')"
  >
    <div v-if="account" class="space-y-4">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <SearchInput
          v-model="searchQuery"
          class="min-w-0 flex-1"
          :placeholder="t('subsiteAdmin.selfOperated.accounts.modelsSearchPlaceholder')"
          data-testid="subsite-account-models-search"
        />
        <UBadge color="neutral" variant="subtle" size="sm" class="tabular-nums">
          {{ t('subsiteAdmin.selfOperated.accounts.modelsCountLabel', { count: filteredModels.length }) }}
        </UBadge>
      </div>

      <div v-if="loading" class="flex justify-center py-8">
        <LoadingSpinner />
      </div>
      <div
        v-else-if="filteredModels.length === 0"
        class="rounded-xl border border-dashed border-default px-4 py-8 text-center text-sm text-muted"
        data-testid="subsite-account-models-empty"
      >
        {{ t('subsiteAdmin.selfOperated.accounts.modelsEmpty') }}
      </div>
      <div
        v-else
        class="max-h-72 divide-y divide-default overflow-y-auto rounded-xl border border-default"
        data-testid="subsite-account-models-list"
      >
        <div
          v-for="model in filteredModels"
          :key="model.id"
          class="flex items-center justify-between gap-3 px-3.5 py-2.5"
        >
          <div class="flex min-w-0 items-center gap-2.5">
            <ModelIcon :model="model.id" size="sm" />
            <div class="min-w-0">
              <p class="truncate font-mono text-xs font-medium text-highlighted">{{ model.id }}</p>
              <p v-if="model.display_name && model.display_name !== model.id" class="truncate text-xs text-muted">
                {{ model.display_name }}
              </p>
            </div>
          </div>
          <UButton
            size="xs"
            color="neutral"
            variant="ghost"
            icon="i-lucide-copy"
            :title="t('subsiteAdmin.copy.button')"
            :data-testid="`copy-subsite-model-${model.id}`"
            @click="copyModelId(model.id)"
          />
        </div>
      </div>

      <div v-if="!readOnly" class="rounded-xl border border-default bg-muted/20 p-3.5">
        <p class="mb-2 text-xs text-muted">
          {{ t('subsiteAdmin.selfOperated.accounts.modelsSyncHint') }}
        </p>
        <ModelWhitelistSelector
          :model-value="modelIds"
          :platform="account.platform"
          :account-id="account.id"
          :sync-only="true"
          :sync-upstream-models-fn="subsiteAdminAPI.syncSelfOperatedAccountModels"
          @upstream-models="handleUpstreamModels"
        />
      </div>
    </div>

    <template #footer>
      <div class="flex justify-end">
        <UButton color="neutral" variant="subtle" :label="t('common.close')" @click="emit('close')" />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import ModelIcon from '@/components/common/ModelIcon.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import ModelWhitelistSelector from '@/components/account/ModelWhitelistSelector.vue'
import { useClipboard } from '@/composables/useClipboard'
import { useAppStore } from '@/stores'
import type { ClaudeModel } from '@/types'
import { extractSubsiteErrorMessage } from '@/utils/subsiteFormat'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { subsiteAdminAPI, type SubsiteSelfOperatedAccount } from '@/api/subsiteAdmin'

const props = withDefaults(defineProps<{
  show: boolean
  account: SubsiteSelfOperatedAccount | null
  readOnly?: boolean
}>(), {
  readOnly: false,
})

const emit = defineEmits<{
  close: []
  synced: []
}>()

const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

const loading = ref(false)
const searchQuery = ref('')
const models = ref<ClaudeModel[]>([])

const modelIds = computed(() => models.value.map(m => m.id))

const filteredModels = computed(() => {
  const kw = searchQuery.value.trim().toLowerCase()
  if (!kw) return models.value
  return models.value.filter(
    m => m.id.toLowerCase().includes(kw) || (m.display_name || '').toLowerCase().includes(kw),
  )
})

async function loadModels() {
  if (!props.account) {
    models.value = []
    return
  }
  loading.value = true
  try {
    models.value = await subsiteAdminAPI.getSelfOperatedAccountModels(props.account.id)
  } catch (error) {
    models.value = []
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    loading.value = false
  }
}

watch(
  [() => props.show, () => props.account?.id],
  ([show, accountId]) => {
    searchQuery.value = ''
    if (show && accountId) {
      void loadModels()
    } else {
      models.value = []
    }
  },
  { immediate: true },
)

function copyModelId(id: string) {
  void copyToClipboard(id, t('subsiteAdmin.copy.copied'))
}

function handleUpstreamModels(upstreamIds: string[]) {
  const existingMap = new Map(models.value.map(m => [m.id, m]))
  for (const id of upstreamIds) {
    if (!existingMap.has(id)) {
      existingMap.set(id, { id, display_name: id, created_at: '', type: 'model' })
    }
  }
  models.value = Array.from(existingMap.values())
  emit('synced')
}
</script>
