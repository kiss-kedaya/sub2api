<template>
  <AppLayout>
    <TablePageLayout class="admin-subscriptions-workbench">
      <template #filters>
        <AdminPageHeader
          class="mb-4"
          :title="t('admin.subscriptions.title')"
          :description="t('admin.subscriptions.description')"
        >
          <template #actions>
            <UButton
              icon="i-kubai-plus"
              :label="t('admin.subscriptions.assignSubscription')"
              @click="showAssignModal = true"
            />
          </template>
        </AdminPageHeader>
        <PageToolbar>
          <!-- Fuzzy user search (deleted users included) -> user_id filter -->
          <div ref="filterUserContainerRef" class="relative w-96 max-w-full sm:w-72" data-filter-user-search>
            <UInput
              v-model="filterUserKeyword"
              icon="i-kubai-search"
              class="w-full"
              :placeholder="t('admin.users.searchUsers')"
              @update:model-value="debounceSearchFilterUsers"
              @focus="openFilterUserDropdown"
            >
              <template v-if="selectedFilterUser" #trailing>
                <UButton
                  icon="i-kubai-x"
                  color="neutral"
                  variant="link"
                  size="sm"
                  :title="t('common.clear')"
                  :aria-label="t('common.clear')"
                  @click="clearFilterUser"
                />
              </template>
            </UInput>
            <Teleport :to="filterUserTeleportTarget">
              <div
                v-if="showFilterUserDropdown && (filterUserResults.length > 0 || filterUserKeyword)"
                ref="filterUserDropdownRef"
                data-filter-user-dropdown
                class="fixed z-50 max-h-60 overflow-auto rounded-md bg-default p-1 shadow-lg ring ring-default"
                :style="filterUserDropdownStyle"
              >
                <p v-if="filterUserLoading" class="px-2 py-1.5 text-sm text-muted">{{ t('common.loading') }}</p>
                <p v-else-if="filterUserResults.length === 0 && filterUserKeyword" class="px-2 py-1.5 text-sm text-muted">
                  {{ t('common.noOptionsFound') }}
                </p>
                <UButton
                  v-for="user in filterUserResults"
                  :key="user.id"
                  color="neutral"
                  variant="ghost"
                  block
                  class="justify-start font-normal"
                  @click="selectFilterUser(user)"
                >
                  <span class="truncate text-highlighted">{{ user.email }}</span>
                  <span class="text-xs tabular-nums text-muted">#{{ user.id }}</span>
                </UButton>
              </div>
            </Teleport>
          </div>
          <div class="w-96 max-w-full sm:w-40">
            <Select v-model="filters.status" :options="statusOptions" :placeholder="t('admin.subscriptions.allStatus')" @change="applyFilters" />
          </div>
          <div class="w-96 max-w-full sm:w-48">
            <Select v-model="filters.group_id" :options="groupOptions" :placeholder="t('admin.subscriptions.allGroups')" @change="applyFilters" />
          </div>
          <div class="w-96 max-w-full sm:w-40">
            <Select v-model="filters.platform" :options="platformFilterOptions" :placeholder="t('admin.subscriptions.allPlatforms')" @change="applyFilters" />
          </div>

          <template #right>
            <UButton
              icon="i-kubai-rotate-cw"
              color="neutral"
              variant="outline"
              :loading="loading"
              :title="t('common.refresh')"
              :aria-label="t('common.refresh')"
              @click="loadSubscriptions"
            />
            <UDropdownMenu :items="columnMenuItems" :content="{ align: 'end' }">
              <UButton
                :label="t('admin.subscriptions.displayColumns')"
                trailing-icon="i-kubai-settings"
                color="neutral"
                variant="outline"
                :title="t('admin.subscriptions.displayColumns')"
                :aria-label="t('admin.subscriptions.displayColumns')"
                :ui="{ label: 'hidden md:inline' }"
              />
            </UDropdownMenu>
            <UButton
              icon="i-kubai-circle-help"
              color="neutral"
              variant="outline"
              :title="t('admin.subscriptions.guide.showGuide')"
              :aria-label="t('admin.subscriptions.guide.showGuide')"
              @click="showGuideModal = true"
            />
          </template>
        </PageToolbar>
      </template>

      <!-- Subscriptions Table -->
      <template #table>
        <DataTable
          :columns="columns"
          :data="subscriptions"
          :loading="tableLoading"
          :server-side-sort="true"
          default-sort-key="created_at"
          default-sort-order="desc"
          @sort="handleSort"
        >
          <template #cell-user="{ row }">
            <div class="flex max-w-[13rem] items-center gap-2 xl:max-w-[15rem] 2xl:max-w-[18rem]">
              <UAvatar
                size="sm"
                class="shrink-0"
                :text="userColumnMode === 'email'
                  ? (row.user?.email?.charAt(0).toUpperCase() || '?')
                  : (row.user?.username?.charAt(0).toUpperCase() || '?')"
              />
              <RouterLink
                :to="{ path: '/admin/usage', query: { user_id: row.user_id } }"
                class="min-w-0 truncate rounded-sm font-medium text-highlighted hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
                :title="userColumnMode === 'email'
                  ? (row.user?.email || t('admin.redeem.userPrefix', { id: row.user_id }))
                  : (row.user?.username || t('admin.redeem.userPrefix', { id: row.user_id }))"
              >
                {{ userColumnMode === 'email'
                  ? (row.user?.email || t('admin.redeem.userPrefix', { id: row.user_id }))
                  : (row.user?.username || t('admin.redeem.userPrefix', { id: row.user_id }))
                }}
              </RouterLink>
            </div>
          </template>

          <template #cell-group="{ row }">
            <div v-if="row.group" class="max-w-[11rem] 2xl:max-w-[14rem]">
              <GroupBadge
                class="max-w-full"
                :name="row.group.name"
                :platform="row.group.platform"
                :subscription-type="row.group.subscription_type"
                :rate-multiplier="row.group.rate_multiplier"
                :show-rate="false"
              />
            </div>
            <span v-else class="text-xs text-dimmed">—</span>
          </template>

          <template #cell-usage="{ row }">
            <div
              v-if="row.group?.daily_limit_usd || row.group?.weekly_limit_usd || row.group?.monthly_limit_usd"
              class="flex flex-col items-start gap-1"
            >
              <!-- Daily Usage: crisp single inline row [label] [thin bar] used / limit $ [reset] + HelpTooltip -->
              <HelpTooltip
                v-if="row.group?.daily_limit_usd"
                trigger="hover"
                side="top"
                width-class="w-max max-w-64"
                :open-delay="120"
                :close-delay="100"
                :content="subscriptionWindowTooltip(t('admin.subscriptions.daily'), row.daily_usage_usd, row.group.daily_limit_usd, row.daily_window_start ? formatDailyUsageWindow(row) : undefined)"
                class="!ml-0"
              >
                <template #trigger>
                  <div class="inline-flex items-center gap-1.5 whitespace-nowrap text-[11px] leading-4" data-testid="subscription-quota-daily">
                    <span class="w-12 shrink-0 text-muted">{{ t('admin.subscriptions.daily') }}</span>
                    <div class="h-1.5 w-12 shrink-0 overflow-hidden rounded-full bg-accented xl:w-14">
                      <div
                        :class="[
                          'h-full w-full origin-left rounded-full transition-[transform,background-color] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none',
                          quotaBarClass(row.daily_usage_usd, row.group.daily_limit_usd)
                        ]"
                        :style="{ transform: `scaleX(${quotaRatio(row.daily_usage_usd, row.group.daily_limit_usd)})` }"
                      />
                    </div>
                    <span :class="['shrink-0 font-mono font-medium tabular-nums', quotaTextClass(row.daily_usage_usd, row.group.daily_limit_usd)]">
                      {{ (row.daily_usage_usd ?? 0).toFixed(2) }} / {{ row.group.daily_limit_usd.toFixed(2) }} $
                    </span>
                    <span v-if="row.daily_window_start" class="inline-flex shrink-0 items-center gap-0.5 text-[10px] tabular-nums text-dimmed">
                      <UIcon name="i-kubai-clock" class="size-2.5 shrink-0" aria-hidden="true" />
                      <span>{{ formatDailyUsageWindow(row) }}</span>
                    </span>
                  </div>
                </template>
              </HelpTooltip>

              <!-- Weekly Usage -->
              <HelpTooltip
                v-if="row.group?.weekly_limit_usd"
                trigger="hover"
                side="top"
                width-class="w-max max-w-64"
                :open-delay="120"
                :close-delay="100"
                :content="subscriptionWindowTooltip(t('admin.subscriptions.weekly'), row.weekly_usage_usd, row.group.weekly_limit_usd, row.weekly_window_start ? formatResetTime(row.weekly_window_start, 'weekly') : undefined)"
                class="!ml-0"
              >
                <template #trigger>
                  <div class="inline-flex items-center gap-1.5 whitespace-nowrap text-[11px] leading-4" data-testid="subscription-quota-weekly">
                    <span class="w-12 shrink-0 text-muted">{{ t('admin.subscriptions.weekly') }}</span>
                    <div class="h-1.5 w-12 shrink-0 overflow-hidden rounded-full bg-accented xl:w-14">
                      <div
                        :class="[
                          'h-full w-full origin-left rounded-full transition-[transform,background-color] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none',
                          quotaBarClass(row.weekly_usage_usd, row.group.weekly_limit_usd)
                        ]"
                        :style="{ transform: `scaleX(${quotaRatio(row.weekly_usage_usd, row.group.weekly_limit_usd)})` }"
                      />
                    </div>
                    <span :class="['shrink-0 font-mono font-medium tabular-nums', quotaTextClass(row.weekly_usage_usd, row.group.weekly_limit_usd)]">
                      {{ (row.weekly_usage_usd ?? 0).toFixed(2) }} / {{ row.group.weekly_limit_usd.toFixed(2) }} $
                    </span>
                    <span v-if="row.weekly_window_start" class="inline-flex shrink-0 items-center gap-0.5 text-[10px] tabular-nums text-dimmed">
                      <UIcon name="i-kubai-clock" class="size-2.5 shrink-0" aria-hidden="true" />
                      <span>{{ formatResetTime(row.weekly_window_start, 'weekly') }}</span>
                    </span>
                  </div>
                </template>
              </HelpTooltip>

              <!-- Monthly Usage -->
              <HelpTooltip
                v-if="row.group?.monthly_limit_usd"
                trigger="hover"
                side="top"
                width-class="w-max max-w-64"
                :open-delay="120"
                :close-delay="100"
                :content="subscriptionWindowTooltip(t('admin.subscriptions.monthly'), row.monthly_usage_usd, row.group.monthly_limit_usd, row.monthly_window_start ? formatResetTime(row.monthly_window_start, 'monthly') : undefined)"
                class="!ml-0"
              >
                <template #trigger>
                  <div class="inline-flex items-center gap-1.5 whitespace-nowrap text-[11px] leading-4" data-testid="subscription-quota-monthly">
                    <span class="w-12 shrink-0 text-muted">{{ t('admin.subscriptions.monthly') }}</span>
                    <div class="h-1.5 w-12 shrink-0 overflow-hidden rounded-full bg-accented xl:w-14">
                      <div
                        :class="[
                          'h-full w-full origin-left rounded-full transition-[transform,background-color] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none',
                          quotaBarClass(row.monthly_usage_usd, row.group.monthly_limit_usd)
                        ]"
                        :style="{ transform: `scaleX(${quotaRatio(row.monthly_usage_usd, row.group.monthly_limit_usd)})` }"
                      />
                    </div>
                    <span :class="['shrink-0 font-mono font-medium tabular-nums', quotaTextClass(row.monthly_usage_usd, row.group.monthly_limit_usd)]">
                      {{ (row.monthly_usage_usd ?? 0).toFixed(2) }} / {{ row.group.monthly_limit_usd.toFixed(2) }} $
                    </span>
                    <span v-if="row.monthly_window_start" class="inline-flex shrink-0 items-center gap-0.5 text-[10px] tabular-nums text-dimmed">
                      <UIcon name="i-kubai-clock" class="size-2.5 shrink-0" aria-hidden="true" />
                      <span>{{ formatResetTime(row.monthly_window_start, 'monthly') }}</span>
                    </span>
                  </div>
                </template>
              </HelpTooltip>
            </div>
            <span
              v-else
              class="text-xs text-dimmed"
              :title="t('admin.subscriptions.unlimited')"
              :aria-label="t('admin.subscriptions.unlimited')"
            >—</span>
          </template>

          <template #cell-expires_at="{ value }">
            <div
              v-if="value"
              class="flex flex-col leading-tight tabular-nums"
              :title="formatDateTimeToMinute(value)"
            >
              <span class="whitespace-nowrap text-xs font-medium" :class="isExpiringSoon(value) ? 'text-warning' : 'text-default'">
                {{ splitFormattedDateTime(formatDateTimeToMinute(value)).date }}
              </span>
              <span class="whitespace-nowrap text-[11px] text-dimmed">
                {{ splitFormattedDateTime(formatDateTimeToMinute(value)).time }}
                <template
                  v-for="remainingExpiry in [formatRemainingExpiry(value)]"
                  :key="remainingExpiry ?? 'expired'"
                >
                  <span v-if="remainingExpiry" class="ml-1 text-muted">· {{ remainingExpiry }}</span>
                </template>
              </span>
            </div>
            <span
              v-else
              class="text-xs text-dimmed"
              :title="t('admin.subscriptions.noExpiration')"
              :aria-label="t('admin.subscriptions.noExpiration')"
            >—</span>
          </template>

          <template #cell-status="{ value }">
            <UBadge
              variant="subtle"
              class="h-[22px] whitespace-nowrap rounded-md px-2 py-0.5 text-[11px] font-medium leading-4"
              :color="value === 'active' ? 'success' : value === 'expired' ? 'warning' : 'error'"
              :label="t(`admin.subscriptions.status.${value}`)"
            />
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center gap-0.5">
              <AdminRowAction v-if="row.status === 'active' || row.status === 'expired'" @click="handleExtend(row)" :label="t('admin.subscriptions.adjust')" icon="calendar" />
              <UDropdownMenu v-if="row.status === 'active'" :items="rowMenuItems(row)" :content="{ align: 'end' }">
                <UButton
                  icon="i-kubai-more-vertical"
                  color="neutral"
                  variant="ghost"
                  size="sm"
                  :title="t('common.more')"
                  :aria-label="t('common.more')"
                />
              </UDropdownMenu>
              <AdminRowAction v-if="row.status === 'revoked'" @click="handleRestore(row)" :label="t('admin.subscriptions.restore')" icon="refresh" tone="success" />
            </div>
          </template>

          <template #empty>
            <EmptyState
              :title="t('admin.subscriptions.noSubscriptionsYet')"
              :description="t('admin.subscriptions.assignFirstSubscription')"
              :action-text="t('admin.subscriptions.assignSubscription')"
              @action="showAssignModal = true"
            />
          </template>
        </DataTable>
      </template>

      <!-- Pagination -->
      <template #pagination>
      <Pagination
        v-if="pagination.total > 0"
        :page="pagination.page"
        :total="pagination.total"
        :page-size="pagination.page_size"
        @update:page="handlePageChange"
        @update:pageSize="handlePageSizeChange"
      />
      </template>
    </TablePageLayout>

    <!-- Assign Subscription Modal -->
    <BaseDialog
      :show="showAssignModal"
      :title="t('admin.subscriptions.assignSubscription')"
      width="normal"
      @close="closeAssignModal"
    >
      <UForm id="assign-subscription-form" class="space-y-4" @submit="handleAssignSubscription">
        <UFormField :label="t('admin.subscriptions.form.user')">
          <div ref="assignUserContainerRef" class="relative" data-assign-user-search>
            <UInput
              v-model="userSearchKeyword"
              class="w-full"
              :placeholder="t('admin.usage.searchUserPlaceholder')"
              @update:model-value="debounceSearchUsers"
              @focus="openUserDropdown"
            >
              <template v-if="selectedUser" #trailing>
                <UButton
                  icon="i-kubai-x"
                  color="neutral"
                  variant="link"
                  size="sm"
                  :title="t('common.clear')"
                  :aria-label="t('common.clear')"
                  @click="clearUserSelection"
                />
              </template>
            </UInput>
            <Teleport :to="assignUserTeleportTarget">
              <div
                v-if="showUserDropdown && (userSearchResults.length > 0 || userSearchKeyword)"
                ref="assignUserDropdownRef"
                data-assign-user-dropdown
                class="fixed z-50 max-h-60 overflow-auto rounded-md bg-default p-1 shadow-lg ring ring-default"
                :style="assignUserDropdownStyle"
              >
                <p v-if="userSearchLoading" class="px-2 py-1.5 text-sm text-muted">{{ t('common.loading') }}</p>
                <p v-else-if="userSearchResults.length === 0 && userSearchKeyword" class="px-2 py-1.5 text-sm text-muted">
                  {{ t('common.noOptionsFound') }}
                </p>
                <UButton
                  v-for="user in userSearchResults"
                  :key="user.id"
                  color="neutral"
                  variant="ghost"
                  block
                  class="justify-start font-normal"
                  @click="selectUser(user)"
                >
                  <span class="truncate text-highlighted">{{ user.email }}</span>
                  <span class="text-xs tabular-nums text-muted">#{{ user.id }}</span>
                </UButton>
              </div>
            </Teleport>
          </div>
        </UFormField>
        <HintFormField :label="t('admin.subscriptions.form.group')" :hint="t('admin.subscriptions.groupHint')">
          <Select
            v-model="assignForm.group_id"
            :options="subscriptionGroupOptions"
            :placeholder="t('admin.subscriptions.selectGroup')"
          >
            <template #selected="{ option }">
              <GroupBadge
                v-if="option"
                :name="(option as unknown as GroupOption).label"
                :platform="(option as unknown as GroupOption).platform"
                :subscription-type="(option as unknown as GroupOption).subscriptionType"
                :rate-multiplier="(option as unknown as GroupOption).rate"
              />
              <span v-else class="text-dimmed">{{ t('admin.subscriptions.selectGroup') }}</span>
            </template>
            <template #option="{ option, selected }">
              <GroupOptionItem
                :name="(option as unknown as GroupOption).label"
                :platform="(option as unknown as GroupOption).platform"
                :subscription-type="(option as unknown as GroupOption).subscriptionType"
                :rate-multiplier="(option as unknown as GroupOption).rate"
                :description="(option as unknown as GroupOption).description"
                :selected="selected"
              />
            </template>
          </Select>
        </HintFormField>
        <HintFormField :label="t('admin.subscriptions.form.validityDays')" :hint="t('admin.subscriptions.validityHint')">
          <UInput v-model.number="assignForm.validity_days" type="number" min="1" class="w-full" />
        </HintFormField>
      </UForm>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeAssignModal" />
          <UButton
            type="submit"
            form="assign-subscription-form"
            :loading="submitting"
            :label="submitting ? t('admin.subscriptions.assigning') : t('admin.subscriptions.assign')"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Adjust Subscription Modal -->
    <BaseDialog
      :show="showExtendModal"
      :title="t('admin.subscriptions.adjustSubscription')"
      width="narrow"
      @close="closeExtendModal"
    >
      <UForm
        v-if="extendingSubscription"
        id="extend-subscription-form"
        class="space-y-4"
        @submit="handleExtendSubscription"
      >
        <div class="space-y-1 rounded-md bg-elevated/50 px-3 py-2.5 text-sm text-muted">
          <p>
            {{ t('admin.subscriptions.adjustingFor') }}
            <span class="font-medium text-highlighted">{{ extendingSubscription.user?.email }}</span>
          </p>
          <p>
            {{ t('admin.subscriptions.currentExpiration') }}:
            <span class="font-medium text-highlighted">
              {{
                extendingSubscription.expires_at
                  ? formatDateTimeToMinute(extendingSubscription.expires_at)
                  : t('admin.subscriptions.noExpiration')
              }}
            </span>
          </p>
          <p v-if="extendingSubscription.expires_at">
            {{ t('admin.subscriptions.remainingDays') }}:
            <span class="font-medium text-highlighted">
              {{ getDaysRemaining(extendingSubscription.expires_at) ?? 0 }}
            </span>
          </p>
        </div>
        <HintFormField :label="t('admin.subscriptions.form.adjustDays')" :hint="t('admin.subscriptions.adjustHint')" required>
          <UInput
            v-model.number="extendForm.days"
            type="number"
            required
            class="w-full"
            :placeholder="t('admin.subscriptions.adjustDaysPlaceholder')"
          />
        </HintFormField>
      </UForm>
      <template #footer>
        <div v-if="extendingSubscription" class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeExtendModal" />
          <UButton
            type="submit"
            form="extend-subscription-form"
            :loading="submitting"
            :label="submitting ? t('admin.subscriptions.adjusting') : t('admin.subscriptions.adjust')"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Revoke Confirmation Dialog -->
    <ConfirmDialog
      :show="showRevokeDialog"
      :title="t('admin.subscriptions.revokeSubscription')"
      :message="t('admin.subscriptions.revokeConfirm', { user: revokingSubscription?.user?.email })"
      :confirm-text="t('admin.subscriptions.revoke')"
      :cancel-text="t('common.cancel')"
      :danger="true"
      @confirm="confirmRevoke"
      @cancel="showRevokeDialog = false"
    />

    <!-- Restore Confirmation Dialog -->
    <ConfirmDialog
      :show="showRestoreDialog"
      :title="t('admin.subscriptions.restoreSubscription')"
      :message="t('admin.subscriptions.restoreConfirm', { user: restoringSubscription?.user?.email })"
      :confirm-text="t('admin.subscriptions.restore')"
      :cancel-text="t('common.cancel')"
      @confirm="confirmRestore"
      @cancel="showRestoreDialog = false"
    />

    <!-- Reset Quota Confirmation Dialog -->
    <ConfirmDialog
      :show="showResetQuotaConfirm"
      :title="t('admin.subscriptions.resetQuotaTitle')"
      :message="t('admin.subscriptions.resetQuotaConfirm', { user: resettingSubscription?.user?.email })"
      :confirm-text="t('admin.subscriptions.resetQuota')"
      :cancel-text="t('common.cancel')"
      @confirm="confirmResetQuota"
      @cancel="showResetQuotaConfirm = false"
    />
    <!-- Subscription Guide -->
    <BaseDialog
      :show="showGuideModal"
      :title="t('admin.subscriptions.guide.title')"
      :help="t('admin.subscriptions.guide.tip')"
      help-width-class="w-72"
      width="wide"
      close-on-click-outside
      @close="showGuideModal = false"
    >
      <div class="space-y-5 text-sm">
        <p class="text-muted">{{ t('admin.subscriptions.guide.subtitle') }}</p>
        <section v-for="step in guideSteps" :key="step.n" class="space-y-2">
          <h4 class="flex items-center gap-2 font-semibold text-highlighted">
            <UBadge :label="String(step.n)" color="primary" variant="soft" size="sm" class="size-5 justify-center rounded-full" />
            {{ step.title }}
          </h4>
          <ol v-if="step.lines.length" class="ml-7 list-decimal space-y-1 text-default">
            <li v-for="line in step.lines" :key="line">{{ line }}</li>
          </ol>
          <UButton
            v-if="step.n === 1"
            to="/admin/groups"
            variant="link"
            color="primary"
            trailing-icon="i-kubai-arrow-right"
            class="ml-7 px-0"
            :label="t('admin.subscriptions.guide.step1.link')"
            @click="showGuideModal = false"
          />
          <dl v-if="step.n === 3" class="ml-7 divide-y divide-default border-y border-default">
            <div v-for="row in guideActionRows" :key="row.action" class="grid grid-cols-[6rem_1fr] gap-3 py-2">
              <dt class="font-medium text-highlighted">{{ row.action }}</dt>
              <dd class="text-muted">{{ row.desc }}</dd>
            </div>
          </dl>
        </section>
      </div>
      <template #footer>
        <div class="flex justify-end">
          <UButton :label="t('common.close')" @click="showGuideModal = false" />
        </div>
      </template>
    </BaseDialog>

    <!-- 订阅权益（分配/延期/撤销/恢复/重置额度）走 step-up 2FA 弹窗 -->
    <TotpStepUpDialog :controller="stepUp" />
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, reactive, computed, nextTick, watch, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DropdownMenuItem } from '@nuxt/ui'
import { useAppStore } from '@/stores/app'
import { adminAPI } from '@/api/admin'
import type { AdminUser, UserSubscription, Group, GroupPlatform, SubscriptionType } from '@/types'
import type { SimpleUser } from '@/api/admin/usage'
import type { Column } from '@/components/common/types'
import { formatDateTimeToMinute, splitFormattedDateTime } from '@/utils/format'
import { getPersistedPageSize } from '@/composables/usePersistedPageSize'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { getViewCache, getViewCacheGeneration, invalidateViewCache, isViewCacheGenerationCurrent, setViewCache } from '@/utils/viewCache'
import { isStepUpBlocked, isStepUpCancelled, stepUpBlockReason, useStepUp } from '@/composables/useStepUp'
import AppLayout from '@/components/layout/AppLayout.vue'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Pagination from '@/components/common/Pagination.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Select from '@/components/common/Select.vue'
import GroupBadge from '@/components/common/GroupBadge.vue'
import GroupOptionItem from '@/components/common/GroupOptionItem.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import {
  getRemainingDurationParts,
  getRemainingExpiryDuration,
  resolveDailyQuotaWindowDisplay,
  type RemainingDurationParts
} from '@/utils/subscriptionQuota'
import { GROUP_PLATFORM_OPTIONS } from '@/constants/platforms'

const { t } = useI18n()
const appStore = useAppStore()
const stepUp = useStepUp()

// 订阅分配/延期/撤销/恢复/重置额度直接改变用户可用权益（等同资金操作），
// 后端要求 step-up 2FA。命中 403 STEP_UP_REQUIRED 时弹码并重试一次；取消时提示未执行。
async function withStepUp<T>(action: () => Promise<T>): Promise<T | undefined> {
  try {
    return await stepUp.run(action)
  } catch (error: any) {
    if (isStepUpCancelled(error)) {
      appStore.showInfo(t('stepUp.cancelled'))
      return undefined
    }
    if (isStepUpBlocked(error)) {
      appStore.showError(
        stepUpBlockReason(error) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
          ? t('stepUp.adminApiKeyForbidden')
          : t('stepUp.notEnabled')
      )
      return undefined
    }
    throw error
  }
}

interface GroupOption {
  value: number
  label: string
  description: string | null
  platform: GroupPlatform
  subscriptionType: SubscriptionType
  rate: number
}

// Guide modal state
const showGuideModal = ref(false)

const guideActionRows = computed(() => [
  { action: t('admin.subscriptions.guide.actions.adjust'), desc: t('admin.subscriptions.guide.actions.adjustDesc') },
  { action: t('admin.subscriptions.guide.actions.resetQuota'), desc: t('admin.subscriptions.guide.actions.resetQuotaDesc') },
  { action: t('admin.subscriptions.guide.actions.revoke'), desc: t('admin.subscriptions.guide.actions.revokeDesc') }
])

// Guide steps: step 1 also links to the groups page, step 3 lists the row actions.
const guideSteps = computed(() => [
  {
    n: 1,
    title: t('admin.subscriptions.guide.step1.title'),
    lines: [t('admin.subscriptions.guide.step1.line1'), t('admin.subscriptions.guide.step1.line2'), t('admin.subscriptions.guide.step1.line3')]
  },
  {
    n: 2,
    title: t('admin.subscriptions.guide.step2.title'),
    lines: [t('admin.subscriptions.guide.step2.line1'), t('admin.subscriptions.guide.step2.line2'), t('admin.subscriptions.guide.step2.line3')]
  },
  { n: 3, title: t('admin.subscriptions.guide.step3.title'), lines: [] as string[] }
])

// User column display mode: 'email' or 'username'
const userColumnMode = ref<'email' | 'username'>('email')
const USER_COLUMN_MODE_KEY = 'subscription-user-column-mode'

const loadUserColumnMode = () => {
  try {
    const saved = localStorage.getItem(USER_COLUMN_MODE_KEY)
    if (saved === 'email' || saved === 'username') {
      userColumnMode.value = saved
    }
  } catch (e) {
    console.error('Failed to load user column mode:', e)
  }
}

const saveUserColumnMode = () => {
  try {
    localStorage.setItem(USER_COLUMN_MODE_KEY, userColumnMode.value)
  } catch (e) {
    console.error('Failed to save user column mode:', e)
  }
}

const setUserColumnMode = (mode: 'email' | 'username') => {
  userColumnMode.value = mode
  saveUserColumnMode()
}

// All available columns
const allColumns = computed<Column[]>(() => [
  {
    key: 'user',
    label: userColumnMode.value === 'email'
      ? t('admin.subscriptions.columns.user')
      : t('admin.users.columns.username'),
    sortable: false
  },
  { key: 'group', label: t('admin.subscriptions.columns.group'), sortable: false },
  { key: 'usage', label: t('admin.subscriptions.columns.usage'), sortable: false },
  { key: 'expires_at', label: t('admin.subscriptions.columns.expires'), sortable: true },
  { key: 'status', label: t('admin.subscriptions.columns.status'), sortable: true },
  { key: 'actions', label: t('admin.subscriptions.columns.actions'), sortable: false }
])

// Columns that can be toggled (exclude user and actions which are always visible)
const toggleableColumns = computed(() =>
  allColumns.value.filter(col => col.key !== 'user' && col.key !== 'actions')
)

// Hidden columns set
const hiddenColumns = reactive<Set<string>>(new Set())

// Default hidden columns
const DEFAULT_HIDDEN_COLUMNS: string[] = []

// localStorage key
const HIDDEN_COLUMNS_KEY = 'subscription-hidden-columns'

// Load saved column settings
const loadSavedColumns = () => {
  try {
    const saved = localStorage.getItem(HIDDEN_COLUMNS_KEY)
    if (saved) {
      const parsed = JSON.parse(saved) as string[]
      parsed.forEach(key => hiddenColumns.add(key))
    } else {
      DEFAULT_HIDDEN_COLUMNS.forEach(key => hiddenColumns.add(key))
    }
  } catch (e) {
    console.error('Failed to load saved columns:', e)
    DEFAULT_HIDDEN_COLUMNS.forEach(key => hiddenColumns.add(key))
  }
}

// Save column settings to localStorage
const saveColumnsToStorage = () => {
  try {
    localStorage.setItem(HIDDEN_COLUMNS_KEY, JSON.stringify([...hiddenColumns]))
  } catch (e) {
    console.error('Failed to save columns:', e)
  }
}

// Toggle column visibility
const toggleColumn = (key: string) => {
  if (hiddenColumns.has(key)) {
    hiddenColumns.delete(key)
  } else {
    hiddenColumns.add(key)
  }
  saveColumnsToStorage()
}

// Check if column is visible
const isColumnVisible = (key: string) => !hiddenColumns.has(key)

// Filtered columns for display
const columns = computed<Column[]>(() =>
  allColumns.value.filter(col =>
    col.key === 'user' || col.key === 'actions' || !hiddenColumns.has(col.key)
  )
)

// "显示列" menu: user column mode (email / username), then the toggleable columns.
// onSelect keeps the menu open so several columns can be switched in one go.
const keepMenuOpen = (e: Event) => e.preventDefault()
const columnMenuItems = computed<DropdownMenuItem[][]>(() => [
  [
    { type: 'label', label: t('admin.subscriptions.columns.user') },
    {
      type: 'checkbox',
      label: t('admin.users.columns.email'),
      checked: userColumnMode.value === 'email',
      onUpdateChecked: () => setUserColumnMode('email'),
      onSelect: keepMenuOpen
    },
    {
      type: 'checkbox',
      label: t('admin.users.columns.username'),
      checked: userColumnMode.value === 'username',
      onUpdateChecked: () => setUserColumnMode('username'),
      onSelect: keepMenuOpen
    }
  ],
  toggleableColumns.value.map((col) => ({
    type: 'checkbox' as const,
    label: col.label,
    checked: isColumnVisible(col.key),
    onUpdateChecked: () => toggleColumn(col.key),
    onSelect: keepMenuOpen
  }))
])

// Row "…" menu for active subscriptions (adjust stays a visible icon button).
const rowMenuItems = (row: UserSubscription): DropdownMenuItem[][] => [[
  {
    label: t('admin.subscriptions.resetQuota'),
    icon: 'i-kubai-rotate-ccw',
    disabled: resettingQuota.value && resettingSubscription.value?.id === row.id,
    onSelect: () => handleResetQuota(row)
  },
  {
    label: t('admin.subscriptions.revoke'),
    icon: 'i-kubai-ban',
    color: 'error',
    onSelect: () => handleRevoke(row)
  }
]]

// Filter options
const statusOptions = computed(() => [
  { value: '', label: t('admin.subscriptions.allStatus'), icon: 'i-kubai-layers' },
  { value: 'active', label: t('admin.subscriptions.status.active'), icon: 'i-kubai-circle-check', iconClass: 'text-emerald-500' },
  { value: 'expired', label: t('admin.subscriptions.status.expired'), icon: 'i-kubai-calendar-off' },
  { value: 'revoked', label: t('admin.subscriptions.status.revoked'), icon: 'i-kubai-ban', iconClass: 'text-error' }
])

interface AdminSubscriptionsInitCache {
  items: UserSubscription[]
  total: number
  pages: number
  pageSize: number
  status?: string
  sortBy: string
  sortOrder: 'asc' | 'desc'
}

const SUBSCRIPTIONS_CACHE_KEY = 'admin:subscriptions:init'

const subscriptions = ref<UserSubscription[]>([])
const groups = ref<Group[]>([])
const loading = ref(false)
const hasLoadedOnce = ref(false)
const tableLoading = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => hasLoadedOnce.value || subscriptions.value.length > 0
})
let abortController: AbortController | null = null

// Toolbar user filter (fuzzy search -> select user_id)
const filterUserKeyword = ref('')
const filterUserResults = ref<SimpleUser[]>([])
const filterUserLoading = ref(false)
const showFilterUserDropdown = ref(false)
const selectedFilterUser = ref<SimpleUser | null>(null)
const filterUserContainerRef = ref<HTMLElement | null>(null)
const filterUserDropdownRef = ref<HTMLElement | null>(null)
const filterUserDropdownStyle = ref<Record<string, string>>({})
const filterUserTeleportTarget = ref<string | HTMLElement>('body')
let filterUserSearchTimeout: ReturnType<typeof setTimeout> | null = null

// User search state
const userSearchKeyword = ref('')
const userSearchResults = ref<AdminUser[]>([])
const userSearchLoading = ref(false)
const showUserDropdown = ref(false)
const selectedUser = ref<AdminUser | null>(null)
const assignUserContainerRef = ref<HTMLElement | null>(null)
const assignUserDropdownRef = ref<HTMLElement | null>(null)
const assignUserDropdownStyle = ref<Record<string, string>>({})
const assignUserTeleportTarget = ref<string | HTMLElement>('body')
let userSearchTimeout: ReturnType<typeof setTimeout> | null = null

const MAX_USER_DROPDOWN_HEIGHT = 240

const resolvePortalTarget = (el: HTMLElement | null): string | HTMLElement =>
  el?.closest('.base-dialog')?.querySelector<HTMLElement>('[data-base-dialog-portal]') ?? 'body'

const computeUserDropdownStyle = (
  container: HTMLElement | null,
  dropdown: HTMLElement | null,
): Record<string, string> => {
  const rect = container?.getBoundingClientRect()
  if (!rect) return {}
  const padding = 8
  const gap = 4
  const width = Math.min(Math.max(rect.width, 200), window.innerWidth - padding * 2)
  const left = Math.min(
    Math.max(rect.left, padding),
    Math.max(padding, window.innerWidth - width - padding),
  )
  const measuredHeight = dropdown?.offsetHeight || MAX_USER_DROPDOWN_HEIGHT
  const spaceBelow = window.innerHeight - padding - (rect.bottom + gap)
  const spaceAbove = rect.top - gap - padding
  const flipAbove = spaceBelow < measuredHeight && spaceAbove > spaceBelow
  if (flipAbove) {
    const maxHeight = Math.max(80, Math.min(MAX_USER_DROPDOWN_HEIGHT, spaceAbove))
    return {
      top: 'auto',
      bottom: `${window.innerHeight - (rect.top - gap)}px`,
      left: `${left}px`,
      width: `${width}px`,
      maxHeight: `${maxHeight}px`,
      transformOrigin: 'bottom left',
    }
  }
  const maxHeight = Math.max(80, Math.min(MAX_USER_DROPDOWN_HEIGHT, spaceBelow))
  return {
    top: `${Math.max(padding, rect.bottom + gap)}px`,
    bottom: 'auto',
    left: `${left}px`,
    width: `${width}px`,
    maxHeight: `${maxHeight}px`,
    transformOrigin: 'top left',
  }
}

const updateFilterUserDropdownPosition = () => {
  if (!showFilterUserDropdown.value) return
  filterUserTeleportTarget.value = resolvePortalTarget(filterUserContainerRef.value)
  filterUserDropdownStyle.value = computeUserDropdownStyle(
    filterUserContainerRef.value,
    filterUserDropdownRef.value,
  )
}

const updateAssignUserDropdownPosition = () => {
  if (!showUserDropdown.value) return
  assignUserTeleportTarget.value = resolvePortalTarget(assignUserContainerRef.value)
  assignUserDropdownStyle.value = computeUserDropdownStyle(
    assignUserContainerRef.value,
    assignUserDropdownRef.value,
  )
}

const updateAllOpenUserDropdowns = () => {
  updateFilterUserDropdownPosition()
  updateAssignUserDropdownPosition()
}

const openFilterUserDropdown = () => {
  showFilterUserDropdown.value = true
  updateFilterUserDropdownPosition()
  void nextTick(updateFilterUserDropdownPosition)
}

const openUserDropdown = () => {
  showUserDropdown.value = true
  updateAssignUserDropdownPosition()
  void nextTick(updateAssignUserDropdownPosition)
}

watch(
  [showFilterUserDropdown, () => filterUserResults.value.length, filterUserLoading, filterUserKeyword],
  ([open]) => {
    if (!open) return
    updateFilterUserDropdownPosition()
    void nextTick(updateFilterUserDropdownPosition)
  },
)

watch(
  [showUserDropdown, () => userSearchResults.value.length, userSearchLoading, userSearchKeyword],
  ([open]) => {
    if (!open) return
    updateAssignUserDropdownPosition()
    void nextTick(updateAssignUserDropdownPosition)
  },
)

const filters = reactive({
  status: 'active',
  group_id: '',
  platform: '',
  user_id: null as number | null
})

// Sorting state
const sortState = reactive({
  sort_by: 'created_at',
  sort_order: 'desc' as 'asc' | 'desc'
})

const pagination = reactive({
  page: 1,
  page_size: getPersistedPageSize(),
  total: 0,
  pages: 0
})

const showAssignModal = ref(false)
const showExtendModal = ref(false)
const showRevokeDialog = ref(false)
const showRestoreDialog = ref(false)
const showResetQuotaConfirm = ref(false)
const submitting = ref(false)
const resettingSubscription = ref<UserSubscription | null>(null)
const resettingQuota = ref(false)
const extendingSubscription = ref<UserSubscription | null>(null)
const revokingSubscription = ref<UserSubscription | null>(null)
const restoringSubscription = ref<UserSubscription | null>(null)

const assignForm = reactive({
  user_id: null as number | null,
  group_id: null as number | null,
  validity_days: 30
})

const extendForm = reactive({
  days: 30
})

// Group options for filter (all groups)
const groupOptions = computed(() => [
  { value: '', label: t('admin.subscriptions.allGroups'), icon: 'i-kubai-layers' },
  ...groups.value.map((g) => ({ value: g.id.toString(), label: g.name, platformIcon: g.platform }))
])

const platformFilterOptions = computed(() => [
  { value: '', label: t('admin.subscriptions.allPlatforms'), icon: 'i-kubai-layers' },
  ...GROUP_PLATFORM_OPTIONS
])

// Group options for assign (only subscription type groups)
const subscriptionGroupOptions = computed(() =>
  groups.value
    .filter((g) => g.subscription_type === 'subscription' && g.status === 'active')
    .map((g) => ({
      value: g.id,
      label: g.name,
      description: g.description,
      platform: g.platform,
      subscriptionType: g.subscription_type,
      rate: g.rate_multiplier
    }))
)

const applyFilters = () => {
  pagination.page = 1
  loadSubscriptions()
}

const isDefaultSubscriptionsQuery = () => (
  pagination.page === 1 &&
  filters.status === 'active' &&
  !filters.group_id &&
  !filters.platform &&
  !filters.user_id
)

const fetchSubscriptions = async (silent = false) => {
  if (abortController) {
    abortController.abort()
  }
  const requestController = new AbortController()
  abortController = requestController
  const { signal } = requestController
  const cacheGen = getViewCacheGeneration()
  const isSilent = silent === true && hasLoadedOnce.value
  if (!isSilent) {
    loading.value = true
  }
  try {
    const response = await adminAPI.subscriptions.list(
      pagination.page,
      pagination.page_size,
      {
        status: (filters.status as any) || undefined,
        group_id: filters.group_id ? parseInt(filters.group_id) : undefined,
        platform: filters.platform || undefined,
        user_id: filters.user_id || undefined,
        sort_by: sortState.sort_by,
        sort_order: sortState.sort_order
      },
      {
        signal
      }
    )
    if (signal.aborted || abortController !== requestController || !isViewCacheGenerationCurrent(cacheGen)) return
    subscriptions.value = response.items
    pagination.total = response.total
    pagination.pages = response.pages
    hasLoadedOnce.value = true
    if (isDefaultSubscriptionsQuery()) {
      setViewCache<AdminSubscriptionsInitCache>(SUBSCRIPTIONS_CACHE_KEY, {
        items: response.items,
        total: response.total,
        pages: response.pages,
        pageSize: pagination.page_size,
        status: filters.status,
        sortBy: sortState.sort_by,
        sortOrder: sortState.sort_order
      }, { generation: cacheGen })
    }
  } catch (error: any) {
    if (signal.aborted || error?.name === 'AbortError' || error?.code === 'ERR_CANCELED') {
      return
    }
    if (!isSilent) {
      appStore.showError(t('admin.subscriptions.failedToLoad'))
    }
    console.error('Error loading subscriptions:', error)
  } finally {
    if (abortController === requestController) {
      loading.value = false
      abortController = null
    }
  }
}

const loadSubscriptions = () => fetchSubscriptions(false)

const loadGroups = async () => {
  try {
    groups.value = await adminAPI.groups.getAll()
  } catch (error) {
    console.error('Error loading groups:', error)
  }
}

// Toolbar user filter search with debounce
const debounceSearchFilterUsers = () => {
  if (filterUserSearchTimeout) {
    clearTimeout(filterUserSearchTimeout)
  }
  filterUserSearchTimeout = setTimeout(searchFilterUsers, 300)
}

const searchFilterUsers = async () => {
  const keyword = filterUserKeyword.value.trim()

  // Clear active user filter if user modified the search keyword
  if (selectedFilterUser.value && keyword !== selectedFilterUser.value.email) {
    selectedFilterUser.value = null
    filters.user_id = null
    applyFilters()
  }

  if (!keyword) {
    filterUserResults.value = []
    return
  }

  filterUserLoading.value = true
  try {
    filterUserResults.value = await adminAPI.usage.searchUsers(keyword)
  } catch (error) {
    console.error('Failed to search users:', error)
    filterUserResults.value = []
  } finally {
    filterUserLoading.value = false
  }
}

const selectFilterUser = (user: SimpleUser) => {
  selectedFilterUser.value = user
  filterUserKeyword.value = user.email
  showFilterUserDropdown.value = false
  filters.user_id = user.id
  applyFilters()
}

const clearFilterUser = () => {
  selectedFilterUser.value = null
  filterUserKeyword.value = ''
  filterUserResults.value = []
  showFilterUserDropdown.value = false
  filters.user_id = null
  applyFilters()
}

// User search with debounce
const debounceSearchUsers = () => {
  // Invalidate the assignment target before the debounced search runs.
  if (selectedUser.value && userSearchKeyword.value.trim() !== selectedUser.value.email) {
    selectedUser.value = null
    assignForm.user_id = null
  }
  if (userSearchTimeout) {
    clearTimeout(userSearchTimeout)
  }
  userSearchTimeout = setTimeout(searchUsers, 300)
}

const searchUsers = async () => {
  const keyword = userSearchKeyword.value.trim()

  if (!keyword) {
    userSearchResults.value = []
    return
  }

  userSearchLoading.value = true
  try {
    const result = await adminAPI.users.list(1, 30, {
      search: keyword, sort_by: 'email', sort_order: 'asc'
    })
    userSearchResults.value = result.items
  } catch (error) {
    console.error('Failed to search users:', error)
    userSearchResults.value = []
  } finally {
    userSearchLoading.value = false
  }
}

const selectUser = (user: AdminUser) => {
  selectedUser.value = user
  userSearchKeyword.value = user.email
  showUserDropdown.value = false
  assignForm.user_id = user.id
}

const clearUserSelection = () => {
  selectedUser.value = null
  userSearchKeyword.value = ''
  userSearchResults.value = []
  assignForm.user_id = null
}

const handlePageChange = (page: number) => {
  pagination.page = page
  loadSubscriptions()
}

const handlePageSizeChange = (pageSize: number) => {
  pagination.page_size = pageSize
  pagination.page = 1
  loadSubscriptions()
}

const handleSort = (key: string, order: 'asc' | 'desc') => {
  sortState.sort_by = key
  sortState.sort_order = order
  pagination.page = 1
  loadSubscriptions()
}

const closeAssignModal = () => {
  showAssignModal.value = false
  assignForm.user_id = null
  assignForm.group_id = null
  assignForm.validity_days = 30
  // Clear user search state
  selectedUser.value = null
  userSearchKeyword.value = ''
  userSearchResults.value = []
  showUserDropdown.value = false
}

const handleAssignSubscription = async () => {
  if (!assignForm.user_id) {
    appStore.showError(t('admin.subscriptions.pleaseSelectUser'))
    return
  }
  if (!assignForm.group_id) {
    appStore.showError(t('admin.subscriptions.pleaseSelectGroup'))
    return
  }
  if (!assignForm.validity_days || assignForm.validity_days < 1) {
    appStore.showError(t('admin.subscriptions.validityDaysRequired'))
    return
  }
  const userId = assignForm.user_id
  const groupId = assignForm.group_id
  const validityDays = assignForm.validity_days

  submitting.value = true
  try {
    const assigned = await withStepUp(() =>
      adminAPI.subscriptions.assign({
        user_id: userId,
        group_id: groupId,
        validity_days: validityDays
      })
    )
    if (!assigned) return
    invalidateViewCache('admin:subscriptions')
    appStore.showSuccess(t('admin.subscriptions.subscriptionAssigned'))
    closeAssignModal()
    loadSubscriptions()
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.subscriptions.failedToAssign'))
    console.error('Error assigning subscription:', error)
  } finally {
    submitting.value = false
  }
}

const handleExtend = (subscription: UserSubscription) => {
  extendingSubscription.value = subscription
  extendForm.days = 30
  showExtendModal.value = true
}

const closeExtendModal = () => {
  showExtendModal.value = false
  extendingSubscription.value = null
}

const handleExtendSubscription = async () => {
  if (!extendingSubscription.value) return

  // 前端验证：调整后的过期时间必须在未来
  if (extendingSubscription.value.expires_at) {
    const expiresAt = new Date(extendingSubscription.value.expires_at)
    const newExpiresAt = new Date(expiresAt.getTime() + extendForm.days * 24 * 60 * 60 * 1000)
    if (newExpiresAt <= new Date()) {
      appStore.showError(t('admin.subscriptions.adjustWouldExpire'))
      return
    }
  }

  submitting.value = true
  try {
    const adjusted = await withStepUp(() =>
      adminAPI.subscriptions.extend(extendingSubscription.value!.id, {
        days: extendForm.days
      })
    )
    if (!adjusted) return
    invalidateViewCache('admin:subscriptions')
    appStore.showSuccess(t('admin.subscriptions.subscriptionAdjusted'))
    closeExtendModal()
    loadSubscriptions()
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.subscriptions.failedToAdjust'))
    console.error('Error adjusting subscription:', error)
  } finally {
    submitting.value = false
  }
}

const handleRevoke = (subscription: UserSubscription) => {
  revokingSubscription.value = subscription
  showRevokeDialog.value = true
}

const confirmRevoke = async () => {
  if (!revokingSubscription.value) return
  const target = revokingSubscription.value

  try {
    const revoked = await withStepUp(() => adminAPI.subscriptions.revoke(target.id))
    if (!revoked) return
    invalidateViewCache('admin:subscriptions')
    appStore.showSuccess(t('admin.subscriptions.subscriptionRevoked'))
    showRevokeDialog.value = false
    revokingSubscription.value = null
    loadSubscriptions()
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.subscriptions.failedToRevoke'))
    console.error('Error revoking subscription:', error)
  }
}

const handleRestore = (subscription: UserSubscription) => {
  restoringSubscription.value = subscription
  showRestoreDialog.value = true
}

const confirmRestore = async () => {
  if (!restoringSubscription.value) return
  const target = restoringSubscription.value

  try {
    const restored = await withStepUp(() => adminAPI.subscriptions.restore(target.id))
    if (!restored) return
    invalidateViewCache('admin:subscriptions')
    appStore.showSuccess(t('admin.subscriptions.subscriptionRestored'))
    showRestoreDialog.value = false
    restoringSubscription.value = null
    loadSubscriptions()
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.subscriptions.failedToRestore'))
    console.error('Error restoring subscription:', error)
  }
}

const handleResetQuota = (subscription: UserSubscription) => {
  resettingSubscription.value = subscription
  showResetQuotaConfirm.value = true
}

const confirmResetQuota = async () => {
  if (!resettingSubscription.value) return
  if (resettingQuota.value) return
  resettingQuota.value = true
  try {
    const reset = await withStepUp(() =>
      adminAPI.subscriptions.resetQuota(resettingSubscription.value!.id, { daily: true, weekly: true, monthly: true })
    )
    if (!reset) return
    invalidateViewCache('admin:subscriptions')
    appStore.showSuccess(t('admin.subscriptions.quotaResetSuccess'))
    showResetQuotaConfirm.value = false
    resettingSubscription.value = null
    await loadSubscriptions()
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.subscriptions.failedToResetQuota'))
    console.error('Error resetting quota:', error)
  } finally {
    resettingQuota.value = false
  }
}

// Helper functions
const getDaysRemaining = (expiresAt: string): number | null => {
  const now = new Date()
  const expires = new Date(expiresAt)
  const diff = expires.getTime() - now.getTime()
  if (diff < 0) return null
  return Math.ceil(diff / (1000 * 60 * 60 * 24))
}

const formatRemainingExpiry = (expiresAt: string): string | null => {
  const duration = getRemainingExpiryDuration(expiresAt)
  if (!duration) return null
  if (duration.unit === 'days') {
    return t('admin.subscriptions.daysRemaining', { days: duration.days })
  }
  if (duration.hours) {
    return t('admin.subscriptions.hoursMinutesRemaining', {
      hours: duration.hours,
      minutes: duration.minutes
    })
  }
  return t('admin.subscriptions.minutesRemaining', { minutes: duration.minutes })
}

const isExpiringSoon = (expiresAt: string): boolean => {
  const days = getDaysRemaining(expiresAt)
  return days !== null && days <= 7
}

const quotaRatio = (used: number | null | undefined, limit: number | null | undefined): number => {
  if (!limit || limit <= 0) return 0
  return Math.min(Math.max((used ?? 0) / limit, 0), 1)
}

const quotaBarClass = (used: number | null | undefined, limit: number | null | undefined): string => {
  if (!limit || limit <= 0) return 'bg-primary'
  const ratio = (used ?? 0) / limit
  if (ratio >= 0.9) return 'bg-error'
  if (ratio >= 0.7) return 'bg-warning'
  return 'bg-primary'
}

const quotaTextClass = (used: number | null | undefined, limit: number | null | undefined): string => {
  if (!limit || limit <= 0) return 'text-muted'
  const ratio = (used ?? 0) / limit
  if (ratio >= 0.9) return 'text-error'
  if (ratio >= 0.7) return 'text-warning'
  return 'text-highlighted'
}

const subscriptionWindowTooltip = (
  label: string,
  used: number | null | undefined,
  limit: number | null | undefined,
  resetText?: string
): string => {
  const safeUsed = Number(used ?? 0)
  const safeLimit = Number(limit ?? 0)
  const pct = safeLimit > 0 ? Math.min(999, (safeUsed / safeLimit) * 100).toFixed(1) : '0.0'
  const base = `${label}: $${safeUsed.toFixed(2)} / $${safeLimit.toFixed(2)} (${pct}%)`
  return resetText ? `${base} · ${resetText}` : base
}

const formatResetDuration = (parts: RemainingDurationParts): string => {
  if (parts.days > 0) {
    return t('admin.subscriptions.resetInDaysHours', { days: parts.days, hours: parts.hours })
  }

  if (parts.hours > 0) {
    return t('admin.subscriptions.resetInHoursMinutes', { hours: parts.hours, minutes: parts.minutes })
  }

  return t('admin.subscriptions.resetInMinutes', { minutes: parts.minutes })
}

const formatQuotaEndDuration = (parts: RemainingDurationParts): string => {
  if (parts.days > 0) {
    return t('admin.subscriptions.quotaEndsInDaysHours', { days: parts.days, hours: parts.hours })
  }

  if (parts.hours > 0) {
    return t('admin.subscriptions.quotaEndsInHoursMinutes', { hours: parts.hours, minutes: parts.minutes })
  }

  return t('admin.subscriptions.quotaEndsInMinutes', { minutes: parts.minutes })
}

const formatDailyUsageWindow = (subscription: UserSubscription): string => {
  const display = resolveDailyQuotaWindowDisplay(subscription)
  if (!display) return t('admin.subscriptions.windowNotActive')

  const parts = getRemainingDurationParts(display.targetAt)
  if (!parts) return t('admin.subscriptions.windowNotActive')

  return display.kind === 'quotaEnds'
    ? formatQuotaEndDuration(parts)
    : formatResetDuration(parts)
}

// Format reset time based on window start and period type
const formatResetTime = (windowStart: string | null, period: 'daily' | 'weekly' | 'monthly'): string => {
  if (!windowStart) return t('admin.subscriptions.windowNotActive')

  const start = new Date(windowStart)
  const now = new Date()

  // Calculate reset time based on period
  let resetTime: Date
  switch (period) {
    case 'daily':
      resetTime = new Date(start.getTime() + 24 * 60 * 60 * 1000)
      break
    case 'weekly':
      resetTime = new Date(start.getTime() + 7 * 24 * 60 * 60 * 1000)
      break
    case 'monthly':
      resetTime = new Date(start.getTime() + 30 * 24 * 60 * 60 * 1000)
      break
  }

  const parts = getRemainingDurationParts(resetTime, now)

  return parts ? formatResetDuration(parts) : t('admin.subscriptions.windowNotActive')
}

// Handle click outside to close dropdowns
const handleClickOutside = (event: MouseEvent) => {
  const target = event.target as HTMLElement | null
  if (!target?.closest) return
  if (!target.closest('[data-assign-user-search]') && !target.closest('[data-assign-user-dropdown]')) {
    showUserDropdown.value = false
  }
  if (!target.closest('[data-filter-user-search]') && !target.closest('[data-filter-user-dropdown]')) {
    showFilterUserDropdown.value = false
  }
}

const cachedInitialSubscriptions = getViewCache<AdminSubscriptionsInitCache>(SUBSCRIPTIONS_CACHE_KEY)
if (
  cachedInitialSubscriptions &&
  cachedInitialSubscriptions.pageSize === pagination.page_size &&
  (cachedInitialSubscriptions.status ?? 'active') === filters.status &&
  cachedInitialSubscriptions.sortBy === sortState.sort_by &&
  cachedInitialSubscriptions.sortOrder === sortState.sort_order
) {
  subscriptions.value = cachedInitialSubscriptions.items
  pagination.total = cachedInitialSubscriptions.total
  pagination.pages = cachedInitialSubscriptions.pages
  hasLoadedOnce.value = true
}

onMounted(() => {
  loadUserColumnMode()
  loadSavedColumns()
  void fetchSubscriptions(hasLoadedOnce.value)
  loadGroups()
  document.addEventListener('click', handleClickOutside)
  window.addEventListener('resize', updateAllOpenUserDropdowns)
  window.addEventListener('scroll', updateAllOpenUserDropdowns, true)
})

onUnmounted(() => {
  document.removeEventListener('click', handleClickOutside)
  window.removeEventListener('resize', updateAllOpenUserDropdowns)
  window.removeEventListener('scroll', updateAllOpenUserDropdowns, true)
  if (filterUserSearchTimeout) {
    clearTimeout(filterUserSearchTimeout)
  }
  if (userSearchTimeout) {
    clearTimeout(userSearchTimeout)
  }
})
</script>

<style scoped>
/* Compact, zero-overflow desktop table density for /admin/subscriptions at 1440px & 1920px. */
@layer components {
  @media (min-width: 768px) {
    .admin-subscriptions-workbench :deep([data-data-table] thead > tr > th) {
      padding-inline: 0.5rem !important;
      font-size: 0.75rem !important;
    }
    .admin-subscriptions-workbench :deep([data-data-table] tbody > tr > td) {
      padding-inline: 0.5rem !important;
      padding-block: 0.625rem !important;
    }
    .admin-subscriptions-workbench :deep([data-data-table] tr > :first-child) {
      padding-inline-start: 0.75rem !important;
    }
    .admin-subscriptions-workbench :deep([data-data-table] tr > :last-child) {
      padding-inline-end: 0.75rem !important;
    }
  }
  @media (min-width: 1536px) {
    .admin-subscriptions-workbench :deep([data-data-table] thead > tr > th) {
      padding-inline: 0.75rem !important;
      font-size: 0.8125rem !important;
    }
    .admin-subscriptions-workbench :deep([data-data-table] tbody > tr > td) {
      padding-inline: 0.75rem !important;
      padding-block: 0.75rem !important;
    }
    .admin-subscriptions-workbench :deep([data-data-table] tr > :first-child) {
      padding-inline-start: 1rem !important;
    }
    .admin-subscriptions-workbench :deep([data-data-table] tr > :last-child) {
      padding-inline-end: 1rem !important;
    }
  }
}
</style>
