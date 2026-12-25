<template>
  <BaseDialog
    :show="show"
    :title="t('admin.users.groupConfig')"
    :help="user ? t('admin.users.groupConfigHint', { email: user.email }) : undefined"
    help-width-class="w-72"
    width="wide"
    @close="$emit('close')"
  >
    <div v-if="user" class="space-y-5">
      <div class="flex items-center gap-3">
        <UAvatar :alt="user.email" :text="(user.email).charAt(0).toUpperCase()" size="md" />
        <p class="min-w-0 flex-1 truncate font-semibold text-highlighted">{{ user.email }}</p>
      </div>

      <div v-if="loading" class="flex justify-center py-12">
        <UIcon name="i-kubai-loader-circle" class="size-8 animate-spin text-dimmed" />
      </div>

      <div v-else-if="loadFailed" class="flex flex-col items-center justify-center gap-3 py-12 text-center" role="alert">
        <UIcon name="i-kubai-circle-alert" class="size-10 text-error" />
        <p class="text-sm text-muted">{{ t('admin.users.failedToLoadGroups') }}</p>
        <UButton color="neutral" variant="outline" size="sm" :label="t('common.refresh')" @click="() => load()" />
      </div>

      <div v-else class="space-y-6">
        <!-- Exclusive groups -->
        <section v-if="exclusiveGroups.length > 0">
          <p class="mb-2 text-sm font-medium text-highlighted">
            {{ t('admin.users.exclusiveGroups') }}
            <span class="ml-1 text-xs font-normal text-muted">({{ exclusiveGroupConfigs.filter(c => c.isSelected).length }}/{{ exclusiveGroupConfigs.length }})</span>
          </p>
          <ul class="divide-y divide-default border-y border-default">
            <li v-for="config in exclusiveGroupConfigs" :key="config.groupId" class="flex items-center gap-4 py-3">
              <UCheckbox :model-value="config.isSelected" :aria-label="config.groupName" @update:model-value="toggleExclusiveGroup(config.groupId)" />
              <div class="min-w-0 flex-1">
                <div class="flex items-center gap-2">
                  <span class="font-medium text-highlighted">{{ config.groupName }}</span>
                  <UBadge color="primary" variant="subtle" size="sm" :label="t('admin.groups.exclusive')" />
                </div>
                <p class="mt-1 flex items-center gap-2 text-xs text-muted">
                  <span class="inline-flex items-center gap-1"><PlatformIcon :platform="config.platform" size="xs" />{{ config.platform }}</span>
                  <span>·</span>
                  <span>{{ t('admin.users.defaultRate') }}: <span class="font-medium text-default">{{ config.defaultRate }}x</span></span>
                </p>
                <p
                  v-if="independentRateHintFor(config)"
                  class="mt-1 flex items-center gap-1 text-xs text-amber-700 dark:text-amber-400"
                >
                  <UIcon name="i-kubai-info" class="size-3.5 shrink-0" />
                  <span>{{ independentRateHintFor(config) }}</span>
                </p>
              </div>
              <UFormField :label="t('admin.users.customRate')" orientation="horizontal" class="shrink-0 items-center gap-2">
                <UInput
                  type="number"
                  step="0.0001"
                  min="0.001"
                  :model-value="config.customRate == null ? '' : String(config.customRate)"
                  :placeholder="String(config.defaultRate)"
                  class="w-24"
                  :ui="{ base: noSpinner }"
                  @update:model-value="(value: string | number | undefined) => updateCustomRate(config.groupId, String(value ?? ''))"
                />
              </UFormField>
            </li>
          </ul>
        </section>

        <!-- Public groups -->
        <section v-if="publicGroups.length > 0">
          <div class="mb-2 flex flex-wrap items-center gap-2">
            <p class="text-sm font-medium text-highlighted">
              {{ restrictPublicGroups ? t('admin.users.publicGroupsRestricted') : t('admin.users.publicGroups') }}
              <span class="ml-1 text-xs font-normal text-muted">({{ publicGroupConfigs.length }})</span>
            </p>
            <div class="ml-auto flex items-center gap-1">
              <HelpTooltip
                trigger="auto"
                :content="t('admin.users.restrictPublicGroupsHint')"
                :aria-label="t('admin.users.restrictPublicGroups')"
              />
              <USwitch :model-value="restrictPublicGroups" :label="t('admin.users.restrictPublicGroups')" @update:model-value="toggleRestrictPublicGroups" />
            </div>
          </div>
          <ul class="divide-y divide-default border-y border-default">
            <li v-for="config in publicGroupConfigs" :key="config.groupId" class="flex items-center gap-4 py-3">
              <!-- 未开启限制时公开分组恒可用，此处仅作展示；开启后才是真实开关 -->
              <UCheckbox
                :model-value="restrictPublicGroups ? config.isSelected : true"
                :disabled="!restrictPublicGroups"
                :aria-label="config.groupName"
                @update:model-value="restrictPublicGroups && togglePublicGroup(config.groupId)"
              />
              <div class="min-w-0 flex-1">
                <span class="font-medium text-highlighted">{{ config.groupName }}</span>
                <p class="mt-1 flex items-center gap-2 text-xs text-muted">
                  <span class="inline-flex items-center gap-1"><PlatformIcon :platform="config.platform" size="xs" />{{ config.platform }}</span>
                  <span>·</span>
                  <span>{{ t('admin.users.defaultRate') }}: <span class="font-medium text-default">{{ config.defaultRate }}x</span></span>
                </p>
                <p
                  v-if="independentRateHintFor(config)"
                  class="mt-1 flex items-center gap-1 text-xs text-amber-700 dark:text-amber-400"
                >
                  <UIcon name="i-kubai-info" class="size-3.5 shrink-0" />
                  <span>{{ independentRateHintFor(config) }}</span>
                </p>
              </div>
              <UFormField :label="t('admin.users.customRate')" orientation="horizontal" class="shrink-0 items-center gap-2">
                <UInput
                  type="number"
                  step="0.0001"
                  min="0.001"
                  :model-value="config.customRate == null ? '' : String(config.customRate)"
                  :placeholder="String(config.defaultRate)"
                  class="w-24"
                  :ui="{ base: noSpinner }"
                  @update:model-value="(value: string | number | undefined) => updateCustomRate(config.groupId, String(value ?? ''))"
                />
              </UFormField>
            </li>
          </ul>
        </section>

        <div v-if="groups.length === 0" class="flex flex-col items-center justify-center py-12 text-center">
          <UIcon name="i-kubai-layers" class="mb-3 size-10 text-dimmed" />
          <p class="text-muted">{{ t('common.noGroupsAvailable') }}</p>
        </div>
      </div>
    </div>

    <template #footer>
      <div class="flex justify-end gap-2">
        <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="$emit('close')" />
        <UButton :loading="submitting" :disabled="loading || loadFailed || submitting" :label="submitting ? t('common.saving') : t('common.save')" @click="handleSave" />
      </div>
    </template>
  </BaseDialog>

  <!-- 分组授权与专属倍率变更属敏感操作：后端要求 step-up 2FA 时弹码并自动重试 -->
  <TotpStepUpDialog :controller="stepUp" />
</template>

<script setup lang="ts">
import { ref, watch, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { adminAPI } from '@/api/admin'
import { fetchPaginatedItems } from '@/utils/paginatedItems'
import type { AdminUser, Group, GroupPlatform } from '@/types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import { useStepUp, isStepUpBlocked, isStepUpCancelled, stepUpBlockReason } from '@/composables/useStepUp'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'

interface GroupRateConfig {
  groupId: number
  groupName: string
  platform: GroupPlatform
  isExclusive: boolean
  defaultRate: number
  customRate: number | null
  isSelected: boolean
  imageRateIndependent: boolean
  imageRateMultiplier: number
  videoRateIndependent: boolean
  videoRateMultiplier: number
  toolRateIndependent: boolean
  toolRateMultiplier: number
}

const props = defineProps<{ show: boolean; user: AdminUser | null }>()
const emit = defineEmits(['close', 'success'])
const { t } = useI18n()
const appStore = useAppStore()
const stepUp = useStepUp()

const groups = ref<Group[]>([])
const groupConfigs = ref<GroupRateConfig[]>([])
const originalGroupRates = ref<Record<number, number>>({}) // 记录原始专属倍率，用于检测删除
const hiddenAllowedGroupIds = ref<number[]>([]) // 保留弹窗未展示（如暂停/订阅型）的既有 allowed_groups
const loading = ref(false)
const loadFailed = ref(false)
const submitting = ref(false)
const restrictPublicGroups = ref(false)
let loadSeq = 0

// 分离专属分组和公开分组
const exclusiveGroups = computed(() => groups.value.filter((g) => g.is_exclusive))
const publicGroups = computed(() => groups.value.filter((g) => !g.is_exclusive))

const exclusiveGroupConfigs = computed(() => groupConfigs.value.filter((c) => c.isExclusive))
const publicGroupConfigs = computed(() => groupConfigs.value.filter((c) => !c.isExclusive))

const load = async () => {
  const targetUser = props.user
  if (!targetUser) return

  const seq = ++loadSeq
  loading.value = true
  loadFailed.value = false
  groupConfigs.value = []
  hiddenAllowedGroupIds.value = []
  try {
    // 列表页在隐藏「分组」列时会传 include_allowed_groups=false，props.user.allowed_groups 可能缺失；
    // 必须实时拉取完整用户详情作为真源，避免改倍率时把既有专属分组白名单静默覆盖为空。
    const [allGroups, freshUser] = await Promise.all([
      fetchPaginatedItems((page, size) => adminAPI.groups.list(page, size), 1000, 1000),
      adminAPI.users.getById(targetUser.id),
    ])
    if (seq !== loadSeq || !props.show || props.user?.id !== targetUser.id) return

    // 只显示标准类型且活跃的分组
    groups.value = allGroups.filter((g) => g.subscription_type === 'standard' && g.status === 'active')

    // 初始化配置
    const userAllowedGroups = Array.isArray(freshUser.allowed_groups) ? freshUser.allowed_groups : []
    const userGroupRates = freshUser.group_rates || {}
    restrictPublicGroups.value = freshUser.restrict_public_groups ?? false

    const visibleGroupIds = new Set(groups.value.map((g) => g.id))
    hiddenAllowedGroupIds.value = userAllowedGroups.filter((id) => !visibleGroupIds.has(id))

    // 保存原始专属倍率，用于检测删除操作
    originalGroupRates.value = { ...userGroupRates }

    groupConfigs.value = groups.value.map((g) => ({
      groupId: g.id,
      groupName: g.name,
      platform: g.platform,
      isExclusive: g.is_exclusive,
      defaultRate: g.rate_multiplier,
      customRate: userGroupRates[g.id] ?? null,
      // 专属分组：检查是否在 allowed_groups 中
      // 公开分组：未开启限制时恒可用；开启后同样以 allowed_groups 为准
      isSelected:
        g.is_exclusive || restrictPublicGroups.value ? userAllowedGroups.includes(g.id) : true,
      imageRateIndependent: g.image_rate_independent === true,
      imageRateMultiplier: g.image_rate_multiplier ?? 1,
      videoRateIndependent: g.video_rate_independent === true,
      videoRateMultiplier: g.video_rate_multiplier ?? 1,
      toolRateIndependent: g.platform === 'deepseek' && g.tool_rate_independent === true,
      toolRateMultiplier: g.tool_rate_multiplier ?? 1,
    }))
  } catch (error: any) {
    if (seq !== loadSeq) return
    loadFailed.value = true
    console.error('Failed to load user group config:', error)
    appStore.showError(error?.response?.data?.detail || t('admin.users.failedToLoadGroups'))
  } finally {
    if (seq === loadSeq) {
      loading.value = false
    }
  }
}

watch(
  [() => props.show, () => props.user?.id],
  ([show, userId]) => {
    if (show && userId) {
      load()
    } else if (!show) {
      ++loadSeq
      loadFailed.value = false
    }
  },
  { immediate: true }
)

// Rate inputs hide the number spinners (classes on the Nuxt UI input element)
const noSpinner = '[appearance:textfield] [&::-webkit-inner-spin-button]:appearance-none [&::-webkit-outer-spin-button]:appearance-none'

const independentRateHintFor = (config: GroupRateConfig): string => {
  const items: string[] = []
  if (config.imageRateIndependent) {
    items.push(t('admin.users.independentRateItemImage', { multiplier: config.imageRateMultiplier }))
  }
  if (config.videoRateIndependent) {
    items.push(t('admin.users.independentRateItemVideo', { multiplier: config.videoRateMultiplier }))
  }
  if (config.toolRateIndependent) {
    items.push(t('admin.users.independentRateItemTool', { multiplier: config.toolRateMultiplier }))
  }
  if (items.length === 0) return ''
  return t('admin.users.independentMediaRateHint', { items: items.join(' · ') })
}

const toggleExclusiveGroup = (groupId: number) => {
  const config = groupConfigs.value.find((c) => c.groupId === groupId)
  if (config && config.isExclusive) {
    config.isSelected = !config.isSelected
  }
}

const togglePublicGroup = (groupId: number) => {
  const config = groupConfigs.value.find((c) => c.groupId === groupId)
  if (config && !config.isExclusive) {
    config.isSelected = !config.isSelected
  }
}

// 关闭限制时把公开分组全部勾回，避免保存出一份"限制已关但只勾了两个"的误导状态。
const toggleRestrictPublicGroups = () => {
  restrictPublicGroups.value = !restrictPublicGroups.value
  if (!restrictPublicGroups.value) {
    for (const config of groupConfigs.value) {
      if (!config.isExclusive) config.isSelected = true
    }
  }
}

const updateCustomRate = (groupId: number, value: string) => {
  const config = groupConfigs.value.find((c) => c.groupId === groupId)
  if (config) {
    if (value === '' || value === null || value === undefined) {
      config.customRate = null
    } else {
      const numValue = parseFloat(value)
      config.customRate = isNaN(numValue) ? null : numValue
    }
  }
}

const handleSave = async () => {
  const targetUser = props.user
  if (!targetUser || loading.value || loadFailed.value || submitting.value) return
  submitting.value = true

  try {
    // 构建 allowed_groups：专属分组中被勾选的，以及开启限制后被勾选的公开分组，
    // 同时保留未在弹窗展示（如暂停/订阅型）的既有授权 ID，防止误清空。
    const visibleAllowedGroups = groupConfigs.value
      .filter((c) => c.isSelected && (c.isExclusive || restrictPublicGroups.value))
      .map((c) => c.groupId)
    const allowedGroups = Array.from(new Set([...visibleAllowedGroups, ...hiddenAllowedGroupIds.value]))

    // 构建 group_rates
    // - 有新专属倍率: 设置为该值
    // - 原本有专属倍率但现在被清空: 设置为 null（表示删除）
    const groupRates: Record<number, number | null> = {}
    for (const c of groupConfigs.value) {
      const hadOriginalRate = originalGroupRates.value[c.groupId] !== undefined

      if (c.customRate !== null) {
        // 有专属倍率
        groupRates[c.groupId] = c.customRate
      } else if (hadOriginalRate) {
        // 原本有专属倍率，现在被清空，需要显式删除
        groupRates[c.groupId] = null
      }
    }

    // 分组授权/专属倍率变更属敏感字段：后端要求 step-up 时弹 TOTP 并自动重试。
    await stepUp.run(() => adminAPI.users.update(targetUser.id, {
      allowed_groups: allowedGroups,
      restrict_public_groups: restrictPublicGroups.value,
      group_rates: Object.keys(groupRates).length > 0 ? groupRates : undefined,
    }))

    appStore.showSuccess(t('admin.users.groupConfigUpdated'))
    emit('success')
    emit('close')
  } catch (error: any) {
    if (isStepUpCancelled(error)) {
      // 用户主动取消二次验证：保持弹窗打开，并明确告知这次保存没有执行。
      appStore.showInfo(t('stepUp.cancelled'))
    } else if (isStepUpBlocked(error)) {
      appStore.showError(
        stepUpBlockReason(error) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
          ? t('stepUp.adminApiKeyForbidden')
          : t('stepUp.notEnabled')
      )
    } else {
      console.error('Failed to update user group config:', error)
      appStore.showError(error?.response?.data?.detail || t('admin.users.failedToUpdate'))
    }
  } finally {
    submitting.value = false
  }
}
</script>
