<template>
  <div
    class="usage-filters"
    :class="flat ? (compact ? '' : 'px-4 py-4 sm:px-6 sm:py-5') : 'card p-4 sm:p-5'"
    data-testid="usage-filters"
  >
    <!-- overflow-visible：卡片本身没有可见边框，不需要裁切；留着 overflow-hidden 会把搜索下拉裁掉（高级区收起时卡片很矮，只剩一行半） -->
    <UCard
      :ui="{ root: 'ring-0 bg-transparent overflow-visible', body: 'p-0 sm:p-0' }"
      data-testid="usage-filters-card"
    >
      <!-- 标题栏：标题 + 已生效筛选数 + 高级筛选开关（Nuxt UI 折叠） -->
      <div class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <div class="flex min-w-0 items-center gap-2">
          <h3 class="text-sm font-semibold text-highlighted">{{ t('admin.usage.filters.title') }}</h3>
          <UBadge
            v-if="activeFilterCount > 0"
            :label="t('admin.usage.filters.activeCount', { count: activeFilterCount })"
            color="primary"
            variant="soft"
            size="sm"
            data-testid="usage-filters-active-count"
          />
        </div>
        <div class="flex items-center gap-1">
          <slot name="header-actions" />
          <UButton
            color="neutral"
            variant="ghost"
            size="sm"
            trailing-icon="i-lucide-chevron-down"
            :aria-expanded="advancedOpen"
            class="usage-filters-press"
            data-testid="usage-filters-advanced-toggle"
            @click="toggleAdvanced"
          >
            <!-- 有默认插槽时 UButton 不再渲染 label，所以文字要和徽标一起写在插槽里（改前有高级条件时按钮只剩一个数字） -->
            {{ t('admin.usage.filters.advanced') }}
            <UBadge
              v-if="advancedFilterCount > 0"
              :label="String(advancedFilterCount)"
              color="neutral"
              variant="subtle"
              size="sm"
              data-testid="usage-filters-advanced-count"
            />
            <template #trailing>
              <UIcon
                name="i-lucide-chevron-down"
                :class="['size-4', ICON_TRANSITION, advancedOpen ? 'rotate-180' : '']"
              />
            </template>
          </UButton>
        </div>
      </div>

      <!-- 常用筛选：时间范围（可隐藏防重复） / 用户 / API 密钥 / 模型（默认桌面 4 列、平板 2 列、手机 1 列；compact 模式用于弹窗 2 列） -->
      <div
        :class="[
          'mt-3 grid items-end gap-x-4 gap-y-3 sm:grid-cols-2',
          compact ? '' : (showDateRange ? 'xl:grid-cols-4' : 'xl:grid-cols-3')
        ]"
        data-testid="usage-filters-common"
      >
        <UFormField
          v-if="showDateRange"
          v-bind="{ 'data-testid': 'usage-filters-field', 'data-field': 'date' }"
          :label="t('admin.dashboard.timeRange')"
          :class="['min-w-0', compact ? 'sm:col-span-2' : '']"
        >
          <DateRangePicker
            ref="dateRangeRef"
            class="w-full min-w-0"
            trigger-class="h-10 rounded-xl max-sm:min-h-11 focus:outline-none focus-visible:outline-3 focus-visible:outline-offset-0 focus-visible:outline-primary/20 focus-visible:ring-primary"
            include-time
            :start-date="startDate"
            :end-date="endDate"
            @change="onDateRangeChange"
          />
        </UFormField>

        <!-- 观察者只能按匿名 ID 过滤，不加载用户/密钥名单 -->
        <template v-if="observer">
          <UFormField
            v-bind="{ 'data-testid': FIELD_TESTID }"
            v-for="filter in observerIdFilters"
            :key="filter.key"
            :label="t(filter.label)"
            class="min-w-0"
          >
            <UInput
              :id="`observer-${filter.key}`"
              v-model.number="filters[filter.key]"
              type="number"
              min="1"
              step="1"
              :ui="plainInputUi"
              @keyup.enter="emitQuery"
              class="w-full"
              :placeholder="t('admin.usage.filters.anonymousIdPlaceholder')"
            />
          </UFormField>
        </template>
        <template v-else>
          <!-- 用户：远程搜索 + 清除 -->
          <UFormField
            v-bind="{ 'data-testid': FIELD_TESTID, 'data-usage-dropdown': 'user' }"
            :label="t('admin.usage.userFilter')"
            class="min-w-0"
            :ui="{ container: 'relative' }"
          >
            <UInput
              v-model="userKeyword"
              type="search"
              name="usage-filter-user"
              autocomplete="off"
              autocorrect="off"
              autocapitalize="off"
              spellcheck="false"
              data-lpignore="true"
              data-1p-ignore="true"
              data-bwignore="true"
              data-form-type="other"
              icon="i-lucide-user"
              :loading="userSearching"
              :placeholder="t('admin.usage.searchUserPlaceholder')"
              :ui="searchInputUi(Boolean(filters.user_id || userKeyword))"
              class="w-full"
              :aria-label="t('admin.usage.userFilter')"
              @update:model-value="debounceUserSearch"
              @focus="showUserDropdown = true"
              @keydown.esc="showUserDropdown = false"
            >
              <template v-if="filters.user_id || userKeyword" #trailing>
                <button
                  type="button"
                  :class="CLEAR_BUTTON_CLASS"
                  :aria-label="t('admin.usage.filters.clearUser')"
                  :title="t('admin.usage.filters.clearUser')"
                  data-testid="usage-filter-clear-user"
                  @mousedown.prevent
                  @click="clearUser"
                >
                  <UIcon name="i-lucide-x" class="size-3.5" aria-hidden="true" />
                </button>
              </template>
            </UInput>
            <div
              v-if="showUserDropdown && (userResults.length > 0 || userNoMatch)"
              role="listbox"
              :class="DROPDOWN_PANEL_CLASS"
              data-testid="usage-filter-user-options"
            >
              <button
                v-for="u in userResults"
                :key="u.id"
                type="button"
                role="option"
                :aria-selected="filters.user_id === u.id"
                :class="dropdownOptionClass(filters.user_id === u.id)"
                @click="selectUser(u)"
              >
                <span class="min-w-0 truncate" :title="u.email">{{ u.email }}</span>
                <UBadge
                  v-if="isUserDeleted(u)"
                  :label="t('admin.usage.userDeletedBadge')"
                  color="neutral"
                  variant="subtle"
                  size="sm"
                />
                <span
                  class="ml-auto shrink-0 font-mono text-xs tabular-nums"
                  :class="filters.user_id === u.id ? 'text-primary/80' : 'text-dimmed'"
                >#{{ u.id }}</span>
                <UIcon
                  v-if="filters.user_id === u.id"
                  name="i-lucide-check"
                  class="size-3.5 shrink-0 text-primary"
                  aria-hidden="true"
                />
              </button>
              <p v-if="userResults.length === 0" class="px-3 py-2.5 text-center text-sm text-muted" data-testid="usage-filter-user-empty">
                {{ t('admin.usage.filters.noUser') }}
              </p>
            </div>
          </UFormField>

          <!-- API 密钥：选中用户后只列出该用户的密钥 -->
          <UFormField
            v-bind="{ 'data-testid': FIELD_TESTID, 'data-usage-dropdown': 'apiKey' }"
            :label="t('usage.apiKeyFilter')"
            class="min-w-0"
            :ui="{ container: 'relative' }"
          >
            <UInput
              v-model="apiKeyKeyword"
              type="search"
              name="usage-filter-apikey"
              autocomplete="off"
              autocorrect="off"
              autocapitalize="off"
              spellcheck="false"
              data-lpignore="true"
              data-1p-ignore="true"
              data-bwignore="true"
              data-form-type="other"
              icon="i-lucide-key-round"
              :loading="apiKeySearching"
              :placeholder="t('admin.usage.searchApiKeyPlaceholder')"
              :ui="searchInputUi(Boolean(filters.api_key_id || apiKeyKeyword))"
              class="w-full"
              :aria-label="t('usage.apiKeyFilter')"
              @update:model-value="debounceApiKeySearch"
              @focus="onApiKeyFocus"
              @keydown.esc="showApiKeyDropdown = false"
            >
              <template v-if="filters.api_key_id || apiKeyKeyword" #trailing>
                <button
                  type="button"
                  :class="CLEAR_BUTTON_CLASS"
                  :aria-label="t('admin.usage.filters.clearApiKey')"
                  :title="t('admin.usage.filters.clearApiKey')"
                  data-testid="usage-filter-clear-api-key"
                  @mousedown.prevent
                  @click="onClearApiKey"
                >
                  <UIcon name="i-lucide-x" class="size-3.5" aria-hidden="true" />
                </button>
              </template>
            </UInput>
            <div
              v-if="showApiKeyDropdown && (apiKeyResults.length > 0 || apiKeyNoMatch)"
              role="listbox"
              :class="DROPDOWN_PANEL_CLASS"
              data-testid="usage-filter-api-key-options"
            >
              <button
                v-for="k in apiKeyResults"
                :key="k.id"
                type="button"
                role="option"
                :aria-selected="filters.api_key_id === k.id"
                :class="dropdownOptionClass(filters.api_key_id === k.id)"
                @click="selectApiKey(k)"
              >
                <span class="min-w-0 truncate" :title="k.name || `#${k.id}`">{{ k.name || `#${k.id}` }}</span>
                <span
                  class="ml-auto shrink-0 font-mono text-xs tabular-nums"
                  :class="filters.api_key_id === k.id ? 'text-primary/80' : 'text-dimmed'"
                >#{{ k.id }}</span>
                <UIcon
                  v-if="filters.api_key_id === k.id"
                  name="i-lucide-check"
                  class="size-3.5 shrink-0 text-primary"
                  aria-hidden="true"
                />
              </button>
              <p v-if="apiKeyResults.length === 0" class="px-3 py-2.5 text-center text-sm text-muted" data-testid="usage-filter-api-key-empty">
                {{ t('admin.usage.filters.noApiKey') }}
              </p>
            </div>
          </UFormField>
        </template>

        <!-- 模型 -->
        <UFormField
          v-bind="{ 'data-testid': FIELD_TESTID, 'data-field': 'model' }"
          :label="t('usage.model')"
          :class="['min-w-0', compact && !observer ? 'sm:col-span-2' : '']"
        >
          <Select v-bind="field('model')" :options="modelOptions" :placeholder="allLabel(modelOptions)" searchable @change="emitQuery" />
        </UFormField>
      </div>

      <!--
        高级筛选：和常用项同一套网格（平板 2 列、桌面 4 列），不再分组、不加小标题——
        字段名本身就是标签。展开只淡入，收起立即消失（系统响应要快）。
      -->
      <Transition name="usage-adv">
        <div v-show="advancedOpen" class="mt-3" data-testid="usage-filters-advanced-collapsible">
          <div
            :class="['grid items-end gap-x-4 gap-y-3 sm:grid-cols-2', compact ? '' : 'xl:grid-cols-4']"
            data-testid="usage-filters-advanced"
          >
            <UFormField
              v-if="!observer"
              v-bind="{ 'data-testid': FIELD_TESTID }"
              :label="t('admin.usage.requestId')"
              :hint="t('admin.usage.filters.requestIdHint')"
              :ui="{ labelWrapper: 'gap-2 min-w-0', label: 'shrink-0 whitespace-nowrap', hint: 'min-w-0 truncate text-xs text-dimmed' }"
              class="min-w-0"
            >
              <UInput
                v-model="filters.request_id"
                name="usage-filter-request-id"
                autocomplete="off"
                autocorrect="off"
                autocapitalize="off"
                spellcheck="false"
                data-lpignore="true"
                data-1p-ignore="true"
                data-bwignore="true"
                data-form-type="other"
                icon="i-lucide-hash"
                :ui="searchInputUi(Boolean(filters.request_id))"
                class="w-full"
                :placeholder="t('admin.usage.filters.requestIdPlaceholder')"
                @keyup.enter="emitQuery"
              >
                <template v-if="filters.request_id" #trailing>
                  <button
                    type="button"
                    :class="CLEAR_BUTTON_CLASS"
                    :aria-label="t('common.clear')"
                    :title="t('common.clear')"
                    data-testid="usage-filter-clear-request-id"
                    @mousedown.prevent
                    @click="clearRequestId"
                  >
                    <UIcon name="i-lucide-x" class="size-3.5" aria-hidden="true" />
                  </button>
                </template>
              </UInput>
            </UFormField>

            <UFormField
              v-if="mode !== 'errors' && showUsageDetailFilters"
              v-bind="{ 'data-testid': FIELD_TESTID }"
              :label="t('usage.type')"
              class="min-w-0"
            >
              <Select v-bind="field('request_type')" :options="requestTypeOptions" :placeholder="allLabel(requestTypeOptions)" :searchable="false" @change="emitQuery" />
            </UFormField>

            <UFormField
              v-if="mode !== 'errors' && showUsageDetailFilters"
              v-bind="{ 'data-testid': FIELD_TESTID }"
              :label="t('usage.compactionFilter')"
              class="min-w-0"
            >
              <Select v-bind="field('native_compaction_v2')" :options="compactionOptions" :placeholder="allLabel(compactionOptions)" @change="emitQuery" />
            </UFormField>

            <template v-if="mode === 'errors'">
              <UFormField
                v-bind="{ 'data-testid': FIELD_TESTID }"
                :label="t('admin.ops.errorLog.type')"
                class="min-w-0"
              >
                <Select v-bind="field('error_phase')" :options="errorPhaseOptions" :placeholder="allLabel(errorPhaseOptions)" @change="emitQuery" />
              </UFormField>
              <UFormField
                v-bind="{ 'data-testid': FIELD_TESTID }"
                :label="t('usage.errors.category')"
                class="min-w-0"
              >
                <Select v-bind="field('error_category')" :options="errorCategoryOptions" :placeholder="allLabel(errorCategoryOptions)" @change="emitQuery" />
              </UFormField>
              <UFormField
                v-bind="{ 'data-testid': FIELD_TESTID }"
                :label="t('admin.ops.errorLog.status')"
                class="min-w-0"
              >
                <Select v-bind="field('status_code')" :options="statusCodeOptions" :placeholder="allLabel(statusCodeOptions)" @change="emitQuery" />
              </UFormField>
            </template>

            <template v-if="mode !== 'errors' && showUsageDetailFilters">
              <UFormField
                v-bind="{ 'data-testid': FIELD_TESTID }"
                :label="t('admin.usage.billingType')"
                class="min-w-0"
              >
                <Select v-bind="field('billing_type')" :options="billingTypeOptions" :placeholder="allLabel(billingTypeOptions)" @change="emitQuery" />
              </UFormField>

              <!-- 用户排行的 user-breakdown 接口不支持计费模式维度 -->
              <UFormField
                v-if="mode === 'usage' && showBillingModeFilter"
                v-bind="{ 'data-testid': FIELD_TESTID }"
                :label="t('admin.usage.billingMode')"
                class="min-w-0"
              >
                <Select v-bind="field('billing_mode')" :options="billingModeOptions" :placeholder="allLabel(billingModeOptions)" @change="emitQuery" />
              </UFormField>

              <UFormField
                v-if="mode === 'usage' && showUpstreamAuditFilter"
                v-bind="{ 'data-testid': FIELD_TESTID }"
                :label="t('admin.usage.upstreamModelAudit')"
                :hint="t('admin.usage.filters.upstreamModelAuditHint')"
                :ui="{ labelWrapper: 'gap-2 min-w-0', label: 'shrink-0 whitespace-nowrap', hint: 'min-w-0 truncate text-xs text-dimmed' }"
                class="min-w-0"
              >
                <Select v-bind="field('upstream_model_mismatch')" :options="upstreamModelMismatchOptions" :placeholder="allLabel(upstreamModelMismatchOptions)" @change="emitQuery" />
              </UFormField>
            </template>

            <UFormField
              v-if="!observer && showAccountFilter"
              v-bind="{ 'data-testid': FIELD_TESTID, 'data-usage-dropdown': 'account' }"
              :label="t('admin.usage.account')"
              class="min-w-0"
              :ui="{ container: 'relative' }"
            >
              <UInput
                v-model="accountKeyword"
                type="search"
                name="usage-filter-account"
                autocomplete="off"
                autocorrect="off"
                autocapitalize="off"
                spellcheck="false"
                data-lpignore="true"
                data-1p-ignore="true"
                data-bwignore="true"
                data-form-type="other"
                icon="i-lucide-server"
                :loading="accountSearching"
                :placeholder="t('admin.usage.searchAccountPlaceholder')"
                :ui="searchInputUi(Boolean(filters.account_id || accountKeyword))"
                class="w-full"
                :aria-label="t('admin.usage.account')"
                @update:model-value="debounceAccountSearch"
                @focus="showAccountDropdown = true"
                @keydown.esc="showAccountDropdown = false"
              >
                <template v-if="filters.account_id || accountKeyword" #trailing>
                  <button
                    type="button"
                    :class="CLEAR_BUTTON_CLASS"
                    :aria-label="t('admin.usage.filters.clearAccount')"
                    :title="t('admin.usage.filters.clearAccount')"
                    data-testid="usage-filter-clear-account"
                    @mousedown.prevent
                    @click="clearAccount"
                  >
                    <UIcon name="i-lucide-x" class="size-3.5" aria-hidden="true" />
                  </button>
                </template>
              </UInput>
              <div
                v-if="showAccountDropdown && (accountResults.length > 0 || accountNoMatch)"
                role="listbox"
                :class="DROPDOWN_PANEL_CLASS"
                data-testid="usage-filter-account-options"
              >
                <button
                  v-for="a in accountResults"
                  :key="a.id"
                  type="button"
                  role="option"
                  :aria-selected="filters.account_id === a.id"
                  :class="dropdownOptionClass(filters.account_id === a.id)"
                  @click="selectAccount(a)"
                >
                  <span class="min-w-0 truncate" :title="a.name">{{ a.name }}</span>
                  <span
                    class="ml-auto shrink-0 font-mono text-xs tabular-nums"
                    :class="filters.account_id === a.id ? 'text-primary/80' : 'text-dimmed'"
                  >#{{ a.id }}</span>
                  <UIcon
                    v-if="filters.account_id === a.id"
                    name="i-lucide-check"
                    class="size-3.5 shrink-0 text-primary"
                    aria-hidden="true"
                  />
                </button>
                <p v-if="accountResults.length === 0" class="px-3 py-2.5 text-center text-sm text-muted" data-testid="usage-filter-account-empty">
                  {{ t('admin.usage.filters.noAccount') }}
                </p>
              </div>
            </UFormField>

            <UFormField
              v-if="!observer"
              v-bind="{ 'data-testid': FIELD_TESTID }"
              :label="t('admin.usage.group')"
              class="min-w-0"
            >
              <!-- 分组菜单对齐用户使用记录页：紧凑单行（平台图标 + 分组名），不展示分组描述文字 -->
              <Select v-bind="field('group_id')" :options="groupOptions" :placeholder="allLabel(groupOptions)" searchable @change="emitQuery" />
            </UFormField>
          </div>
          <slot name="after-advanced" />
        </div>
      </Transition>

      <!-- 操作条：主操作 查询；次 重置/刷新；更多（列设置/导出）；危险 清理 独立右侧 -->
      <div
        v-if="showActions"
        class="usage-filters-actions usage-filters-press mt-4 flex flex-wrap items-center gap-2 border-t border-default pt-3"
        data-testid="usage-filters-actions"
      >
        <UButton
          icon="i-lucide-search"
          :label="t('admin.usage.filters.search')"
          data-testid="usage-filters-search"
          @click="emitQuery"
        />
        <UButton
          color="neutral"
          variant="outline"
          icon="i-lucide-rotate-ccw"
          :label="t('common.reset')"
          data-testid="usage-filters-reset"
          @click="$emit('reset')"
        />
        <UButton
          color="neutral"
          variant="outline"
          icon="i-lucide-refresh-cw"
          :label="t('common.refresh')"
          data-testid="usage-filters-refresh"
          @click="$emit('refresh')"
        />
        <slot name="after-reset" />
        <span data-testid="usage-filters-more">
        <UDropdownMenu :items="moreMenuItems" :content="{ align: 'start' }">
          <UButton
            color="neutral"
            variant="outline"
            icon="i-lucide-ellipsis"
            :label="t('common.more')"
          />
        </UDropdownMenu>
        </span>

        <div v-if="mode === 'usage' && !observer && showCleanup" class="ml-auto flex items-center gap-2">
          <UButton
            color="error"
            variant="subtle"
            icon="i-lucide-trash-2"
            :label="t('admin.usage.cleanup.button')"
            data-testid="usage-filters-cleanup"
            @click="confirmCleanupOpen = true"
          />
        </div>
      </div>
    </UCard>

    <!-- 清理二次确认：确认后才打开原有的清理对话框，统一使用 BaseDialog -->
    <BaseDialog
      :show="confirmCleanupOpen"
      :title="t('admin.usage.cleanup.confirmTitle')"
      :description="t('admin.usage.cleanup.warning')"
      width="narrow"
      @close="confirmCleanupOpen = false"
    >
      <p class="text-sm text-muted" data-testid="usage-filters-cleanup-confirm">{{ t('admin.usage.cleanup.confirmMessage') }}</p>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton
            color="neutral"
            variant="outline"
            :label="t('common.cancel')"
            data-testid="usage-filters-cleanup-cancel"
            @click="confirmCleanupOpen = false"
          />
          <UButton
            color="error"
            icon="i-lucide-trash-2"
            :label="t('admin.usage.cleanup.confirmSubmit')"
            data-testid="usage-filters-cleanup-confirm-button"
            @click="onConfirmCleanup"
          />
        </div>
      </template>
    </BaseDialog>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted, toRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DropdownMenuItem } from '@nuxt/ui'
import { adminAPI } from '@/api/admin'
import { fetchPaginatedItems } from '@/utils/paginatedItems'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import { COMMON_ERROR_STATUS_CODES, formatErrorStatusLabel } from '@/utils/errorBadges'
import type { SimpleApiKey } from '@/api/admin/usage'
import type { GroupPlatform } from '@/types'

type ModelValue = Record<string, any>

export interface UsageFilterUserOption {
  id: number
  email: string
  username?: string
  deleted?: boolean
  deleted_at?: string
}

interface SimpleAccount {
  id: number
  name: string
}

interface SimpleGroupItem {
  id: number
  name: string
  platform?: string
  subscription_type?: string | null
  description?: string | null
}

interface Props {
  modelValue: ModelValue
  exporting: boolean
  startDate: string
  endDate: string
  showActions?: boolean
  modelOptions?: string[]
  /**
   * errors 模式：隐藏用量专属字段/按钮，显示错误类型+状态码（错误请求 tab 用）
   * ranking 模式：同 usage 但隐藏计费模式筛选与清理/导出按钮（用户排行 tab 用）
   */
  mode?: 'usage' | 'errors' | 'ranking'
  /** 嵌入统一卡片内使用：去掉自身卡片外观 */
  flat?: boolean
  /** 紧凑 2 列布局（用于清理弹窗等窄容器，避免 4 列挤压导致时间范围和标签提示折行错位） */
  compact?: boolean
  observer?: boolean
  /** 列设置菜单项（由页面注入，本组件只负责放到「更多」菜单里） */
  columnMenuItems?: DropdownMenuItem[]
  /** 自定义数据源（分站后台等隔离视角复用筛选组件时传入） */
  searchUsersFn?: (keyword: string) => Promise<UsageFilterUserOption[]>
  searchApiKeysFn?: (userId?: number, keyword?: string) => Promise<SimpleApiKey[]>
  loadGroupsFn?: () => Promise<SimpleGroupItem[]>
  searchAccountsFn?: (keyword: string) => Promise<SimpleAccount[]>
  /** 区块显隐开关（默认保持管理后台完整能力） */
  showDateRange?: boolean
  showCleanup?: boolean
  showAccountFilter?: boolean
  showUpstreamAuditFilter?: boolean
  showBillingModeFilter?: boolean
  showExcelExport?: boolean
  /** 控制仅用量明细支持的筛选（request_type / compaction / billing_type） */
  showUsageDetailFilters?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  showActions: true,
  mode: 'usage',
  flat: false,
  compact: false,
  observer: false,
  columnMenuItems: () => [],
  showDateRange: true,
  showCleanup: true,
  showAccountFilter: true,
  showUpstreamAuditFilter: true,
  showBillingModeFilter: true,
  showExcelExport: true,
  showUsageDetailFilters: true
})
const emit = defineEmits([
  'update:modelValue',
  'update:startDate',
  'update:endDate',
  'date-range-change',
  'change',
  'query',
  'refresh',
  'reset',
  'export',
  'export-csv',
  'cleanup',
  'groups-loaded',
  'entity-label'
])

// 展开箭头：200ms，强 ease-out（内置 ease 起步偏软，点下去不像「立刻有反应」）
const ICON_TRANSITION = 'transition-transform duration-200 ease-[cubic-bezier(0.23,1,0.32,1)]'
// 每个筛选项都是一个 UFormField，字段标记用 v-bind 透传到它的根节点（测试与样式都靠它找字段）。
const FIELD_TESTID = 'usage-filters-field'

// 与 Select（min-h-10 rounded-xl）保持完全一致的高度与圆角，并清掉浏览器原生黑框重影
const FILTER_INPUT_BASE =
  'h-10 rounded-xl focus:outline-none focus-visible:outline-3 focus-visible:outline-offset-0 focus-visible:outline-primary/20 focus-visible:ring-primary'
const plainInputUi = { base: FILTER_INPUT_BASE }
const searchInputUi = (hasClear: boolean) => ({
  base: hasClear ? `${FILTER_INPUT_BASE} pe-10` : FILTER_INPUT_BASE,
  trailing: 'pe-2'
})
const CLEAR_BUTTON_CLASS =
  'inline-flex size-6 items-center justify-center rounded-md text-dimmed transition-colors duration-150 [@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated [@media(hover:hover)_and_(pointer:fine)]:hover:text-highlighted active:scale-95 focus-visible:outline-2 focus-visible:outline-primary'
const DROPDOWN_PANEL_CLASS =
  'usage-filter-dropdown absolute inset-x-0 top-full z-50 mt-1.5 max-h-60 overflow-y-auto overscroll-contain rounded-xl border border-default bg-default p-1 shadow-(--app-shadow-popover) ring-1 ring-black/[0.04] dark:border-accented/80 dark:ring-white/[0.06]'
const dropdownOptionClass = (selected: boolean) => [
  'flex min-h-9 w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-sm transition-colors duration-150 focus:outline-none focus-visible:bg-elevated focus-visible:text-highlighted',
  selected
    ? 'bg-primary/10 font-medium text-primary dark:bg-primary/15'
    : 'text-default [@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated/80 [@media(hover:hover)_and_(pointer:fine)]:hover:text-highlighted'
]

const observerIdFilters = [
  { key: 'user_id', label: 'admin.usage.user' },
  { key: 'api_key_id', label: 'usage.apiKeyFilter' },
  { key: 'account_id', label: 'admin.usage.account' },
  { key: 'group_id', label: 'admin.usage.group' },
]

const { t } = useI18n()
const filters = toRef(props, 'modelValue')
/**
 * 筛选条件只在手动提交时生效：点「查询」或输入框回车都走这里。
 * 下拉框改值不再自动查询（改前每改一个条件就立刻打一轮接口）。
 */
const emitQuery = () => emit('query')
const onDateRangeChange = (range: { startDate: string; endDate: string; preset: string | null }) => {
  emit('update:startDate', range.startDate)
  emit('update:endDate', range.endDate)
  emit('date-range-change', range)
}

/**
 * 高级筛选默认收起；窄屏（手机）下同样收起，且不随窗口变宽自动展开——
 * 只有用户自己点过才会展开。这样 12 个筛选器不会在小屏一进页面就铺满。
 */
const MIN_ADVANCED_WIDTH = 768
const initialAdvancedOpen = () => {
  if (props.compact) {
    return advancedFilterCount.value > 0
  }
  return typeof window === 'undefined' ? false : window.innerWidth >= MIN_ADVANCED_WIDTH
}
// --- 已生效筛选计数（只统计有值的项，用于标题栏提示） ---
const activeFilterCount = computed(() => {
  const f = filters.value || {}
  let count = 0
  if (!props.observer) {
    if (f.request_id?.trim?.()) count += 1
    if (f.user_id != null && f.user_id !== '') count += 1
    if (f.api_key_id != null && f.api_key_id !== '') count += 1
    if (props.showAccountFilter && f.account_id != null && f.account_id !== '') count += 1
    if (f.group_id != null && f.group_id !== '') count += 1
  } else {
    for (const filter of observerIdFilters) {
      if (f[filter.key] != null && f[filter.key] !== '') count += 1
    }
  }
  if (f.model != null && f.model !== '') count += 1
  if (f.request_type != null && f.request_type !== '') count += 1
  if (f.native_compaction_v2 != null) count += 1
  if (f.billing_type != null) count += 1
  if (props.showBillingModeFilter && f.billing_mode != null && f.billing_mode !== '') count += 1
  if (props.showUpstreamAuditFilter && f.upstream_model_mismatch != null) count += 1
  if (f.error_phase) count += 1
  if (f.error_category) count += 1
  if (f.status_code != null) count += 1
  return count
})

/** 高级区里生效的项（常用 4 项之外），显示在「高级筛选」按钮上。 */
const advancedFilterCount = computed(() => {
  const f = filters.value || {}
  let count = 0
  if (!props.observer && f.request_id?.trim?.()) count += 1
  if (!props.observer && props.showAccountFilter && f.account_id != null && f.account_id !== '') count += 1
  if (!props.observer && f.group_id != null && f.group_id !== '') count += 1
  if (f.request_type != null && f.request_type !== '') count += 1
  if (f.native_compaction_v2 != null) count += 1
  if (f.billing_type != null) count += 1
  if (props.showBillingModeFilter && f.billing_mode != null && f.billing_mode !== '') count += 1
  if (props.showUpstreamAuditFilter && f.upstream_model_mismatch != null) count += 1
  if (f.error_phase) count += 1
  if (f.error_category) count += 1
  if (f.status_code != null) count += 1
  return count
})

// 初值直接按视口宽算（不等 onMounted）：桌面/平板展开、手机收起，首帧就不会闪一下。
const advancedOpen = ref(initialAdvancedOpen())
const toggleAdvanced = () => {
  advancedOpen.value = !advancedOpen.value
}

const dateRangeRef = ref<InstanceType<typeof DateRangePicker> | null>(null)

// --- 用户搜索 ---
const userKeyword = ref('')
const userResults = ref<UsageFilterUserOption[]>([])
const showUserDropdown = ref(false)
const userSearching = ref(false)
let userSearchTimeout: ReturnType<typeof setTimeout> | null = null
let userSearchSequence = 0

const isUserDeleted = (u: UsageFilterUserOption): boolean =>
  Boolean(u.deleted || (u as { deleted_at?: string }).deleted_at)

// --- API 密钥搜索 ---
const apiKeyKeyword = ref('')
const apiKeyResults = ref<SimpleApiKey[]>([])
const showApiKeyDropdown = ref(false)
const apiKeySearching = ref(false)
let apiKeySearchTimeout: ReturnType<typeof setTimeout> | null = null

// --- 账户搜索 ---
const accountKeyword = ref('')
const accountResults = ref<SimpleAccount[]>([])
const showAccountDropdown = ref(false)
const accountSearching = ref(false)
let accountSearchTimeout: ReturnType<typeof setTimeout> | null = null
let accountSearchSequence = 0

const clearPendingAccountSearch = () => {
  if (accountSearchTimeout) {
    clearTimeout(accountSearchTimeout)
    accountSearchTimeout = null
  }
  accountSearchSequence += 1
}

// --- 清理二次确认 ---
const confirmCleanupOpen = ref(false)
const onConfirmCleanup = () => {
  confirmCleanupOpen.value = false
  emit('cleanup')
}

// --- 「更多」菜单：列设置 / 导出 Excel / 导出 CSV ---
const moreMenuItems = computed<DropdownMenuItem[][]>(() => {
  const groups: DropdownMenuItem[][] = []
  if (props.columnMenuItems.length > 0) {
    groups.push(props.columnMenuItems)
  }
  if (props.mode === 'usage' && !props.observer) {
    const exportItems: DropdownMenuItem[] = []
    if (props.showExcelExport) {
      exportItems.push({
        label: t('usage.exportExcel'),
        icon: 'i-lucide-file-spreadsheet',
        disabled: props.exporting,
        onSelect: () => emit('export')
      })
    }
    exportItems.push({
      label: t('usage.exportCsv'),
      icon: 'i-lucide-file-down',
      disabled: props.exporting,
      onSelect: () => emit('export-csv')
    })
    groups.push(exportItems)
  }
  return groups
})

// 这些筛选的默认值是 undefined（不是 null），下拉框按严格相等找选中项，找不到就显示「请选择」，
// 读起来像必填。用各自第一项（value 为 null 的「全部…」）当占位，空值就读作「不限」。
const allLabel = (options: SelectOption[]): string => String(options[0]?.label ?? '')

// 「不限」在界面上统一读作淡色的「全部…」占位：值是 null（选过「全部」）或 undefined（还没动过）都一样，
// 只有真有筛选值时才是亮色。写回时仍原样存下拉给的值，传给页面的查询参数不变。
const field = (key: string) => ({
  modelValue: filters.value[key] ?? undefined,
  'onUpdate:modelValue': (value: unknown) => {
    filters.value[key] = value
  }
})

const modelOptions = computed<SelectOption[]>(() => [
  { value: null, label: t('admin.usage.allModels') },
  ...(props.modelOptions ?? []).map((m) => ({ value: m, label: m })),
])
const groupOptions = ref<SelectOption[]>([
  { value: null, label: t('admin.usage.allGroups'), icon: 'i-lucide-layers' }
])

const requestTypeOptions = ref<SelectOption[]>([
  { value: null, label: t('admin.usage.allTypes'), icon: 'i-lucide-layers' },
  { value: 'ws_v2', label: t('usage.ws'), icon: 'i-lucide-cable' },
  { value: 'live', label: t('usage.live'), icon: 'i-lucide-radio' },
  { value: 'stream', label: t('usage.stream'), icon: 'i-lucide-waves' },
  { value: 'sync', label: t('usage.sync'), icon: 'i-lucide-arrow-left-right' },
  { value: 'cyber', label: t('usage.cyber'), icon: 'i-lucide-shield-ban', iconClass: 'text-error' },
  { value: 'claude_refusal', label: t('usage.claudeRefusal'), icon: 'i-lucide-shield-alert', iconClass: 'text-amber-500' },
  { value: 'upstream_zero_output', label: t('usage.upstreamZeroOutput'), icon: 'i-lucide-alert-triangle', iconClass: 'text-orange-500' }
])

const compactionOptions = ref<SelectOption[]>([
  { value: null, label: t('usage.allCompactionTypes'), icon: 'i-lucide-layers' },
  { value: true, label: t('usage.compactionOnly'), icon: 'i-lucide-minimize-2' }
])

const billingTypeOptions = ref<SelectOption[]>([
  { value: null, label: t('admin.usage.allBillingTypes'), icon: 'i-lucide-layers' },
  { value: 0, label: t('admin.usage.billingTypeBalance'), icon: 'i-lucide-wallet' },
  { value: 1, label: t('admin.usage.billingTypeSubscription'), icon: 'i-lucide-credit-card' }
])

// 错误类型对应后端 phase 参数（与错误表「类型」徽章同语义）
const errorPhaseOptions = computed<SelectOption[]>(() => [
  { value: null, label: t('admin.usage.allTypes'), icon: 'i-lucide-layers' },
  { value: 'upstream', label: t('admin.ops.errorLog.typeUpstream'), icon: 'i-lucide-cloud-off' },
  { value: 'account_auth', label: t('admin.ops.errorLog.typeAccountAuth'), icon: 'i-lucide-key-round' },
  { value: 'request', label: t('admin.ops.errorLog.typeRequest'), icon: 'i-lucide-file-warning' },
  { value: 'auth', label: t('admin.ops.errorLog.typeAuth'), icon: 'i-lucide-lock' },
  { value: 'routing', label: t('admin.ops.errorLog.typeRouting'), icon: 'i-lucide-git-branch' },
  { value: 'internal', label: t('admin.ops.errorLog.typeInternal'), icon: 'i-lucide-server-crash', iconClass: 'text-error' },
])

// 分类码同用户端 /usage 错误筛选；"other" 无法反查为过滤条件，刻意不列
const errorCategoryIcons: Record<string, { icon: string; iconClass?: string }> = {
  auth: { icon: 'i-lucide-lock' },
  rate_limit: { icon: 'i-lucide-gauge', iconClass: 'text-amber-500' },
  quota: { icon: 'i-lucide-wallet' },
  invalid_request: { icon: 'i-lucide-file-warning' },
  model_not_found: { icon: 'i-lucide-search-x' },
  service_unavailable: { icon: 'i-lucide-server-off', iconClass: 'text-amber-500' },
  upstream: { icon: 'i-lucide-cloud-off' },
  internal: { icon: 'i-lucide-bug', iconClass: 'text-error' },
  cyber: { icon: 'i-lucide-shield-ban', iconClass: 'text-error' },
}
const errorCategoryCodes = ['auth', 'rate_limit', 'quota', 'invalid_request', 'model_not_found', 'service_unavailable', 'upstream', 'internal', 'cyber']

const errorCategoryOptions = computed<SelectOption[]>(() => [
  { value: null, label: t('usage.errors.allCategories'), icon: 'i-lucide-layers' },
  ...errorCategoryCodes.map((c) => ({ value: c, label: t('usage.errors.categories.' + c), ...errorCategoryIcons[c] })),
])

const statusCodeOptions = computed<SelectOption[]>(() => [
  { value: null, label: t('usage.errors.allStatuses') },
  ...COMMON_ERROR_STATUS_CODES.map((c) => ({ value: c, label: formatErrorStatusLabel(c, t) })),
])

const billingModeOptions = ref<SelectOption[]>([
  { value: null, label: t('admin.usage.allBillingModes'), icon: 'i-lucide-layers' },
  { value: 'token', label: t('admin.usage.billingModeToken'), icon: 'i-lucide-coins' },
  { value: 'per_request', label: t('admin.usage.billingModePerRequest'), icon: 'i-lucide-hash' },
  { value: 'image', label: t('admin.usage.billingModeImage'), icon: 'i-lucide-image' },
  { value: 'video', label: t('admin.usage.billingModeVideo'), icon: 'i-lucide-video' }
])

const upstreamModelMismatchOptions = ref<SelectOption[]>([
  { value: null, label: t('admin.usage.allUpstreamModelAudit'), icon: 'i-lucide-layers' },
  { value: true, label: t('admin.usage.upstreamModelMismatchOnly'), icon: 'i-lucide-triangle-alert', iconClass: 'text-amber-500' },
  { value: false, label: t('admin.usage.upstreamModelMatchedOnly'), icon: 'i-lucide-circle-check', iconClass: 'text-emerald-500' }
])

const clearPendingUserSearch = () => {
  if (userSearchTimeout) {
    clearTimeout(userSearchTimeout)
    userSearchTimeout = null
  }
  userSearchSequence += 1
}

// 绑在 update:model-value 上、直接用传进来的新值：不依赖 v-model 与本处理器谁先执行（先读 userKeyword 会慢一拍）。
const debounceUserSearch = (value?: string | number | null) => {
  if (props.observer) return
  clearPendingUserSearch()
  const query = String(value ?? userKeyword.value).trim()
  if (!query) {
    userResults.value = []
    userSearching.value = false
    showUserDropdown.value = false
    if (filters.value.user_id != null && filters.value.user_id !== '') {
      filters.value.user_id = undefined
      clearApiKey()
    }
    return
  }

  const sequence = userSearchSequence
  showUserDropdown.value = true
  userSearching.value = true
  userSearchTimeout = setTimeout(async () => {
    userSearchTimeout = null
    try {
      const results = props.searchUsersFn
        ? await props.searchUsersFn(query)
        : await adminAPI.usage.searchUsers(query)
      if (sequence === userSearchSequence) {
        const exactIDMatch = /^#?([1-9]\d*)$/.exec(query)
        const exactID = exactIDMatch ? Number(exactIDMatch[1]) : null
        userResults.value = [...results].sort((a, b) => {
          if (exactID !== null) {
            const aExact = a.id === exactID ? 0 : 1
            const bExact = b.id === exactID ? 0 : 1
            if (aExact !== bExact) return aExact - bExact
          }
          return Number(isUserDeleted(a)) - Number(isUserDeleted(b))
        })
      }
    } catch {
      if (sequence === userSearchSequence) {
        userResults.value = []
      }
    } finally {
      if (sequence === userSearchSequence) userSearching.value = false
    }
  }, 300)
}

const debounceApiKeySearch = (value?: string | number | null) => {
  if (props.observer) return
  if (apiKeySearchTimeout) clearTimeout(apiKeySearchTimeout)
  const query = String(value ?? apiKeyKeyword.value).trim()
  if (!query && filters.value.api_key_id != null && filters.value.api_key_id !== '') {
    filters.value.api_key_id = undefined
  }
  showApiKeyDropdown.value = true
  apiKeySearching.value = true
  apiKeySearchTimeout = setTimeout(async () => {
    try {
      apiKeyResults.value = props.searchApiKeysFn
        ? await props.searchApiKeysFn(filters.value.user_id, query)
        : await adminAPI.usage.searchApiKeys(filters.value.user_id, query)
    } catch {
      apiKeyResults.value = []
    } finally {
      apiKeySearching.value = false
    }
  }, 300)
}

const selectUser = async (u: UsageFilterUserOption) => {
  clearPendingUserSearch()
  userKeyword.value = u.email
  showUserDropdown.value = false
  filters.value.user_id = u.id
  emit('entity-label', { kind: 'user', id: u.id, label: u.email })
  clearApiKey()

  // 选定用户后自动带出该用户的 API 密钥候选
  try {
    apiKeyResults.value = props.searchApiKeysFn
      ? await props.searchApiKeysFn(u.id, '')
      : await adminAPI.usage.searchApiKeys(u.id, '')
  } catch {
    apiKeyResults.value = []
  }

}

const clearUser = () => {
  const hadSelectedUser = filters.value.user_id != null && filters.value.user_id !== ''
  clearPendingUserSearch()
  userKeyword.value = ''
  userResults.value = []
  showUserDropdown.value = false
  filters.value.user_id = undefined
  if (hadSelectedUser) {
    clearApiKey()
  }
}

const selectApiKey = (k: SimpleApiKey) => {
  apiKeyKeyword.value = k.name || String(k.id)
  showApiKeyDropdown.value = false
  filters.value.api_key_id = k.id
  emit('entity-label', { kind: 'apiKey', id: k.id, label: k.name || `#${k.id}` })
}

const clearApiKey = () => {
  if (apiKeySearchTimeout) {
    clearTimeout(apiKeySearchTimeout)
    apiKeySearchTimeout = null
  }
  apiKeySearching.value = false
  apiKeyKeyword.value = ''
  apiKeyResults.value = []
  showApiKeyDropdown.value = false
  filters.value.api_key_id = undefined
}

const onClearApiKey = () => {
  clearApiKey()
}

const debounceAccountSearch = (value?: string | number | null) => {
  if (props.observer) return
  clearPendingAccountSearch()
  const query = String(value ?? accountKeyword.value).trim()
  if (!query) {
    accountResults.value = []
    accountSearching.value = false
    showAccountDropdown.value = false
    if (filters.value.account_id != null && filters.value.account_id !== '') {
      filters.value.account_id = undefined
    }
    return
  }
  const sequence = accountSearchSequence
  showAccountDropdown.value = true
  accountSearching.value = true
  accountSearchTimeout = setTimeout(async () => {
    accountSearchTimeout = null
    try {
      const results = props.searchAccountsFn
        ? await props.searchAccountsFn(query)
        : (await adminAPI.accounts.list(1, 20, { search: query })).items.map((a) => ({ id: a.id, name: a.name }))
      if (sequence === accountSearchSequence) {
        accountResults.value = results
      }
    } catch {
      if (sequence === accountSearchSequence) {
        accountResults.value = []
      }
    } finally {
      if (sequence === accountSearchSequence) accountSearching.value = false
    }
  }, 300)
}

const selectAccount = (a: SimpleAccount) => {
  clearPendingAccountSearch()
  accountKeyword.value = a.name
  showAccountDropdown.value = false
  filters.value.account_id = a.id
  emit('entity-label', { kind: 'account', id: a.id, label: a.name })
}

const clearAccount = () => {
  clearPendingAccountSearch()
  accountSearching.value = false
  accountKeyword.value = ''
  accountResults.value = []
  showAccountDropdown.value = false
  filters.value.account_id = undefined
}

const onApiKeyFocus = () => {
  showApiKeyDropdown.value = true
  // 还没有候选时先按当前关键字拉一次
  if (apiKeyResults.value.length === 0) {
    debounceApiKeySearch()
  }
}

// 搜索跑完、有关键字、却一条都没有：下拉里给一句「无匹配」，别让它直接消失（看起来像没反应）。
// 已选中某一项时关键字是选中项的名字，不算一次落空的搜索。
const userNoMatch = computed(
  () => !!userKeyword.value.trim() && !userSearching.value && !filters.value.user_id && userResults.value.length === 0
)
const apiKeyNoMatch = computed(
  () => !!apiKeyKeyword.value.trim() && !apiKeySearching.value && !filters.value.api_key_id && apiKeyResults.value.length === 0
)
const accountNoMatch = computed(
  () => !!accountKeyword.value.trim() && !accountSearching.value && !filters.value.account_id && accountResults.value.length === 0
)

// 三个搜索下拉（用户 / API 密钥 / 账户）：点到各自字段之外就收起；Esc 在输入框上收起。
// 改前只能选中一项才会关，点别处、按 Esc 都不行，列表会一直悬在表单上。
const searchDropdowns = {
  user: showUserDropdown,
  apiKey: showApiKeyDropdown,
  account: showAccountDropdown
}
const closeSearchDropdownsOutside = (event: PointerEvent) => {
  const target = event.target as Element | null
  for (const [key, open] of Object.entries(searchDropdowns)) {
    if (open.value && !target?.closest?.(`[data-usage-dropdown="${key}"]`)) open.value = false
  }
}
onMounted(() => document.addEventListener('pointerdown', closeSearchDropdownsOutside))
onUnmounted(() => document.removeEventListener('pointerdown', closeSearchDropdownsOutside))

onMounted(async () => {
  if (props.observer) return
  try {
    const groups = props.loadGroupsFn
      ? await props.loadGroupsFn()
      : await fetchPaginatedItems(
          (page, size) => adminAPI.groups.list(page, size), 1000, 1000
        )
    groupOptions.value.push(
      ...groups.map((g) => ({
        value: g.id,
        label: g.name,
        platformIcon: (g as { platform?: GroupPlatform }).platform,
      }))
    )
    emit('groups-loaded', groups.map((g) => ({ id: g.id, name: g.name })))
  } catch {
    // 分组选项加载失败不影响页面继续使用
  }
})

onUnmounted(() => {
  clearPendingUserSearch()
  if (apiKeySearchTimeout) clearTimeout(apiKeySearchTimeout)
  if (accountSearchTimeout) clearTimeout(accountSearchTimeout)
})

watch(
  () => props.startDate,
  (value) => {
    filters.value.start_date = value
  },
  { immediate: true }
)

watch(
  () => props.endDate,
  (value) => {
    filters.value.end_date = value
  },
  { immediate: true }
)

watch(
  () => filters.value.user_id,
  (userId) => {
    if (!userId) {
      clearPendingUserSearch()
      userKeyword.value = ''
      userResults.value = []
    } else if (!userKeyword.value.trim()) {
      userKeyword.value = `#${userId}`
    }
  },
  { immediate: true }
)

watch(
  () => filters.value.api_key_id,
  (apiKeyId) => {
    if (!apiKeyId) {
      apiKeyKeyword.value = ''
      apiKeyResults.value = []
    } else if (!apiKeyKeyword.value.trim()) {
      apiKeyKeyword.value = `#${apiKeyId}`
    }
  },
  { immediate: true }
)

watch(
  () => filters.value.account_id,
  (accountId) => {
    if (!accountId) {
      clearPendingAccountSearch()
      accountKeyword.value = ''
      accountResults.value = []
    } else {
      if (!accountKeyword.value.trim()) {
        accountKeyword.value = `#${accountId}`
      }
      if (props.showAccountFilter) {
        advancedOpen.value = true
      }
    }
  },
  { immediate: true }
)

watch(
  () => filters.value.group_id,
  (groupId) => {
    if (groupId && !props.observer) {
      advancedOpen.value = true
    }
  },
  { immediate: true }
)

// 供外部（如用户排行下钻、清理弹窗回显）在程序化设置 ID 后回显选中项文本
const setUserKeyword = (email: string) => {
  clearPendingUserSearch()
  const trimmed = email.trim()
  userKeyword.value = trimmed || (filters.value.user_id ? `#${filters.value.user_id}` : '')
  userResults.value = []
  showUserDropdown.value = false
}

const setApiKeyKeyword = (name: string) => {
  if (apiKeySearchTimeout) clearTimeout(apiKeySearchTimeout)
  const trimmed = name.trim()
  apiKeyKeyword.value = trimmed || (filters.value.api_key_id ? `#${filters.value.api_key_id}` : '')
  apiKeyResults.value = []
  showApiKeyDropdown.value = false
}

const setAccountKeyword = (name: string) => {
  clearPendingAccountSearch()
  const trimmed = name.trim()
  accountKeyword.value = trimmed || (filters.value.account_id ? `#${filters.value.account_id}` : '')
  accountResults.value = []
  showAccountDropdown.value = false
}

const setAdvancedOpen = (open: boolean) => {
  advancedOpen.value = open
}

const clearRequestId = () => {
  filters.value.request_id = ''
  emitQuery()
}

const getUserSearchRevision = () => userSearchSequence
const getAccountSearchRevision = () => accountSearchSequence

// refreshActivePreset re-applies the active quick time-range preset (近24小时
// 等) so query/refresh actions slide a relative window to "now". Returns null
// for a custom range — custom windows stay put.
const refreshActivePreset = (): { startDate: string; endDate: string } | null =>
  dateRangeRef.value?.refreshActivePreset?.() ?? null

const resetToPreset = (presetValue: string): { startDate: string; endDate: string } | null =>
  dateRangeRef.value?.resetToPreset?.(presetValue) ?? null

const getActivePreset = (): string | null =>
  dateRangeRef.value?.getActivePreset?.() ?? null

const syncCommittedRange = (start: string, end: string, preset: string | null) => {
  dateRangeRef.value?.syncCommittedRange?.(start, end, preset)
}

defineExpose({
  getUserSearchRevision,
  getAccountSearchRevision,
  setUserKeyword,
  setApiKeyKeyword,
  setAccountKeyword,
  setAdvancedOpen,
  refreshActivePreset,
  resetToPreset,
  getActivePreset,
  syncCommittedRange,
  advancedOpen
})
</script>

<style scoped>
.usage-filters {
  --usage-ease-out: cubic-bezier(0.23, 1, 0.32, 1);
}

/* 高级区展开：只动 opacity + transform，160ms 强 ease-out；收起不做过渡。 */
.usage-adv-enter-active {
  transition:
    opacity 160ms var(--usage-ease-out),
    transform 160ms var(--usage-ease-out);
}
.usage-adv-enter-from {
  opacity: 0;
  transform: translateY(-4px);
}

/* 按下反馈：scale(0.97)。只给操作条里的按钮和「高级筛选」开关，不碰字段触发器。 */
.usage-filters-press:is(button),
.usage-filters-press :deep(button) {
  transition-property: color, background-color, border-color, transform;
  transition-duration: 160ms;
  transition-timing-function: var(--usage-ease-out);
}
.usage-filters-press:is(button):not(:disabled):active,
.usage-filters-press :deep(button:not(:disabled):active) {
  transform: scale(0.97);
}

@media (prefers-reduced-motion: reduce) {
  .usage-adv-enter-active {
    transition: opacity 120ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
  }
  .usage-adv-enter-from {
    transform: none;
  }
  .usage-filters-press:is(button):not(:disabled):active,
  .usage-filters-press :deep(button:not(:disabled):active) {
    transform: none;
  }
}
</style>
