<template>
  <AppLayout>
    <div :class="['signal-payment mx-auto w-full', activeTab === 'rechargeCenter' ? 'max-w-[1440px]' : 'max-w-5xl']">
      <!-- 密钥轮换门禁：后端对 /payment/orders* 全部返回 403 KEY_ROTATION_REQUIRED -->
      <template v-if="keyRotationRequired">
        <KeyRotationGateNotice :status="keyRotationStatus" />
      </template>
      <template v-else>
        <KeyRotationRiskAckBanner v-if="riskAckActive" :status="keyRotationStatus" class="mb-4" />
        <TwoFactorSuggestionBanner
          v-if="paymentPhase === 'select'"
          storage-key="payment"
          class="mb-4"
        />
        <UserPageHeader v-if="paymentPhase === 'select' && !selectedPlan" flush :title="t('nav.buySubscription')">
          <template #actions>
            <UButton to="/billing" color="neutral" variant="outline" icon="i-kubai-receipt">{{ t('payment.orders.title') }}</UButton>
          </template>
        </UserPageHeader>
        <RechargeMethodNav
          v-if="paymentPhase === 'select' && !selectedPlan"
          active="payment"
          :payment-enabled="paymentMethodEnabled"
          :crypto-enabled="cryptoMethodEnabled"
          :redeem-enabled="redeemMethodEnabled"
        />
        <div
          v-if="showTeamBillingNote && paymentPhase === 'select' && !selectedPlan"
          class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-default bg-elevated/40 px-3.5 py-2 text-xs text-muted"
          data-test="payment-team-billing-hint"
        >
          <span class="inline-flex items-center gap-2">
            <UIcon name="i-kubai-users-round" class="size-4 shrink-0 text-primary" aria-hidden="true" />
            {{ t('teams.adapters.fundTeamHint') }}
          </span>
          <router-link :to="teamBillingTarget" class="inline-flex items-center gap-1 font-medium text-primary hover:underline">
            {{ t('teams.adapters.goToTeamBilling') }}
            <span aria-hidden="true">→</span>
          </router-link>
        </div>
        <div
          v-if="showSkeleton"
          class="space-y-4 py-2"
          role="status"
          aria-busy="true"
          :aria-label="t('common.loading')"
          data-testid="payment-skeleton"
        >
          <div class="pay-layout">
            <div class="h-96 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60 ring ring-default"></div>
            <div class="h-80 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60 ring ring-default"></div>
          </div>
        </div>
        <div
          v-else-if="loading && !hasLoadedOnce"
          class="min-h-64"
          aria-busy="true"
        />
        <template v-else>
        <!-- Tab Switcher (hide during payment and subscription confirm) -->
        <div v-if="tabs.length > 1 && paymentPhase === 'select' && !selectedPlan" class="flex items-center gap-1">
          <ConsoleTabs
            id="payment-view" class="signal-payment-tabs min-w-0 flex-1" :label="t('payment.title')"
            :model-value="activeTab" :items="tabs"
            :reorderable="isAdmin"
            :default-key="defaultTab"
            :default-label="t('payment.tabAdmin.defaultBadge')"
            :set-default-label="t('payment.tabAdmin.setDefault')"
            @reorder="onTabsReorder"
            @set-default="onSetDefaultTab"
            @update:model-value="onSelectPaymentTab"
          />
          <span v-if="isAdmin" class="shrink-0" data-test="payment-tabs-admin-hint">
            <HelpTooltip trigger="auto" :content="t('payment.tabAdmin.dragHint')" :aria-label="t('payment.tabAdmin.dragHint')" />
          </span>
        </div>
        <!-- Payment in progress (shared by recharge and subscription) -->
        <template v-if="paymentPhase === 'paying'">
          <PaymentStatusPanel
            :order-id="paymentState.orderId"
            :amount="paymentState.amount"
            :pay-amount="paymentState.payAmount"
            :qr-code="paymentState.qrCode"
            :expires-at="paymentState.expiresAt"
            :payment-type="paymentState.paymentType"
            :pay-url="paymentState.payUrl"
            :order-type="paymentState.orderType"
            :currency="paymentState.currency || selectedCurrency"
            :out-trade-no="paymentState.outTradeNo"
            :mobile-alipay-deep-link="paymentState.alipayMobilePrecreateDeepLink"
            @done="onPaymentDone"
            @success="onPaymentSuccess"
            @settled="onPaymentSettled"
          />
        </template>
        <!-- Tab content (select phase) -->
        <template v-else>
          <!-- Top-up Tab -->
          <section v-if="activeTab === 'recharge'" id="payment-view-panel-recharge"
            class="signal-payment-flow" role="tabpanel" :aria-labelledby="tabs.length > 1 ? 'payment-view-tab-recharge' : undefined" :aria-label="tabs.length <= 1 ? t('payment.tabTopUp') : undefined" tabindex="0">
            <div v-if="checkout.balance_disabled || enabledMethods.length === 0" class="pay-card pay-empty rounded-lg">
              <UIcon name="i-kubai-wallet" class="mx-auto mb-3 size-8 text-dimmed" />
              <p class="text-sm text-muted">{{ t('payment.notAvailable') }}</p>
              <div
                v-if="!checkout.balance_disabled && (cryptoMethodEnabled || redeemMethodEnabled)"
                class="mt-4 flex flex-wrap items-center justify-center gap-2"
                data-test="payment-alternative-ctas"
              >
                <UButton
                  v-if="cryptoMethodEnabled"
                  to="/deposit"
                  color="primary"
                  variant="soft"
                  icon="i-kubai-wallet"
                  class="max-sm:min-h-11"
                >
                  {{ t('billing.rechargeChannels.usdtTitle') }}
                </UButton>
                <UButton
                  v-if="redeemMethodEnabled"
                  to="/redeem"
                  color="neutral"
                  variant="outline"
                  icon="i-kubai-gift"
                  class="max-sm:min-h-11"
                >
                  {{ t('billing.rechargeChannels.redeemTitle') }}
                </UButton>
              </div>
            </div>
            <div v-else class="pay-layout">
              <div class="pay-card pay-fields rounded-lg">
                <section class="pay-section">
                  <h2 class="pay-section__title">{{ t('payment.amountLabel') }}</h2>
                  <AmountInput
                    v-model="amount"
                    :amounts="[10, 20, 50, 100, 200, 500, 1000, 2000, 5000]"
                    :min="globalMinAmount"
                    :max="globalMaxAmount"
                    :currency="selectedCurrency"
                  />
                  <div class="min-h-6 pt-2" aria-live="polite">
                    <p v-if="amountError" role="alert" class="pay-warning !mt-0">{{ amountError }}</p>
                  </div>
                </section>
                <section v-if="enabledMethods.length >= 1" class="pay-section">
                  <h2 class="pay-section__title">{{ t('payment.paymentMethod') }}</h2>
                  <PaymentMethodSelector
                    :methods="methodOptions"
                    :selected="selectedMethod"
                    @select="selectedMethod = $event"
                  />
                </section>
              </div>
              <aside class="pay-card pay-summary rounded-lg">
                <div class="pay-summary__account">
                  <div class="min-w-0">
                    <p class="pay-kicker">{{ t('payment.rechargeAccount') }}</p>
                    <p class="pay-summary__name">{{ user?.username || '' }}</p>
                  </div>
                  <div class="pay-summary__balance">
                    <span>{{ t('payment.currentBalance') }}</span>
                    <strong>${{ user?.balance?.toFixed(2) || '0.00' }}</strong>
                  </div>
                </div>
                <div class="pay-summary__total">
                  <span>{{ t('payment.actualPay') }}</span>
                  <strong>{{ formatSelectedPaymentAmount(totalAmount) }}</strong>
                </div>
                <div class="pay-summary__rows">
                  <div v-if="selectedMethod"><span>{{ t('payment.paymentMethod') }}</span><strong>{{ selectedMethodLabel }}</strong></div>
                  <div>
                    <span>{{ t('payment.paymentAmount') }}</span>
                    <strong>{{ formatSelectedPaymentAmount(validAmount) }}</strong>
                  </div>
                  <div v-if="feeRate > 0">
                    <span>{{ t('payment.fee') }} ({{ feeRate }}%)</span>
                    <strong>{{ formatSelectedPaymentAmount(feeAmount) }}</strong>
                  </div>
                  <div v-if="balanceRechargeMultiplier !== 1">
                    <span>{{ t('payment.creditedBalance') }}</span>
                    <strong>${{ creditedAmount.toFixed(2) }}</strong>
                  </div>
                </div>
                <p v-if="balanceRechargeMultiplier !== 1" class="pay-rate-note">
                  {{ t('payment.rechargeRatePreview', { currency: selectedCurrency, usd: balanceRechargeMultiplier.toFixed(2) }) }}
                </p>
                <div class="pay-action">
                <span class="pay-action__mobile-total"><small>{{ t('payment.actualPay') }}</small><strong>{{ formatSelectedPaymentAmount(totalAmount) }}</strong></span>
                <UButton
                  :class="['pay-submit w-full justify-center py-3 text-base font-medium', paymentButtonClass]"
                  :loading="submitting"
                  :disabled="!canSubmit || submitting"
                  @click="handleSubmitRecharge"
                >
                  <span v-if="submitting">{{ t('common.processing') }}</span>
                  <span v-else>{{ t('payment.createOrder') }} <span class="pay-submit__amount">{{ formatSelectedPaymentAmount(totalAmount) }}</span></span>
                </UButton>
                </div>
              </aside>
            </div>
          </section>
          <!-- Recharge Center Tab: reuse the configured custom payment center instead of subscriptions -->
          <section v-else-if="activeTab === 'rechargeCenter' && rechargeCenterEnabled" id="payment-view-panel-rechargeCenter"
            role="tabpanel" :aria-labelledby="tabs.length > 1 ? 'payment-view-tab-rechargeCenter' : undefined" :aria-label="tabs.length <= 1 ? t('payment.rechargeCenterTitle') : undefined" tabindex="0">
            <div ref="rechargeCenterFrameRef" class="pay-card recharge-center-shell rounded-lg">
              <div class="recharge-center-toolbar">
                <div>
                  <p class="text-sm font-semibold text-highlighted">{{ t('payment.rechargeCenterTitle') }}</p>
                  <p class="mt-1 text-xs text-amber-700 dark:text-amber-300">{{ t('payment.rechargeCenterNetworkHint') }}</p>
                </div>
                <div v-if="rechargeCenterUrl" class="flex flex-wrap items-center gap-2">
                  <UButton
                    color="neutral"
                    variant="outline"
                    size="sm"
                    :icon="isRechargeCenterFullscreen ? 'i-kubai-minimize' : 'i-kubai-maximize'"
                    class="signal-tool-button rounded-md"
                    :aria-label="isRechargeCenterFullscreen ? t('payment.rechargeCenterExitFullscreen') : t('payment.rechargeCenterFullscreen')"
                    @click="toggleRechargeCenterFullscreen"
                  >
                    {{ isRechargeCenterFullscreen ? t('payment.rechargeCenterExitFullscreen') : t('payment.rechargeCenterFullscreen') }}
                  </UButton>
                  <a
                    :href="rechargeCenterUrl"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="signal-tool-button rounded-md"
                  >
                    <UIcon name="i-kubai-external-link" class="size-4" aria-hidden="true" />
                    {{ t('payment.rechargeCenterOpen') }}
                  </a>
                </div>
              </div>
              <div
                v-if="rechargeCenterItems.length > 1"
                class="recharge-center-channels"
                role="group"
                :aria-label="t('payment.rechargeCenterTitle')"
              >
                <UButton
                  v-for="(channel, idx) in rechargeCenterItems"
                  :key="channel.id || idx"
                  color="neutral"
                  variant="ghost"
                  size="sm"
                  :data-recharge-channel-id="channel.id || String(idx)"
                  :aria-pressed="(channel.id || String(idx)) === activeRechargeCenterKey"
                  :class="[
                    'recharge-center-channel-btn',
                    (channel.id || String(idx)) === activeRechargeCenterKey
                      ? 'recharge-center-channel-btn--active'
                      : '',
                  ]"
                  @click="selectedRechargeCenterId = channel.id || String(idx)"
                >
                  {{ channel.label || t('payment.rechargeCenterTitle') }}
                </UButton>
              </div>
              <div v-if="rechargeCenterUrl && rechargeCenterFailed" class="recharge-center-fallback" role="status">
                <p class="text-base font-semibold text-highlighted">{{ t('payment.rechargeCenterNetworkTitle') }}</p>
                <p class="mt-2 text-sm text-muted">{{ t('payment.rechargeCenterNetworkBody') }}</p>
                <a
                  :href="rechargeCenterUrl"
                  target="_blank"
                  rel="noopener noreferrer"
                  class="signal-tool-button mt-4 rounded-md"
                >
                  <UIcon name="i-kubai-external-link" class="size-4" aria-hidden="true" />
                  {{ t('payment.rechargeCenterOpen') }}
                </a>
              </div>
              <div v-if="rechargeCenterUrl" class="recharge-center-frame">
                <iframe
                  :key="rechargeCenterUrl"
                  ref="rechargeCenterIframeRef"
                  :src="rechargeCenterUrl"
                  :title="t('payment.rechargeCenterTitle')"
                  class="h-[clamp(520px,calc(100dvh-210px),1080px)] min-h-[480px] w-full rounded-md border border-default bg-default sm:min-h-[640px]"
                  sandbox="allow-scripts allow-forms allow-same-origin allow-popups allow-popups-to-escape-sandbox"
                  allow="payment *"
                  allowfullscreen
                  @load="onRechargeCenterLoad"
                  @error="onRechargeCenterError"
                ></iframe>
              </div>
              <div v-else class="px-5 py-16 text-center text-sm text-muted">
                {{ t('payment.rechargeCenterUnavailable') }}
              </div>
            </div>
          </section>
          <!-- Legacy subscription flow kept for compatibility with existing order recovery links. -->
          <template v-else-if="activeTab === 'subscription' && subscriptionTabAllowed">
            <!-- Subscription confirm (inline, replaces plan list) -->
            <template v-if="selectedPlan">
              <div class="pay-card rounded-lg p-5">
                <!-- Header: platform badge + plan name -->
                <div class="mb-3 flex flex-wrap items-center gap-2">
                  <span :class="['rounded-md border px-2 py-0.5 text-xs font-medium', planBadgeClass]">
                    {{ platformLabel(selectedPlan.group_platform || '') }}
                  </span>
                  <h3 class="min-w-0 wrap-anywhere text-lg font-semibold text-highlighted">{{ selectedPlan.name }}</h3>
                </div>
                <!-- Price -->
                <div class="flex items-baseline gap-2">
                  <span v-if="selectedPlan.original_price" class="text-sm tabular-nums text-dimmed line-through">
                    {{ formatSelectedSubscriptionPaymentAmount(selectedPlan.original_price) }}
                  </span>
                  <span :class="['text-3xl font-bold tabular-nums', planTextClass]">{{ formatSelectedSubscriptionPaymentAmount(selectedPlan.price) }}</span>
                  <span class="text-sm text-muted">/ {{ planValiditySuffix }}</span>
                </div>
                <!-- Description -->
                <p v-if="selectedPlan.description" class="mt-2 text-sm leading-relaxed text-muted">
                  {{ selectedPlan.description }}
                </p>
                <!-- Rate + Limits grid -->
                <div class="mt-4 grid grid-cols-2 gap-3 border-t border-default pt-4">
                  <div>
                    <span class="text-xs text-muted">{{ t('payment.planCard.rate') }}</span>
                    <div class="flex items-baseline">
                      <span :class="['text-lg font-bold tabular-nums', planTextClass]">×{{ selectedPlan.rate_multiplier ?? 1 }}</span>
                    </div>
                  </div>
                  <div v-if="planHasPeakRate(selectedPlan)">
                    <span class="text-xs text-muted">{{ t('payment.planCard.peakRate') }}</span>
                    <div class="text-sm font-semibold tabular-nums text-amber-700 dark:text-amber-300">
                      {{ planPeakRateLabel(selectedPlan) }}
                    </div>
                  </div>
                  <div v-if="selectedPlan.daily_limit_usd != null">
                    <span class="text-xs text-muted">{{ t('payment.planCard.dailyLimit') }}</span>
                    <div class="text-lg font-semibold tabular-nums text-highlighted">${{ selectedPlan.daily_limit_usd }}</div>
                  </div>
                  <div v-if="selectedPlan.weekly_limit_usd != null">
                    <span class="text-xs text-muted">{{ t('payment.planCard.weeklyLimit') }}</span>
                    <div class="text-lg font-semibold tabular-nums text-highlighted">${{ selectedPlan.weekly_limit_usd }}</div>
                  </div>
                  <div v-if="selectedPlan.monthly_limit_usd != null">
                    <span class="text-xs text-muted">{{ t('payment.planCard.monthlyLimit') }}</span>
                    <div class="text-lg font-semibold tabular-nums text-highlighted">${{ selectedPlan.monthly_limit_usd }}</div>
                  </div>
                  <div v-if="selectedPlan.daily_limit_usd == null && selectedPlan.weekly_limit_usd == null && selectedPlan.monthly_limit_usd == null">
                    <span class="text-xs text-muted">{{ t('payment.planCard.quota') }}</span>
                    <div class="text-lg font-semibold text-highlighted">{{ t('payment.planCard.unlimited') }}</div>
                  </div>
                </div>
              </div>
              <div v-if="enabledMethods.length >= 1" class="pay-card rounded-lg p-5">
                <PaymentMethodSelector
                  :methods="subMethodOptions"
                  :selected="selectedMethod"
                  @select="selectedMethod = $event"
                />
              </div>
              <div v-if="feeRate > 0 && selectedPlan.price > 0" class="pay-card rounded-lg p-5">
                <div class="space-y-2 text-sm">
                  <div class="flex justify-between">
                    <span class="text-muted">{{ t('payment.amountLabel') }}</span>
                    <span class="tabular-nums text-highlighted">{{ formatSelectedPaymentAmount(subPaymentAmount) }}</span>
                  </div>
                  <div class="flex justify-between">
                    <span class="text-muted">{{ t('payment.fee') }} ({{ feeRate }}%)</span>
                    <span class="tabular-nums text-highlighted">{{ formatSelectedPaymentAmount(subFeeAmount) }}</span>
                  </div>
                  <div class="flex justify-between border-t border-default pt-2">
                    <span class="font-medium text-default">{{ t('payment.actualPay') }}</span>
                    <span class="text-lg font-bold tabular-nums text-primary-600 dark:text-primary-400">{{ formatSelectedPaymentAmount(subTotalAmount) }}</span>
                  </div>
                </div>
              </div>
              <UButton
                :class="['pay-submit w-full justify-center py-3 text-base font-medium', paymentButtonClass]"
                :loading="submitting"
                :disabled="!canSubmitSubscription || submitting"
                @click="confirmSubscribe"
              >
                {{ submitting ? t('common.processing') : `${t('payment.createOrder')} ${formatSelectedPaymentAmount(subTotalAmount)}` }}
              </UButton>
              <UButton color="neutral" variant="outline" class="w-full justify-center" @click="selectedPlan = null">{{ t('common.cancel') }}</UButton>
            </template>
            <!-- Plan list -->
            <template v-else>
              <div v-if="checkout.plans.length === 0" class="pay-card rounded-lg py-16 text-center">
                <UIcon name="i-kubai-gift" class="mx-auto mb-3 size-10 text-dimmed" />
                <p class="text-sm text-muted">{{ t('payment.noPlans') }}</p>
                <div
                  v-if="cryptoMethodEnabled || redeemMethodEnabled"
                  class="mt-4 flex flex-wrap items-center justify-center gap-2"
                >
                  <UButton
                    v-if="cryptoMethodEnabled"
                    to="/deposit"
                    color="primary"
                    variant="soft"
                    icon="i-kubai-wallet"
                    class="max-sm:min-h-11"
                  >
                    {{ t('billing.rechargeChannels.usdtTitle') }}
                  </UButton>
                  <UButton
                    v-if="redeemMethodEnabled"
                    to="/redeem"
                    color="neutral"
                    variant="outline"
                    icon="i-kubai-gift"
                    class="max-sm:min-h-11"
                  >
                    {{ t('billing.rechargeChannels.redeemTitle') }}
                  </UButton>
                </div>
              </div>
              <div v-else :class="planGridClass">
                <SubscriptionPlanCard v-for="plan in checkout.plans" :key="plan.id" :plan="plan" :active-subscriptions="activeSubscriptions" @select="selectPlan" />
              </div>
              <!-- Active subscriptions (compact, below plan list) -->
              <div v-if="activeSubscriptions.length > 0">
                <p class="mb-2 text-xs font-medium text-muted">{{ t('payment.activeSubscription') }}</p>
                <div class="space-y-2">
                  <div v-for="sub in activeSubscriptions" :key="sub.id"
                    class="pay-card flex items-center gap-3 rounded-lg px-3 py-2">
                    <div :class="['h-6 w-1 shrink-0 rounded-full', platformAccentBarClass(sub.group?.platform || '')]" />
                    <div class="min-w-0 flex-1">
                      <div class="flex items-center gap-1.5">
                        <span class="truncate text-xs font-semibold text-highlighted">{{ sub.group?.name || t('payment.groupFallback', { id: sub.group_id }) }}</span>
                        <span :class="['shrink-0 rounded-full px-1.5 py-0.5 text-[9px] font-medium', platformBadgeLightClass(sub.group?.platform || '')]">{{ platformLabel(sub.group?.platform || '') }}</span>
                      </div>
                      <div class="flex flex-wrap gap-x-3 text-[11px] tabular-nums text-muted">
                        <span>{{ t('payment.planCard.rate') }}: ×{{ sub.group?.rate_multiplier ?? 1 }}</span>
                        <span v-if="subscriptionHasPeakRate(sub)">{{ t('payment.planCard.peakRate') }}: {{ subscriptionPeakRateLabel(sub) }}</span>
                        <span v-if="sub.group?.daily_limit_usd == null && sub.group?.weekly_limit_usd == null && sub.group?.monthly_limit_usd == null">{{ t('payment.planCard.quota') }}: {{ t('payment.planCard.unlimited') }}</span>
                        <span v-if="sub.expires_at">{{ t('userSubscriptions.daysRemaining', { days: getDaysRemaining(sub.expires_at) }) }}</span>
                        <span v-else>{{ t('userSubscriptions.noExpiration') }}</span>
                      </div>
                    </div>
                    <UBadge color="success" variant="subtle" size="xs" class="shrink-0">{{ t('userSubscriptions.status.active') }}</UBadge>
                  </div>
                </div>
              </div>
            </template>
          </template>
        </template>
        <div v-if="(checkout.help_text || checkout.help_image_url) && paymentPhase === 'select' && !selectedPlan" class="pay-card rounded-lg p-4 sm:p-5">
          <div class="flex flex-col items-center gap-3">
            <UButton
              v-if="checkout.help_image_url"
              variant="ghost"
              color="neutral"
              class="block h-auto cursor-zoom-in rounded-lg p-0"
              :aria-label="t('batchImage.imagePreview.title')"
              @click="previewImage = checkout.help_image_url"
            >
              <img :src="checkout.help_image_url" alt=""
                class="h-40 max-w-full rounded-md object-contain transition-opacity [@media(hover:hover)_and_(pointer:fine)]:hover:opacity-80" />
            </UButton>
            <div v-if="checkout.help_text" class="markdown-body w-full overflow-x-auto wrap-break-word" v-html="renderedHelpText"></div>
          </div>
        </div>
        </template>
      </template>
    </div>
    <!-- Renewal Plan Selection Modal -->
    <BaseDialog
      :show="showRenewalModal"
      :title="t('payment.selectPlan')"
      width="normal"
      :close-on-click-outside="true"
      @close="closeRenewalModal"
    >
      <div class="space-y-4">
        <SubscriptionPlanCard v-for="plan in renewalPlans" :key="plan.id" :plan="plan" :active-subscriptions="activeSubscriptions" @select="selectPlanFromModal" />
      </div>
    </BaseDialog>
    <!-- Image Preview Overlay -->
    <BaseDialog
      :show="!!previewImage"
      :title="t('batchImage.imagePreview.title')"
      width="extra-wide"
      :close-on-click-outside="true"
      @close="previewImage = ''"
    >
      <div class="flex items-center justify-center rounded-lg bg-muted p-4">
        <img v-if="previewImage" :src="previewImage" alt="" class="max-h-[75dvh] max-w-full rounded-xl object-contain" />
      </div>
    </BaseDialog>
  </AppLayout>
    <TotpStepUpDialog :controller="stepUp" />
</template>

<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { marked } from 'marked'
import { sanitizeMarkdownHtml } from '@/utils/sanitize'
import '@/styles/announcement-markdown.css'
import { useRoute, useRouter } from 'vue-router'
import { getActivePinia } from 'pinia'
import { useAuthStore } from '@/stores/auth'
import { usePaymentStore } from '@/stores/payment'
import { useSubscriptionStore } from '@/stores/subscriptions'
import { useTeamsStore } from '@/stores/teams'
import { useAppStore } from '@/stores'
import { paymentAPI } from '@/api/payment'
import { extractApiErrorMessage, extractI18nErrorMessage } from '@/utils/apiError'
import { isMobileDevice } from '@/utils/device'
import { hasPeakRate, formatPeakRateWindow, serverTimezoneLabel, type PeakRateFields } from '@/utils/peak-rate'
import type { SubscriptionPlan, CheckoutInfoResponse, CreateOrderResult, OrderType } from '@/types/payment'
import AppLayout from '@/components/layout/AppLayout.vue'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import AmountInput from '@/components/payment/AmountInput.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import ConsoleTabs from '@/components/common/ConsoleTabs.vue'
import RechargeMethodNav from '@/components/payment/RechargeMethodNav.vue'
import PaymentMethodSelector from '@/components/payment/PaymentMethodSelector.vue'
import { METHOD_ORDER, getPaymentPopupFeatures, isBuiltInAlipayMethod, isBuiltInWxpayMethod } from '@/components/payment/providerConfig'
import {
  PAYMENT_RECOVERY_STORAGE_KEY,
  buildCreateOrderPayload,
  clearPaymentRecoverySnapshot,
  decidePaymentLaunch,
  isSameOriginPaymentUrl,
  sanitizePaymentPayUrl,
  getVisibleMethods,
  normalizeVisibleMethod,
  readPaymentRecoverySnapshot,
  type PaymentRecoverySnapshot,
  writePaymentRecoverySnapshot,
} from '@/components/payment/paymentFlow'
import { platformAccentBarClass, platformBadgeLightClass, platformBadgeClass, platformTextClass, platformLabel } from '@/utils/platformColors'
import SubscriptionPlanCard from '@/components/payment/SubscriptionPlanCard.vue'
import PaymentStatusPanel from '@/components/payment/PaymentStatusPanel.vue'
import { DEFAULT_PAYMENT_CURRENCY, formatPaymentAmount, normalizePaymentCurrency } from '@/components/payment/currency'
import { planValiditySuffix as validitySuffixOf } from '@/components/payment/validity'
import type { PaymentMethodOption } from '@/components/payment/PaymentMethodSelector.vue'
import { buildPaymentErrorToastMessage, describePaymentScenarioError } from './paymentUx'
import { buildEmbeddedUrl, detectTheme } from '@/utils/embedded-url'
import { isEmbeddableRechargeCenterUrl, resolveRechargeCenterItems } from '@/utils/rechargeCenter'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import KeyRotationGateNotice from '@/components/user/KeyRotationGateNotice.vue'
import KeyRotationRiskAckBanner from '@/components/user/KeyRotationRiskAckBanner.vue'
import { isKeyRotationRequiredError } from '@/api/keyRotationGate'
import { useKeyRotationGate } from '@/composables/useKeyRotationGate'
import TwoFactorSuggestionBanner from '@/components/user/TwoFactorSuggestionBanner.vue'
import { useStepUp, isStepUpBlocked, isStepUpCancelled, stepUpBlockReason } from '@/composables/useStepUp'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import {
  getViewCache,
  getViewCacheGeneration,
  invalidateViewCache,
  isViewCacheGenerationCurrent,
  setViewCache,
} from '@/utils/viewCache'
import { hasWechatResumeQuery, parseWechatResumeRoute, stripWechatResumeQuery } from './paymentWechatResume'

const i18n = useI18n()
const { t } = i18n
const route = useRoute()
const router = useRouter()
const teamsStore = getActivePinia() ? useTeamsStore() : null
const authStore = useAuthStore()
const paymentStore = usePaymentStore()
const subscriptionStore = useSubscriptionStore()
const appStore = useAppStore()
const paymentMethodEnabled = computed(() => appStore.cachedPublicSettings?.payment_enabled !== false && !authStore.isSimpleMode)
const cryptoMethodEnabled = computed(() => appStore.cachedPublicSettings?.crypto_enabled === true)
const redeemMethodEnabled = computed(() => !authStore.isSimpleMode)

function resolveChannelRedirectTarget(): string | null {
  const rawTab = typeof route.query.tab === 'string' ? route.query.tab.trim().toLowerCase() : ''
  if ((rawTab === 'crypto' || rawTab === 'usdt') && cryptoMethodEnabled.value) {
    return '/deposit'
  }
  if (rawTab === 'redeem' && redeemMethodEnabled.value) {
    return '/redeem'
  }
  return null
}

watch(
  [() => route.query.tab, cryptoMethodEnabled, redeemMethodEnabled],
  () => {
    const target = resolveChannelRedirectTarget()
    if (target) {
      void router.replace(target)
    }
  },
  { immediate: true },
)
const teamsEnabled = computed(() => appStore.cachedPublicSettings?.teams_enabled !== false)
const isBillingEligibleTeam = (team: { my_role?: string } | null | undefined): boolean =>
  team?.my_role === 'owner' || team?.my_role === 'admin'
const billingEligibleTeam = computed(() => {
  const active = teamsStore?.activeTeam
  if (isBillingEligibleTeam(active)) return active!
  return teamsStore?.myTeams.find((team) => isBillingEligibleTeam(team)) ?? null
})
const showTeamBillingNote = computed(() => teamsEnabled.value && billingEligibleTeam.value !== null)
const teamBillingTarget = computed(() =>
  billingEligibleTeam.value ? `/teams/${billingEligibleTeam.value.id}?tab=billing` : '/teams'
)
// 密钥轮换门禁：未完成整改时充值中心与订阅购买整体替换为整改卡片。
const { required: keyRotationRequired, status: keyRotationStatus } = useKeyRotationGate()
const riskAckActive = computed(
  () => !keyRotationRequired.value && Boolean(keyRotationStatus.value?.risk_ack_expires_at)
)
// 管理员的支付页签布局保存在 /admin/payment/config：该接口已强制 step-up，这里负责弹码并重试。
const stepUp = useStepUp()

const user = computed(() => authStore.user)
const isAdmin = computed(() => authStore.isAdmin)
const activeSubscriptions = computed(() => subscriptionStore.activeSubscriptions)

function getDaysRemaining(expiresAt: string): number {
  const diff = new Date(expiresAt).getTime() - Date.now()
  return Math.max(0, Math.ceil(diff / (1000 * 60 * 60 * 24)))
}

function subscriptionHasPeakRate(sub: { group?: PeakRateFields | null }): boolean {
  return hasPeakRate(sub.group)
}

function subscriptionPeakRateLabel(sub: { group?: PeakRateFields | null }): string {
  return formatPeakRateWindow(sub.group, serverTimezoneLabel(appStore.cachedPublicSettings?.server_utc_offset))
}

const PURCHASE_CACHE_KEY = 'user:purchase:init'
const cachedCheckout = getViewCache<CheckoutInfoResponse>(PURCHASE_CACHE_KEY)
const hasLoadedOnce = ref(Boolean(cachedCheckout))
const loading = ref(!cachedCheckout)
const showSkeleton = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => hasLoadedOnce.value,
})
const submitting = ref(false)
const errorMessage = ref('')
const errorHintMessage = ref('')
const activeTab = ref<'recharge' | 'rechargeCenter' | 'subscription'>('recharge')
let userSwitchedTab = false
let subscriptionDeepLinkApplied = false
let disposed = false

function onSelectPaymentTab(val: string) {
  userSwitchedTab = true
  activeTab.value = val === 'rechargeCenter' ? 'rechargeCenter' : 'recharge'
}
// Administrator-managed tab layout. Local overrides are applied optimistically so
// a drag or "set default" takes effect immediately, then persisted server-side.
const PAYMENT_TAB_KEYS = ['rechargeCenter', 'recharge'] as const
type PaymentTabKey = typeof PAYMENT_TAB_KEYS[number]
const tabOrderOverride = ref<string[] | null>(null)
const defaultTabOverride = ref<string | null>(null)
const rechargeCenterFrameRef = ref<HTMLElement | null>(null)
const isRechargeCenterFullscreen = ref(false)
const RECHARGE_CENTER_LOAD_TIMEOUT_MS = 5000
const rechargeCenterIframeRef = ref<HTMLIFrameElement | null>(null)
const rechargeCenterFailed = ref(false)
let rechargeCenterLoadTimer: ReturnType<typeof setTimeout> | null = null
const amount = ref<number | null>(null)
const selectedMethod = ref('')
const selectedMethodLabel = computed(() => methodOptions.value.find(method => method.type === selectedMethod.value)?.display_name || t(`payment.methods.${selectedMethod.value}`, selectedMethod.value))
const selectedPlan = ref<SubscriptionPlan | null>(null)
const previewImage = ref('')

const paymentPhase = ref<'select' | 'paying'>('select')

interface CreateOrderOptions {
  openid?: string
  wechatResumeToken?: string
  paymentType?: string
  isResume?: boolean
  mobileQrFallbackAttempted?: boolean
}

interface WeixinJSBridgeLike {
  invoke(
    action: string,
    payload: Record<string, unknown>,
    callback: (result: Record<string, unknown>) => void,
  ): void
}

function emptyPaymentState(): PaymentRecoverySnapshot {
  return {
    orderId: 0,
    amount: 0,
    qrCode: '',
    expiresAt: '',
    paymentType: '',
    payUrl: '',
    outTradeNo: '',
    clientSecret: '',
    intentId: '',
    currency: '',
    countryCode: '',
    paymentEnv: '',
    payAmount: 0,
    orderType: '',
    paymentMode: '',
    resumeToken: '',
    alipayMobilePrecreateDeepLink: false,
    createdAt: 0,
  }
}

function getWeixinJSBridge(): WeixinJSBridgeLike | undefined {
  return (window as Window & { WeixinJSBridge?: WeixinJSBridgeLike }).WeixinJSBridge
}

function waitForWeixinJSBridge(timeoutMs = 4000): Promise<WeixinJSBridgeLike | null> {
  const existing = getWeixinJSBridge()
  if (existing) return Promise.resolve(existing)

  return new Promise((resolve) => {
    let settled = false
    const finish = (bridge: WeixinJSBridgeLike | null) => {
      if (settled) return
      settled = true
      document.removeEventListener('WeixinJSBridgeReady', handleReady)
      document.removeEventListener('onWeixinJSBridgeReady', handleReady)
      window.clearTimeout(timer)
      resolve(bridge)
    }
    const handleReady = () => finish(getWeixinJSBridge() ?? null)
    const timer = window.setTimeout(() => finish(getWeixinJSBridge() ?? null), timeoutMs)
    document.addEventListener('WeixinJSBridgeReady', handleReady, false)
    document.addEventListener('onWeixinJSBridgeReady', handleReady, false)
  })
}

async function invokeWechatJsapiPayment(payload: Record<string, unknown>): Promise<Record<string, unknown>> {
  const bridge = await waitForWeixinJSBridge()
  if (!bridge) {
    throw new Error('WECHAT_JSAPI_UNAVAILABLE')
  }
  return new Promise((resolve) => {
    bridge.invoke('getBrandWCPayRequest', payload, (result) => resolve(result || {}))
  })
}

const paymentState = ref<PaymentRecoverySnapshot>(emptyPaymentState())

function persistRecoverySnapshot(snapshot: PaymentRecoverySnapshot) {
  if (typeof window === 'undefined' || !snapshot.orderId) return
  writePaymentRecoverySnapshot(window.localStorage, snapshot, PAYMENT_RECOVERY_STORAGE_KEY)
}

function removeRecoverySnapshot() {
  if (typeof window === 'undefined') return
  clearPaymentRecoverySnapshot(window.localStorage, PAYMENT_RECOVERY_STORAGE_KEY)
}

function resetPayment() {
  paymentPhase.value = 'select'
  paymentState.value = emptyPaymentState()
  removeRecoverySnapshot()
}

async function redirectToPaymentResult(state: PaymentRecoverySnapshot): Promise<void> {
  const query: Record<string, string | undefined> = {}
  if (state.orderId > 0) {
    query.order_id = String(state.orderId)
  }
  if (state.outTradeNo) {
    query.out_trade_no = state.outTradeNo
  }
  if (state.resumeToken) {
    query.resume_token = state.resumeToken
  }
  await router.push({
    path: '/payment/result',
    query,
  })
}

function buildWechatOAuthAuthorizeUrl(
  authorizeUrl: string,
  context: { paymentType: string; orderType: OrderType; planId?: number; orderAmount: number },
): string {
  const normalizedUrl = authorizeUrl.trim()
  if (!normalizedUrl || typeof window === 'undefined') {
    return normalizedUrl
  }

  try {
    const targetUrl = new URL(normalizedUrl, window.location.origin)
    const redirectPath = targetUrl.searchParams.get('redirect') || '/purchase'
    const redirectUrl = new URL(redirectPath, window.location.origin)
    const paymentType = normalizeVisibleMethod(context.paymentType) || context.paymentType.trim() || 'wxpay'

    redirectUrl.searchParams.set('payment_type', paymentType)
    redirectUrl.searchParams.set('order_type', context.orderType)

    if (context.planId) {
      redirectUrl.searchParams.set('plan_id', String(context.planId))
    } else {
      redirectUrl.searchParams.delete('plan_id')
    }

    if (context.orderAmount > 0) {
      redirectUrl.searchParams.set('amount', String(context.orderAmount))
    } else {
      redirectUrl.searchParams.delete('amount')
    }

    targetUrl.searchParams.set('redirect', `${redirectUrl.pathname}${redirectUrl.search}`)
    return targetUrl.toString()
  } catch {
    return normalizedUrl
  }
}

function onPaymentDone() {
  const wasSubscription = paymentState.value.orderType === 'subscription'
  resetPayment()
  selectedPlan.value = null
  invalidateViewCache('user:purchase')
  invalidateViewCache('user:billing')
  invalidateViewCache('user:dashboard')
  if (wasSubscription) {
    invalidateViewCache('user:subscriptions')
    subscriptionStore.fetchActiveSubscriptions(true).catch(() => {})
  }
}

async function onPaymentSuccess() {
  const completedPayment = { ...paymentState.value }
  removeRecoverySnapshot()
  invalidateViewCache('user:purchase')
  invalidateViewCache('user:billing')
  invalidateViewCache('user:dashboard')
  authStore.refreshUser({ force: true })
  if (paymentState.value.orderType === 'subscription') {
    invalidateViewCache('user:subscriptions')
    subscriptionStore.fetchActiveSubscriptions(true).catch(() => {})
  }
  await redirectToPaymentResult(completedPayment)
}

function onPaymentSettled() {
  removeRecoverySnapshot()
  invalidateViewCache('user:billing')
  invalidateViewCache('user:dashboard')
}

// All checkout data from single API call
const checkout = ref<CheckoutInfoResponse>(
  cachedCheckout ?? {
    methods: {}, global_min: 0, global_max: 0,
    plans: [], balance_disabled: false, balance_recharge_multiplier: 1, subscription_usd_to_cny_rate: 0, recharge_fee_rate: 0, help_text: '', help_image_url: '', stripe_publishable_key: '',
  },
)

const renderedHelpText = computed(() => sanitizeMarkdownHtml(
  marked.parse(checkout.value.help_text || '', { async: false, gfm: true, breaks: false }),
))

const isTenantIsolated = computed(() => Boolean(appStore.isSubsite || authStore.isSubsiteUser))
const effectiveCustomMenuItems = computed(() => {
  if (isTenantIsolated.value) return []
  return appStore.effectiveCustomMenuItems ?? appStore.cachedPublicSettings?.custom_menu_items ?? []
})
const subscriptionTabAllowed = computed(() => {
  if (isTenantIsolated.value) return false
  if (appStore.effectivePurchaseSubscriptionEnabled === true) return true
  if (appStore.cachedPublicSettings?.purchase_subscription_enabled === false && checkout.value.plans.length === 0) {
    return false
  }
  return true
})
const rechargeCenterEnabled = computed(
  () => !isTenantIsolated.value && checkout.value.recharge_center_enabled === true,
)

const visibleMethods = computed(() => getVisibleMethods(checkout.value.methods))
const enabledMethods = computed(() => Object.keys(visibleMethods.value))

// Alipay / WeChat comes first in the tab bar and is the tab the page opens on (see onMounted).
// The balance top-up tab is only offered when it can actually do something: with every payment
// method switched off the panel would only ever say "not available", so the tab is hidden
// instead of parking an empty page behind it.
//
// The order and the landing tab are administrator-managed (settings key
// `payment.tabs.order.v1`, exposed by checkout-info). Missing configuration falls
// back to the historical order and its first tab, and a configured tab that is no
// longer available falls back to the first available one — there is never an
// "unset default" state.
const paymentTabOrder = computed<PaymentTabKey[]>(() => {
  const configured = tabOrderOverride.value ?? checkout.value.payment_tab_order ?? []
  const order: PaymentTabKey[] = []
  for (const key of configured) {
    if (PAYMENT_TAB_KEYS.includes(key as PaymentTabKey) && !order.includes(key as PaymentTabKey)) {
      order.push(key as PaymentTabKey)
    }
  }
  for (const key of PAYMENT_TAB_KEYS) {
    if (!order.includes(key)) order.push(key)
  }
  return order
})

const availableTabKeys = computed<PaymentTabKey[]>(() => {
  const keys: PaymentTabKey[] = []
  if (rechargeCenterEnabled.value) keys.push('rechargeCenter')
  if (!checkout.value.balance_disabled && enabledMethods.value.length > 0) keys.push('recharge')
  return keys
})

const defaultTab = computed<PaymentTabKey | ''>(() => {
  const configured = defaultTabOverride.value ?? checkout.value.payment_default_tab ?? ''
  if ((availableTabKeys.value as string[]).includes(configured)) return configured as PaymentTabKey
  return paymentTabOrder.value.find(key => availableTabKeys.value.includes(key)) ?? ''
})

const tabs = computed(() => {
  const labels: Record<PaymentTabKey, string> = {
    rechargeCenter: t('payment.tabRechargeCenter'),
    recharge: t('payment.tabTopUp'),
  }
  return paymentTabOrder.value
    .filter((key): key is PaymentTabKey => availableTabKeys.value.includes(key))
    .map((key) => ({ key, label: labels[key] }))
})

async function persistTabLayout(nextOrder: string[], nextDefault: string) {
  if (!isAdmin.value) return
  const previousOrder = tabOrderOverride.value
  const previousDefault = defaultTabOverride.value
  // Optimistic local update: the page reflects the administrator's choice
  // without waiting for the round trip or a reload.
  tabOrderOverride.value = nextOrder
  defaultTabOverride.value = nextDefault
  try {
    const { adminPaymentAPI } = await import('@/api/admin/payment')
    await stepUp.run(() =>
      adminPaymentAPI.updateConfig({
        payment_tab_order: nextOrder,
        payment_default_tab: nextDefault,
      })
    )
    invalidateViewCache('user:purchase')
  } catch (err: unknown) {
    tabOrderOverride.value = previousOrder
    defaultTabOverride.value = previousDefault
    if (isStepUpCancelled(err)) return
    if (isStepUpBlocked(err)) {
      appStore.showError(
        stepUpBlockReason(err) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
          ? t('stepUp.adminApiKeyForbidden')
          : t('stepUp.notEnabled')
      )
      return
    }
    appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('payment.tabAdmin.saveFailed')))
  }
}

function onTabsReorder(keys: string[]) {
  if (!isAdmin.value) return
  // Only visible tabs can be dragged; keep tabs hidden right now at the end of
  // the persisted order instead of dropping them.
  const order = [...keys]
  for (const key of paymentTabOrder.value) {
    if (!order.includes(key)) order.push(key)
  }
  void persistTabLayout(order, defaultTab.value || order[0])
}

function onSetDefaultTab(key: string) {
  if (!isAdmin.value) return
  void persistTabLayout([...paymentTabOrder.value], key)
}
const validAmount = computed(() => amount.value ?? 0)

function inheritRechargeFeeRate(override: number | null | undefined, fallback: number): number {
  return override == null || Number.isNaN(override) ? fallback : override
}

function methodRechargeFeeRate(methodType: string): number {
  const ml = visibleMethods.value[methodType]
  return inheritRechargeFeeRate(ml?.recharge_fee_rate, checkout.value?.recharge_fee_rate ?? 0)
}

function methodBalanceRechargeMultiplier(methodType: string): number {
  const ml = visibleMethods.value[methodType]
  const override = ml?.balance_recharge_multiplier
  if (override != null && Number.isFinite(override) && override > 0) return override
  const fallback = checkout.value.balance_recharge_multiplier
  return Number.isFinite(fallback) && fallback > 0 ? fallback : 1
}

const balanceRechargeMultiplier = computed(() => methodBalanceRechargeMultiplier(selectedMethod.value))
// 订阅 CNY 换算汇率（1 USD = X CNY）。0 = 未配置，订阅保持 price 直付（与后端 opt-in 条件严格镜像）。
const subscriptionUsdToCnyRate = computed(() => {
  const rate = checkout.value.subscription_usd_to_cny_rate
  return Number.isFinite(rate) && rate > 0 ? rate : 0
})
const creditedAmount = computed(() => Math.round((validAmount.value * balanceRechargeMultiplier.value) * 100) / 100)

// Adaptive grid: center single card, 2-col for 2 plans, 3-col for 3+
const planGridClass = computed(() => {
  const n = checkout.value.plans.length
  if (n <= 2) return 'grid grid-cols-1 gap-5 sm:grid-cols-2'
  return 'grid grid-cols-1 gap-5 sm:grid-cols-2 lg:grid-cols-3'
})

// Check if an amount fits a method's [min, max]. 0 = no limit.
function amountFitsMethod(amt: number, methodType: string): boolean {
  if (amt <= 0) return true
  const ml = visibleMethods.value[methodType]
  if (!ml) return false
  if (ml.single_min > 0 && amt < ml.single_min) return false
  if (ml.single_max > 0 && amt > ml.single_max) return false
  return true
}

// Visible methods decide the amount range shown to users.
const globalMinAmount = computed(() => {
  const limits = Object.values(visibleMethods.value)
  if (limits.length === 0) return 0
  if (limits.some(limit => limit.single_min <= 0)) return 0
  return Math.min(...limits.map(limit => limit.single_min))
})
const globalMaxAmount = computed(() => {
  const limits = Object.values(visibleMethods.value)
  if (limits.length === 0) return 0
  if (limits.some(limit => limit.single_max <= 0)) return 0
  return Math.max(...limits.map(limit => limit.single_max))
})

// Selected method's limits (for validation and error messages)
const selectedLimit = computed(() => visibleMethods.value[selectedMethod.value])
const selectedCurrency = computed(() => normalizePaymentCurrency(selectedLimit.value?.currency))
const localeCode = computed(() => {
  const raw = i18n.locale as unknown
  if (typeof raw === 'string') return raw
  if (raw && typeof raw === 'object' && 'value' in raw) {
    return String((raw as { value?: string }).value || '')
  }
  return undefined
})

const selectedRechargeCenterId = ref('')
const rechargeCenterItems = computed(() => {
  if (!rechargeCenterEnabled.value) return []
  return resolveRechargeCenterItems(effectiveCustomMenuItems.value)
})
const activeRechargeCenterItem = computed(() => {
  const items = rechargeCenterItems.value
  if (items.length === 0) return null
  if (selectedRechargeCenterId.value) {
    const matched = items.find((item, index) => (item.id || String(index)) === selectedRechargeCenterId.value)
    if (matched) return matched
  }
  return items[0]
})
const activeRechargeCenterKey = computed(() => {
  const items = rechargeCenterItems.value
  const active = activeRechargeCenterItem.value
  if (!active) return ''
  const idx = items.indexOf(active)
  return active.id || String(idx >= 0 ? idx : 0)
})
const rechargeCenterUrl = computed(() => {
  if (!rechargeCenterEnabled.value) return ''
  const baseUrl = activeRechargeCenterItem.value?.url?.trim() || ''
  if (!isEmbeddableRechargeCenterUrl(baseUrl)) return ''
  return buildEmbeddedUrl(
    baseUrl,
    authStore.user?.id,
    authStore.token,
    detectTheme(),
    localeCode.value,
  )
})

function handleRechargeCenterFullscreenChange() {
  isRechargeCenterFullscreen.value = typeof document !== 'undefined'
    && document.fullscreenElement === rechargeCenterFrameRef.value
}

async function toggleRechargeCenterFullscreen() {
  if (typeof document === 'undefined' || !rechargeCenterFrameRef.value) return
  try {
    if (document.fullscreenElement === rechargeCenterFrameRef.value) {
      await document.exitFullscreen()
    } else {
      await rechargeCenterFrameRef.value.requestFullscreen()
    }
  } catch {
    // Fullscreen can be denied by browser policy; the iframe remains usable.
  }
}

function clearRechargeCenterLoadTimer() {
  if (rechargeCenterLoadTimer == null) return
  clearTimeout(rechargeCenterLoadTimer)
  rechargeCenterLoadTimer = null
}

function startRechargeCenterLoadWatch() {
  clearRechargeCenterLoadTimer()
  rechargeCenterFailed.value = false
  if (!rechargeCenterIframeRef.value) return
  rechargeCenterLoadTimer = setTimeout(() => {
    rechargeCenterLoadTimer = null
    rechargeCenterFailed.value = true
  }, RECHARGE_CENTER_LOAD_TIMEOUT_MS)
}

function onRechargeCenterLoad(event: Event) {
  if (event.currentTarget !== rechargeCenterIframeRef.value) return
  rechargeCenterFailed.value = false
  clearRechargeCenterLoadTimer()
}

function onRechargeCenterError(event: Event) {
  if (event.currentTarget !== rechargeCenterIframeRef.value) return
  rechargeCenterFailed.value = true
  clearRechargeCenterLoadTimer()
}

watch(rechargeCenterIframeRef, startRechargeCenterLoadWatch, { flush: 'post' })

function currencyFractionDigits(currency: string): number {
  try {
    return new Intl.NumberFormat(undefined, {
      style: 'currency',
      currency,
    }).resolvedOptions().maximumFractionDigits ?? 2
  } catch {
    return 2
  }
}

function roundPaymentAmount(value: number, currency: string): number {
  if (!Number.isFinite(value)) return 0
  const factor = 10 ** currencyFractionDigits(currency)
  return Math.round(value * factor) / factor
}

function ceilPaymentAmount(value: number, currency: string): number {
  if (!Number.isFinite(value)) return 0
  const factor = 10 ** currencyFractionDigits(currency)
  return Math.ceil(value * factor) / factor
}

function effectiveSubscriptionPlanCurrency(planCurrency?: string | null): string | null {
  const raw = String(planCurrency || '').trim().toUpperCase()
  if (!raw) {
    return subscriptionUsdToCnyRate.value > 0 ? 'USD' : DEFAULT_PAYMENT_CURRENCY
  }
  return /^[A-Z]{3}$/.test(raw) ? raw : null
}

function isSubscriptionCurrencyCompatible(gatewayCurrency: string, planCurrency?: string | null): boolean {
  const effectivePlan = effectiveSubscriptionPlanCurrency(planCurrency)
  if (!effectivePlan) return false
  const normGateway = normalizePaymentCurrency(gatewayCurrency)
  if (effectivePlan === normGateway) return true
  return effectivePlan === 'USD' && normGateway === DEFAULT_PAYMENT_CURRENCY && subscriptionUsdToCnyRate.value > 0
}

function subscriptionPaymentAmountForCurrency(value: number, currency: string, planCurrency?: string | null): number {
  const normGateway = normalizePaymentCurrency(currency)
  const effectivePlan = effectiveSubscriptionPlanCurrency(planCurrency)
  const rate = subscriptionUsdToCnyRate.value
  if (effectivePlan === normGateway) return roundPaymentAmount(value, normGateway)
  if (effectivePlan === 'USD' && normGateway === DEFAULT_PAYMENT_CURRENCY && rate > 0) {
    return roundPaymentAmount(value * rate, normGateway)
  }
  return roundPaymentAmount(value, normGateway)
}

function formatSelectedPaymentAmount(value: number): string {
  return formatPaymentAmount(value, selectedCurrency.value, localeCode.value)
}

function formatSelectedSubscriptionPaymentAmount(value: number): string {
  return formatSelectedPaymentAmount(
    subscriptionPaymentAmountForCurrency(value, selectedCurrency.value, selectedPlan.value?.currency)
  )
}

const methodOptions = computed<PaymentMethodOption[]>(() =>
  enabledMethods.value.map((type) => {
    const ml = visibleMethods.value[type]
    return {
      type,
      display_name: ml?.display_name,
      fee_rate: methodRechargeFeeRate(type),
      available: ml?.available !== false && amountFitsMethod(validAmount.value, type),
    }
  })
)

const feeRate = computed(() => methodRechargeFeeRate(selectedMethod.value))
const feeAmount = computed(() =>
  feeRate.value > 0 && validAmount.value > 0
    ? Math.ceil(((validAmount.value * feeRate.value) / 100) * 100) / 100
    : 0
)
const totalAmount = computed(() =>
  feeRate.value > 0 && validAmount.value > 0
    ? Math.round((validAmount.value + feeAmount.value) * 100) / 100
    : validAmount.value
)

const amountError = computed(() => {
  if (validAmount.value <= 0) return ''
  // No method can handle this amount
  if (!enabledMethods.value.some((m) => amountFitsMethod(validAmount.value, m))) {
    return t('payment.amountNoMethod')
  }
  // Selected method can't handle this amount (but others can)
  const ml = selectedLimit.value
  if (ml) {
    if (ml.single_min > 0 && validAmount.value < ml.single_min) return t('payment.amountTooLow', { min: formatSelectedPaymentAmount(ml.single_min) })
    if (ml.single_max > 0 && validAmount.value > ml.single_max) return t('payment.amountTooHigh', { max: formatSelectedPaymentAmount(ml.single_max) })
  }
  return ''
})

const canSubmit = computed(() =>
  validAmount.value > 0
    && amountFitsMethod(validAmount.value, selectedMethod.value)
    && selectedLimit.value?.available !== false
)

const subPaymentAmount = computed(() => {
  const price = selectedPlan.value?.price ?? 0
  return subscriptionPaymentAmountForCurrency(price, selectedCurrency.value, selectedPlan.value?.currency)
})

const subFeeAmount = computed(() => {
  if (feeRate.value <= 0 || subPaymentAmount.value <= 0) return 0
  return ceilPaymentAmount((subPaymentAmount.value * feeRate.value) / 100, selectedCurrency.value)
})

const subTotalAmount = computed(() => {
  if (feeRate.value <= 0 || subPaymentAmount.value <= 0) return subPaymentAmount.value
  return roundPaymentAmount(subPaymentAmount.value + subFeeAmount.value, selectedCurrency.value)
})

function subscriptionTotalAmountForCurrency(value: number, currency: string, planCurrency?: string | null): number {
  const paymentAmount = subscriptionPaymentAmountForCurrency(value, currency, planCurrency)
  if (feeRate.value <= 0 || paymentAmount <= 0) return paymentAmount
  const fee = ceilPaymentAmount((paymentAmount * feeRate.value) / 100, currency)
  return roundPaymentAmount(paymentAmount + fee, currency)
}

// Subscription-specific: method options based on gateway currency compatibility and pay amount
const subMethodOptions = computed<PaymentMethodOption[]>(() => {
  const price = selectedPlan.value?.price ?? 0
  const planCurrency = selectedPlan.value?.currency
  return enabledMethods.value.map((type) => {
    const ml = visibleMethods.value[type]
    const currency = normalizePaymentCurrency(ml?.currency)
    return {
      type,
      display_name: ml?.display_name,
      fee_rate: methodRechargeFeeRate(type),
      available: ml?.available !== false
        && isSubscriptionCurrencyCompatible(currency, planCurrency)
        && amountFitsMethod(subscriptionTotalAmountForCurrency(price, currency, planCurrency), type),
    }
  })
})

const canSubmitSubscription = computed(() =>
  selectedPlan.value !== null
    && isSubscriptionCurrencyCompatible(selectedCurrency.value, selectedPlan.value.currency)
    && amountFitsMethod(subTotalAmount.value, selectedMethod.value)
    && selectedLimit.value?.available !== false
)

// Auto-switch to first available method when current selection can't handle the amount
watch([() => validAmount.value, () => selectedMethod.value] as const, ([amt, method]) => {
  if (amt <= 0 || amountFitsMethod(amt, method)) return
  const available = enabledMethods.value.find((m) => amountFitsMethod(amt, m))
  if (available) selectedMethod.value = available
})

// Payment button class: follows selected payment method color
const paymentButtonClass = computed(() => {
  const m = selectedMethod.value
  if (!m) return ''
  if (isBuiltInAlipayMethod(m)) return 'btn-alipay'
  if (isBuiltInWxpayMethod(m)) return 'btn-wxpay'
  if (m === 'stripe') return 'btn-stripe'
  if (m === 'airwallex') return 'btn-airwallex'
  return ''
})

// Subscription confirm: platform accent colors (clean card, no gradient)
const planBadgeClass = computed(() => platformBadgeClass(selectedPlan.value?.group_platform || ''))
const planTextClass = computed(() => platformTextClass(selectedPlan.value?.group_platform || ''))

// Renewal modal state
const showRenewalModal = ref(false)
const renewGroupId = ref<number | null>(null)
const renewalPlans = computed(() => {
  if (renewGroupId.value == null) return []
  return checkout.value.plans.filter(p => p.group_id === renewGroupId.value)
})

const planValiditySuffix = computed(() => {
  if (!selectedPlan.value) return ''
  return validitySuffixOf(selectedPlan.value, t)
})

function planHasPeakRate(plan: SubscriptionPlan): boolean {
  return hasPeakRate(plan)
}

function planPeakRateLabel(plan: SubscriptionPlan): string {
  return formatPeakRateWindow(plan, serverTimezoneLabel(appStore.cachedPublicSettings?.server_utc_offset))
}

function selectPlan(plan: SubscriptionPlan) {
  selectedPlan.value = plan
  errorMessage.value = ''
}

function selectPlanFromModal(plan: SubscriptionPlan) {
  showRenewalModal.value = false
  renewGroupId.value = null
  selectedPlan.value = plan
  errorMessage.value = ''
}

function closeRenewalModal() {
  showRenewalModal.value = false
  renewGroupId.value = null
}

async function handleSubmitRecharge() {
  if (!canSubmit.value || submitting.value) return
  await createOrder(validAmount.value, 'balance')
}

async function confirmSubscribe() {
  if (!subscriptionTabAllowed.value || !canSubmitSubscription.value || !selectedPlan.value || submitting.value) return
  await createOrder(selectedPlan.value.price, 'subscription', selectedPlan.value.id)
}

function resolvePaymentOrigin(): string {
  if (typeof window === 'undefined' || !window.location) return ''
  if (window.location.origin && /^https?:\/\//i.test(window.location.origin)) {
    return window.location.origin
  }
  if (window.location.href) {
    try {
      const parsed = new URL(window.location.href)
      if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
        return parsed.origin
      }
    } catch {
      return ''
    }
  }
  return ''
}

async function createOrder(orderAmount: number, orderType: OrderType, planId?: number, options: CreateOrderOptions = {}) {
  submitting.value = true
  errorMessage.value = ''
  errorHintMessage.value = ''
  const requestType = normalizeVisibleMethod(options.paymentType || selectedMethod.value) || options.paymentType || selectedMethod.value
  try {
    const payload = buildCreateOrderPayload({
      amount: orderAmount,
      paymentType: requestType,
      orderType,
      planId,
      origin: resolvePaymentOrigin(),
      isMobile: isMobileDevice(),
      isWechatBrowser: typeof window !== 'undefined' && /MicroMessenger/i.test(window.navigator.userAgent),
      forceQRCode: !!(checkout.value.alipay_force_qrcode && normalizeVisibleMethod(requestType) === 'alipay'),
      mobilePrecreateDeepLink: checkout.value.alipay_mobile_precreate_deep_link === true,
    })
    if (options.openid) {
      payload.openid = options.openid
    }
    if (options.wechatResumeToken) {
      payload.wechat_resume_token = options.wechatResumeToken
    }

    const result = await paymentStore.createOrder(payload) as CreateOrderResult & { resume_token?: string }
    invalidateViewCache('user:billing')
    invalidateViewCache('user:dashboard')
    const openWindow = (url: string, options: { isolated?: boolean } = {}) => {
      const safeUrl = sanitizePaymentPayUrl(url, { allowPaymentRoute: true })
      if (!safeUrl) return
      const isolate = options.isolated ?? !isSameOriginPaymentUrl(safeUrl)
      if (isolate) {
        // External checkout popups open with noopener,noreferrer to prevent
        // reverse tabnabbing against the authenticated /purchase tab.
        window.open(safeUrl, 'paymentPopup', getPaymentPopupFeatures({ isolated: true }))
        return
      }
      const win = window.open(safeUrl, 'paymentPopup', getPaymentPopupFeatures())
      if (!win || win.closed) {
        window.location.href = safeUrl
      }
    }
    const visibleMethod = normalizeVisibleMethod(requestType) || requestType
    // When user clicks the dedicated Stripe button, leave method blank so the
    // landing page renders Stripe's full Payment Element (card/link/alipay/wxpay).
    const stripeMethod = visibleMethod === 'stripe'
      ? ''
      : visibleMethod === 'wxpay' ? 'wechat_pay' : 'alipay'
    const stripeRouteUrl = result.client_secret && visibleMethod !== 'airwallex'
      ? router.resolve({
        path: '/payment/stripe',
        query: {
          order_id: String(result.order_id),
          client_secret: result.client_secret,
          method: stripeMethod || undefined,
          resume_token: result.resume_token || undefined,
        },
      }).href
      : ''
    const airwallexRouteUrl = result.client_secret && result.intent_id
      ? router.resolve({
        path: '/payment/airwallex',
        query: {
          order_id: String(result.order_id),
          out_trade_no: result.out_trade_no || undefined,
          resume_token: result.resume_token || undefined,
        },
      }).href
      : ''
    const decision = decidePaymentLaunch(result, {
      visibleMethod,
      orderType,
      isMobile: isMobileDevice(),
      isWechatBrowser: typeof window !== 'undefined' && /MicroMessenger/i.test(window.navigator.userAgent),
      forceQRCode: !!(checkout.value.alipay_force_qrcode && visibleMethod === 'alipay'),
      mobilePrecreateDeepLink: checkout.value.alipay_mobile_precreate_deep_link === true,
      stripePopupUrl: stripeRouteUrl,
      stripeRouteUrl,
      airwallexRouteUrl,
    })

    if (decision.kind === 'wechat_oauth' && decision.oauth?.authorize_url) {
      window.location.href = buildWechatOAuthAuthorizeUrl(decision.oauth.authorize_url, {
        paymentType: visibleMethod,
        orderType,
        planId,
        orderAmount,
      })
      return
    }

    if (decision.kind === 'unhandled') {
      applyScenarioError({ reason: 'UNHANDLED_PAYMENT_SCENARIO' }, visibleMethod)
      return
    }

    paymentState.value = decision.paymentState
    paymentPhase.value = 'paying'
    persistRecoverySnapshot(decision.recovery)

    if (decision.kind === 'stripe_popup') {
      openWindow(decision.paymentState.payUrl, { isolated: false })
      return
    }
    if (decision.kind === 'stripe_route') {
      const safeUrl = sanitizePaymentPayUrl(decision.paymentState.payUrl, { allowPaymentRoute: true })
      if (safeUrl) window.location.href = safeUrl
      return
    }
    if (decision.kind === 'airwallex_route') {
      const safeUrl = sanitizePaymentPayUrl(decision.paymentState.payUrl, { allowPaymentRoute: true })
      if (safeUrl) window.location.href = safeUrl
      return
    }
    if (decision.kind === 'wechat_jsapi' && decision.jsapi) {
      try {
        const jsapiResult = await invokeWechatJsapiPayment(decision.jsapi as Record<string, unknown>)
        const errMsg = String(jsapiResult.err_msg || '').toLowerCase()
        if (errMsg.includes('cancel')) {
          appStore.showInfo(t('payment.qr.cancelled'))
          resetPayment()
        } else if (errMsg && !errMsg.includes('ok')) {
          resetPayment()
          const fallbackApplied = await attemptMobileQrFallback(
            { reason: 'WECHAT_JSAPI_FAILED', message: errMsg },
            {
              orderAmount,
              orderType,
              planId,
              paymentType: visibleMethod,
              attempted: options.mobileQrFallbackAttempted === true,
            },
          )
          if (!fallbackApplied) {
            applyScenarioError({ reason: 'WECHAT_JSAPI_FAILED', message: errMsg }, visibleMethod)
          }
        } else {
          const resultState = { ...decision.paymentState }
          resetPayment()
          await redirectToPaymentResult(resultState)
        }
      } catch (err: unknown) {
        resetPayment()
        const fallbackApplied = await attemptMobileQrFallback(err, {
          orderAmount,
          orderType,
          planId,
          paymentType: visibleMethod,
          attempted: options.mobileQrFallbackAttempted === true,
        })
        if (!fallbackApplied) {
          throw err
        }
      }
      return
    }
    if (decision.kind === 'redirect_waiting' && decision.paymentState.payUrl) {
      const safeUrl = sanitizePaymentPayUrl(decision.paymentState.payUrl)
      if (!safeUrl) {
        applyScenarioError({ reason: 'UNHANDLED_PAYMENT_SCENARIO' }, visibleMethod)
        return
      }
      if (isMobileDevice()) {
        window.location.href = safeUrl
        return
      }
      openWindow(safeUrl, { isolated: true })
    }
  } catch (err: unknown) {
    // 403 KEY_ROTATION_REQUIRED：整改卡片已由全局事件驱动展示，
    // 这里不再把“需要更换 Key”渲染成支付失败。
    if (isKeyRotationRequiredError(err)) {
      return
    }
    const apiErr = err as Record<string, unknown>
    if (apiErr.reason === 'TOO_MANY_PENDING') {
      const metadata = apiErr.metadata as Record<string, unknown> | undefined
      errorMessage.value = t('payment.errors.tooManyPending', { max: metadata?.max || '' })
      errorHintMessage.value = ''
    } else if (apiErr.reason === 'CANCEL_RATE_LIMITED') {
      errorMessage.value = t('payment.errors.cancelRateLimited')
      errorHintMessage.value = ''
    } else if (await attemptMobileQrFallback(err, {
      orderAmount,
      orderType,
      planId,
      paymentType: requestType,
      attempted: options.mobileQrFallbackAttempted === true,
    })) {
      return
    } else {
      const handled = applyScenarioError(
        err,
        normalizeVisibleMethod(options.paymentType || selectedMethod.value) || selectedMethod.value,
      )
      if (!handled) {
        errorMessage.value = extractI18nErrorMessage(err, t, 'payment.errors', extractApiErrorMessage(err, t('payment.result.failed')))
        errorHintMessage.value = ''
      }
      if (handled) {
        return
      }
    }
    appStore.showError(buildPaymentErrorToastMessage(errorMessage.value, errorHintMessage.value))
  } finally {
    submitting.value = false
  }
}

interface MobileQrFallbackContext {
  orderAmount: number
  orderType: OrderType
  planId?: number
  paymentType: string
  attempted: boolean
}

function shouldFallbackToDesktopQr(err: unknown, paymentMethod: string, attempted: boolean): boolean {
  if (attempted || !isMobileDevice()) {
    return false
  }

  const normalizedMethod = normalizeVisibleMethod(paymentMethod) || paymentMethod
  const reason = typeof err === 'object' && err && 'reason' in err && typeof err.reason === 'string'
    ? err.reason
    : ''
  const message = err instanceof Error
    ? err.message
    : (typeof err === 'object' && err && 'message' in err && typeof err.message === 'string'
      ? err.message
      : '')
  const normalizedMessage = message.toLowerCase()

  if (normalizedMethod === 'wxpay') {
    return reason === 'WECHAT_H5_NOT_AUTHORIZED'
      || reason === 'WECHAT_PAYMENT_MP_NOT_CONFIGURED'
      || reason === 'WECHAT_JSAPI_FAILED'
      || reason === 'PAYMENT_GATEWAY_ERROR'
      || reason === 'UNHANDLED_PAYMENT_SCENARIO'
      || normalizedMessage.includes('weixinjsbridge is unavailable')
      || normalizedMessage.includes('wechat_jsapi_unavailable')
  }

  if (normalizedMethod === 'alipay') {
    return reason === 'PAYMENT_GATEWAY_ERROR' || reason === 'UNHANDLED_PAYMENT_SCENARIO'
  }

  return false
}

async function attemptMobileQrFallback(err: unknown, context: MobileQrFallbackContext): Promise<boolean> {
  if (!shouldFallbackToDesktopQr(err, context.paymentType, context.attempted)) {
    return false
  }

  try {
    const visibleMethod = normalizeVisibleMethod(context.paymentType) || context.paymentType
    const payload = buildCreateOrderPayload({
      amount: context.orderAmount,
      paymentType: visibleMethod,
      orderType: context.orderType,
      planId: context.planId,
      origin: resolvePaymentOrigin(),
      isMobile: false,
      isWechatBrowser: false,
    })
    const result = await paymentStore.createOrder(payload) as CreateOrderResult & { resume_token?: string }
    invalidateViewCache('user:billing')
    invalidateViewCache('user:dashboard')
    const stripeMethod = visibleMethod === 'wxpay' ? 'wechat_pay' : 'alipay'
    const stripeRouteUrl = result.client_secret
      ? router.resolve({
        path: '/payment/stripe',
        query: {
          order_id: String(result.order_id),
          client_secret: result.client_secret,
          method: stripeMethod,
          resume_token: result.resume_token || undefined,
        },
      }).href
      : ''
    const decision = decidePaymentLaunch(result, {
      visibleMethod,
      orderType: context.orderType,
      isMobile: false,
      isWechatBrowser: false,
      stripePopupUrl: stripeRouteUrl,
      stripeRouteUrl,
    })

    if (decision.kind !== 'qr_waiting' || !decision.paymentState.qrCode) {
      return false
    }

    errorMessage.value = ''
    errorHintMessage.value = ''
    paymentState.value = decision.paymentState
    paymentPhase.value = 'paying'
    persistRecoverySnapshot(decision.recovery)
    appStore.showWarning(t('payment.errors.mobilePaymentFallbackToQr'))
    return true
  } catch {
    return false
  }
}

function applyScenarioError(err: unknown, paymentMethod: string): boolean {
  const descriptor = describePaymentScenarioError(err, {
    paymentMethod,
    isMobile: isMobileDevice(),
    isWechatBrowser: typeof window !== 'undefined' && /MicroMessenger/i.test(window.navigator.userAgent),
  })
  if (!descriptor) {
    errorMessage.value = ''
    errorHintMessage.value = ''
    return false
  }
  errorMessage.value = t(descriptor.messageKey)
  errorHintMessage.value = descriptor.hintKey ? t(descriptor.hintKey) : ''
  appStore.showError(buildPaymentErrorToastMessage(errorMessage.value, errorHintMessage.value))
  return true
}

async function resumeWechatPaymentFromQuery() {
  const resume = parseWechatResumeRoute(route.query, checkout.value.plans, validAmount.value)
  if (!resume) {
    return
  }

  if (resume.orderType === 'subscription' && !subscriptionTabAllowed.value) {
    await router.replace({ path: route.path, query: stripWechatResumeQuery(route.query) })
    return
  }

  selectedMethod.value = resume.paymentType
  if (resume.orderType === 'balance' && resume.orderAmount > 0) {
    amount.value = resume.orderAmount
  }
  if (resume.orderType === 'subscription' && resume.planId) {
    selectedPlan.value = checkout.value.plans.find(plan => plan.id === resume.planId) ?? null
  }

  await router.replace({ path: route.path, query: stripWechatResumeQuery(route.query) })

  if (resume.wechatResumeToken) {
    await createOrder(0, resume.orderType, resume.planId, {
      wechatResumeToken: resume.wechatResumeToken,
      paymentType: resume.paymentType,
      isResume: true,
    })
    return
  }

  if (resume.orderAmount > 0 && resume.openid) {
    await createOrder(resume.orderAmount, resume.orderType, resume.planId, {
      openid: resume.openid,
      paymentType: resume.paymentType,
      isResume: true,
    })
  }
}

function selectPreferredMethod() {
  if (!enabledMethods.value.length) return
  if (selectedMethod.value && enabledMethods.value.includes(selectedMethod.value)) return
  const order: readonly string[] = METHOD_ORDER
  const sorted = [...enabledMethods.value].sort((a, b) => {
    const ai = order.indexOf(a)
    const bi = order.indexOf(b)
    return (ai === -1 ? 999 : ai) - (bi === -1 ? 999 : bi)
  })
  selectedMethod.value = sorted[0]
}

function resolveLandingTab(options?: { allowSubscriptionDeepLink?: boolean }) {
  const allowDeepLink = options?.allowSubscriptionDeepLink !== false
  // The administrator-managed default tab decides where the page lands. An
  // explicit balance deep link (?tab=recharge) or a resumed balance payment
  // still wins, as does the legacy subscription deep link below.
  const wantsBalance = (route.query.tab === 'recharge' || paymentPhase.value === 'paying')
    && !checkout.value.balance_disabled
    && enabledMethods.value.length > 0
  if (wantsBalance) {
    activeTab.value = 'recharge'
  } else if (defaultTab.value) {
    activeTab.value = defaultTab.value
  } else if (availableTabKeys.value.length > 0) {
    activeTab.value = availableTabKeys.value[0]
  }
  // Preserve legacy subscription deep links for payment callbacks and old renewal URLs
  // on main-site accounts; isolated tenant users cannot purchase platform subscriptions.
  if (route.query.tab === 'subscription' && subscriptionTabAllowed.value) {
    activeTab.value = 'subscription'
    if (allowDeepLink && !subscriptionDeepLinkApplied && route.query.group) {
      const groupId = Number(route.query.group)
      const groupPlans = checkout.value.plans.filter(p => p.group_id === groupId)
      if (groupPlans.length === 1) {
        selectedPlan.value = groupPlans[0]
        subscriptionDeepLinkApplied = true
      } else if (groupPlans.length > 1) {
        renewGroupId.value = groupId
        showRenewalModal.value = true
        subscriptionDeepLinkApplied = true
      }
    }
  }
}

if (cachedCheckout) {
  selectPreferredMethod()
  resolveLandingTab()
}

onMounted(async () => {
  if (resolveChannelRedirectTarget()) return
  document.addEventListener('fullscreenchange', handleRechargeCenterFullscreenChange)
  const hadCached = hasLoadedOnce.value
  const cacheGen = getViewCacheGeneration()
  try {
    const res = await paymentAPI.getCheckoutInfo()
    if (disposed || !isViewCacheGenerationCurrent(cacheGen)) return
    setViewCache(PURCHASE_CACHE_KEY, res.data, { generation: cacheGen })
    checkout.value = res.data
    if (selectedPlan.value) {
      const refreshedPlan = res.data.plans.find(plan => plan.id === selectedPlan.value!.id)
      if (refreshedPlan) selectedPlan.value = refreshedPlan
    }
    hasLoadedOnce.value = true
    selectPreferredMethod()
    if (typeof window !== 'undefined') {
      if (hasWechatResumeQuery(route.query)) {
        removeRecoverySnapshot()
      }
      const routeResumeToken = typeof route.query.resume_token === 'string'
        ? route.query.resume_token
        : typeof route.query.wechat_resume_token === 'string'
          ? route.query.wechat_resume_token
          : undefined
      const restored = readPaymentRecoverySnapshot(
        window.localStorage.getItem(PAYMENT_RECOVERY_STORAGE_KEY),
        { resumeToken: routeResumeToken },
      )
      if (restored) {
        paymentState.value = restored
        paymentPhase.value = 'paying'
        const restoredMethod = normalizeVisibleMethod(restored.paymentType)
          || (visibleMethods.value[restored.paymentType] ? restored.paymentType : '')
        if (restoredMethod) {
          selectedMethod.value = restoredMethod
        }
      } else {
        removeRecoverySnapshot()
      }
    }
    await resumeWechatPaymentFromQuery()
    if (disposed) return
    const activeTabStillValid =
      activeTab.value === 'subscription'
        ? route.query.tab === 'subscription'
        : availableTabKeys.value.includes(activeTab.value)
    if (
      !hadCached ||
      !userSwitchedTab ||
      !activeTabStillValid ||
      paymentPhase.value === 'paying' ||
      (Boolean(route.query.tab) && route.query.tab !== 'subscription')
    ) {
      resolveLandingTab({ allowSubscriptionDeepLink: !hadCached || !subscriptionDeepLinkApplied })
    }
  } catch (err: unknown) {
    if (!disposed && !hasLoadedOnce.value) {
      appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('common.error')))
    }
  } finally {
    if (!disposed) {
      loading.value = false
    }
  }
  // Fetch active subscriptions (uses cache, non-blocking)
  subscriptionStore.fetchActiveSubscriptions().catch(() => {})
  if (teamsEnabled.value && teamsStore) {
    teamsStore.fetchMyTeams().catch(() => {})
  }
})

onUnmounted(() => {
  disposed = true
  document.removeEventListener('fullscreenchange', handleRechargeCenterFullscreenChange)
  clearRechargeCenterLoadTimer()
})
</script>

<style scoped>
.signal-payment {
  --payment-muted-bg: var(--ui-bg-muted);
  --payment-text: var(--ui-text-highlighted);
  --payment-muted: var(--ui-text-muted);
  --payment-line: var(--ui-border);
  --payment-surface: var(--ui-bg);
  --payment-accent: var(--signal-accent, var(--ui-primary, #155dfc));
  --payment-accent-soft: var(--signal-accent-soft, color-mix(in oklab, var(--ui-primary, #155dfc) 10%, transparent));
  --payment-amber: var(--signal-amber, var(--ui-warning, #b45309));
  display: grid;
  gap: 16px;
  min-width: 0;
  color: var(--payment-text);
  letter-spacing: 0;
}

/* Card surface shared by the page sections (native elements: the specs shallow-mount). */
.pay-card {
  border-radius: 16px;
  background: var(--ui-bg);
  box-shadow: 0 0 0 1px var(--ui-border), var(--app-shadow-card, 0 1px 2px rgba(10, 10, 10, 0.05));
}
.pay-empty { padding: 56px 20px; text-align: center; }

.pay-layout {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(280px, 320px);
  gap: 24px;
  align-items: start;
}
.pay-fields { min-width: 0; }
.pay-section { min-width: 0; padding: 20px; }
.pay-section + .pay-section { border-top: 1px solid var(--ui-border); }
.pay-section__title { margin-bottom: 14px; color: var(--ui-text-highlighted); font-size: 14px; font-weight: 600; }
.pay-section :deep(.payment-amount-input__entry > span:first-child),
.pay-section :deep(.payment-method-selector > label) { display: none; }
.pay-warning { margin: 10px 0 0; color: var(--payment-amber); font-size: 12px; }

.signal-tool-button:focus-visible { outline: 2px solid var(--ui-primary); outline-offset: 2px; }

.pay-summary { position: sticky; top: 82px; overflow: hidden; }
.pay-summary__account { display: flex; align-items: center; justify-content: space-between; gap: 20px; min-width: 0; padding: 16px 18px; border-bottom: 1px solid var(--ui-border); }
.pay-kicker { margin: 0; color: var(--ui-text-muted); font-size: 11px; font-weight: 500; line-height: 1.4; }
.pay-summary__name { margin: 3px 0 0; overflow: hidden; color: var(--ui-text-highlighted); font-size: 15px; font-weight: 600; text-overflow: ellipsis; white-space: nowrap; }
.pay-summary__balance { display: grid; flex: 0 0 auto; gap: 2px; text-align: right; }
.pay-summary__balance span { color: var(--ui-text-muted); font-size: 11px; }
.pay-summary__balance strong { color: var(--payment-accent); font-size: 16px; font-variant-numeric: tabular-nums; line-height: 1.1; }
.pay-summary__total { display: flex; flex-direction: column; align-items: flex-start; gap: 10px; padding: 20px 18px; border-bottom: 1px solid var(--ui-border); background: var(--payment-muted-bg); }
.pay-summary__total span { color: var(--ui-text-muted); font-size: 12px; font-weight: 500; }
.pay-summary__total strong { max-width: 100%; color: var(--payment-accent); font-size: 30px; font-weight: 600; line-height: 1; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.pay-summary__rows { display: grid; gap: 10px; padding: 16px 18px; }
.pay-summary__rows > div { display: flex; min-width: 0; justify-content: space-between; gap: 16px; color: var(--ui-text-muted); font-size: 13px; }
.pay-summary__rows strong { min-width: 0; overflow-wrap: anywhere; text-align: right; color: var(--ui-text-highlighted); font-weight: 600; font-variant-numeric: tabular-nums; }
.pay-rate-note { margin: 0 18px 16px; padding: 10px 0 0; border-top: 1px solid var(--ui-border); color: var(--payment-amber); font-size: 11px; line-height: 1.5; }
.pay-action { padding: 0 18px 18px; }
.pay-action__mobile-total { display: none; }

.recharge-center-shell { overflow: hidden; }
.recharge-center-toolbar { display: flex; align-items: center; justify-content: space-between; gap: 14px; padding: 14px 16px; border-bottom: 1px solid var(--ui-border); }
.recharge-center-channels { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 10px 16px; border-bottom: 1px solid var(--ui-border); background: var(--payment-muted-bg); }
.recharge-center-channel-btn { display: inline-flex; min-height: 36px; max-width: 100%; align-items: center; padding: 6px 12px; border: 1px solid var(--ui-border-accented); border-radius: 10px; background: var(--ui-bg); color: var(--ui-text-muted); font-size: 13px; font-weight: 500; line-height: 1.3; text-align: left; cursor: pointer; transition: border-color 150ms ease, background-color 150ms ease, color 150ms ease; }
.recharge-center-channel-btn:focus-visible { outline: 2px solid var(--ui-primary); outline-offset: 2px; }
.recharge-center-channel-btn--active { border-color: var(--payment-accent); background: var(--payment-accent-soft); color: var(--payment-text); font-weight: 600; }
.signal-tool-button { display: inline-flex; min-height: 34px; align-items: center; justify-content: center; gap: 6px; padding: 6px 10px; border-radius: 10px; color: var(--ui-text-highlighted); background: var(--ui-bg); box-shadow: inset 0 0 0 1px var(--ui-border-accented); font-size: 13px; font-weight: 500; transition: transform var(--cb-t-fast, 140ms) var(--cb-ease-press, cubic-bezier(0.3, 0, 0.2, 1)), background-color 150ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)); }
@media (hover: hover) and (pointer: fine) {
  .signal-tool-button:hover { background: var(--ui-bg-elevated); }
  .recharge-center-channel-btn:hover { color: var(--payment-text); background: var(--ui-bg-elevated); }
}
.recharge-center-frame { padding: 8px; background: var(--payment-muted-bg); border-top: 1px solid var(--ui-border); }
.recharge-center-fallback { display: flex; min-height: 320px; flex-direction: column; align-items: center; justify-content: center; padding: 48px 24px; text-align: center; background: var(--payment-muted-bg); }

.signal-payment :deep(.payment-amount-input),
.signal-payment :deep(.payment-method-selector) { color: var(--payment-text); }
.signal-payment :deep(.payment-amount-input__grid) { grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 10px; }
.signal-payment :deep(.payment-amount-input__option) { min-width: 0; min-height: 46px; padding: 10px 12px; border-width: 1px; border-radius: 12px; font-variant-numeric: tabular-nums; font-size: 16px; font-weight: 550; }
.signal-payment :deep(.payment-method-selector__grid) { grid-template-columns: minmax(0, 1fr); gap: 10px; }
.signal-payment :deep(.payment-method-selector__option) { min-height: 64px; height: auto; padding: 13px 48px 13px 16px; border-radius: 12px; box-shadow: none; }
.signal-payment :deep(.payment-method-selector__option > span) { justify-content: flex-start; }
.signal-payment :deep(.payment-method-selector__option::after) { content: ''; position: absolute; right: 18px; top: calc(50% - 8px); width: 16px; height: 16px; border: 1.5px solid var(--signal-control-line); border-radius: 9999px; corner-shape: round; transition: border-color 150ms ease, border-width 150ms ease, background-color 150ms ease; }
.signal-payment :deep(.payment-method-selector__option[aria-pressed='true']::after) { border: 5px solid var(--payment-accent); background: var(--payment-surface); }
.signal-payment :deep(.payment-method-selector__option[aria-pressed='true']) { border-color: var(--payment-accent); color: var(--payment-text); background: color-mix(in oklab, var(--payment-accent) 7%, var(--payment-surface)); box-shadow: inset 0 0 0 1px color-mix(in oklab, var(--payment-accent) 45%, transparent), 0 2px 8px -4px color-mix(in oklab, var(--payment-accent) 22%, transparent); }

.signal-payment :deep(.payment-status-card),
.signal-payment :deep(.payment-subscription-plan) { border: 0; border-radius: 16px; background: var(--ui-bg); box-shadow: 0 0 0 1px var(--ui-border), var(--app-shadow-card, 0 1px 2px rgba(10, 10, 10, 0.05)); }
.signal-payment :deep(.payment-status-panel) { width: min(100%, 620px); margin-inline: auto; }
.signal-payment :deep(.payment-status-card .rounded-xl) { border: 1px solid var(--ui-border); border-radius: 12px; background: var(--payment-muted-bg); }
.signal-payment :deep(.payment-subscription-plan) { transform: none; }
@media (hover: hover) and (pointer: fine) {
  .signal-payment :deep(.payment-subscription-plan:hover) { transform: none; box-shadow: 0 0 0 1px var(--ui-border-accented), var(--app-shadow-card, 0 1px 3px rgba(10, 10, 10, 0.08)); }
}
.signal-payment :deep(.payment-subscription-plan > div:first-child) { height: 3px; background: var(--payment-accent); }
.signal-payment :deep(.payment-subscription-plan__quota) { border: 1px solid var(--ui-border); border-radius: 12px; background: var(--payment-muted-bg); }
.signal-payment :deep(.payment-subscription-plan__action) { border-radius: 12px; box-shadow: none; transform: none; scale: none; }

.recharge-center-shell:fullscreen { display: flex; height: 100dvh; width: 100vw; flex-direction: column; border-radius: 0; }
.recharge-center-shell:fullscreen .recharge-center-frame { min-height: 0; flex: 1; }
.recharge-center-shell:fullscreen iframe { height: 100%; min-height: 0; }

@media (max-width: 767px) {
  .signal-payment { gap: 12px; }
  .pay-layout { grid-template-columns: minmax(0, 1fr); gap: 12px; }
  .pay-section { padding: 14px; }
  .pay-section__title { margin-bottom: 10px; }
  .pay-summary { position: static; overflow: visible; }
  .pay-summary__account { padding: 14px 16px; }
  .pay-summary__total { padding: 14px 16px; gap: 6px; }
  .pay-summary__total strong { font-size: 26px; }
  .pay-summary__rows { gap: 8px; padding: 14px 16px; }
  .signal-payment:has(.pay-action) { padding-bottom: calc(108px + env(safe-area-inset-bottom, 0px)); }
  .pay-action { position: fixed; bottom: 0; left: 0; right: 0; z-index: 25; display: flex; align-items: center; gap: 14px; padding: 12px 16px max(12px, env(safe-area-inset-bottom)); border-top: 1px solid var(--ui-border); background: var(--ui-bg); box-shadow: 0 -8px 24px rgb(0 0 0 / 0.14); }
  .pay-action > .pay-submit { flex: 1; min-width: 0; width: auto; min-height: 44px; font-size: 14px; }
  .pay-action__mobile-total { display: grid; flex: 0 1 auto; min-width: 0; font-variant-numeric: tabular-nums; }
  .pay-action__mobile-total small { font-size: 11px; color: var(--ui-text-muted); }
  .pay-action__mobile-total strong { font-size: 21px; line-height: 1.15; overflow-wrap: anywhere; }
  .pay-submit__amount { display: none; }
  .recharge-center-toolbar { align-items: flex-start; flex-direction: column; }
}

@media (max-width: 374px) {
  .pay-summary__account { align-items: flex-start; flex-direction: column; gap: 12px; }
  .pay-summary__balance { width: 100%; padding-top: 10px; border-top: 1px solid var(--ui-border); text-align: left; }
  .signal-payment :deep(.payment-amount-input__grid) { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .recharge-center-toolbar > div:last-child { display: grid; width: 100%; grid-template-columns: 1fr; }
}

@media (max-width: 639px) {
  .signal-tool-button,
  .recharge-center-channel-btn { min-height: 44px; }
}

@media (prefers-reduced-motion: reduce) {
  .signal-tool-button, .recharge-center-channel-btn { transition: none; }
}
</style>

<style>
html.dark .signal-payment .pay-card,
html.dark .signal-payment .payment-status-card,
html.dark .signal-payment .payment-subscription-plan {
  box-shadow: 0 0 0 1px var(--ui-border), var(--app-shadow-card);
}

html:not(.dark) .signal-payment .pay-submit:is(.btn-alipay, .btn-wxpay, .btn-stripe, .btn-airwallex) {
  box-shadow: 0 1px 2px rgba(10, 10, 10, 0.08);
}
</style>
