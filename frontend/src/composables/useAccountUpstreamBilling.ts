import { onUnmounted, reactive, ref, type Ref } from 'vue'
import type {
  Account,
  UpstreamBalancePause,
  UpstreamBillingProbeResult,
  UpstreamBillingProbeSnapshot,
  UpstreamRateGuardPause
} from '@/types'
import { formatMultiplier } from '@/utils/formatters'
import { isStepUpCancelled } from '@/utils/stepUpErrors'

export type UpstreamBillingSnapshot = NonNullable<Account['extra']>['upstream_billing_probe']

export interface PendingAnomalyOverride {
  account: Account
  expectedRateMultiplier: number
  reason: string
  currentRateMultiplier: number
}

export interface UpstreamBillingRatesPageItem {
  account_id: number
  schedulable?: boolean
  snapshot?: UpstreamBillingProbeSnapshot | null
  balance_alert_state?: NonNullable<Account['extra']>['upstream_balance_alert_state'] | null
  balance_pause?: UpstreamBalancePause | null
  rate_guard_pause?: UpstreamRateGuardPause | null
}

export interface UpstreamBillingRatesResponse {
  etag?: string | null
  notModified: boolean
  data?: {
    total: number
    items: UpstreamBillingRatesPageItem[]
  } | null
}

export interface AccountUpstreamBillingAdapter {
  scope: 'admin' | 'subsite'
  accounts: Ref<Account[]>
  total: Ref<number>
  loading: Ref<boolean>
  readOnly?: () => boolean
  detailAccount?: Ref<Account | null>
  isPollingPaused: () => boolean
  getSelectedIds: () => number[]
  probeSingle: (
    accountId: number,
    override?: { confirm_rate_anomaly: true; expected_rate_multiplier: number },
  ) => Promise<UpstreamBillingProbeResult>
  probeBatch?: (accountIds: number[]) => Promise<UpstreamBillingProbeResult[]>
  fetchRatesWithEtag?: (
    etag: string | null,
    signal: AbortSignal,
  ) => Promise<UpstreamBillingRatesResponse>
  reloadAccounts: () => Promise<void>
  t: (key: string, params?: Record<string, unknown>) => string
  formatError: (error: unknown, fallback: string) => string
  onSuccess: (message: string) => void
  onWarning: (message: string) => void
  onError: (message: string) => void
  i18nKeys: {
    anomalyTooltip: string
    anomalyBadge: string
    overrideSuccess: string
    probeTriggered: string
    probeBatchSummary: string
  }
}

export function resolveAnomalyCandidateRate(
  probe: UpstreamBillingSnapshot | null | undefined,
): number | null {
  const candidate = probe?.rate_sync_rejected_value
  return typeof candidate === 'number' && Number.isFinite(candidate) && candidate > 0 ? candidate : null
}

export function extractErrorAnomalySnapshot(error: unknown): UpstreamBillingSnapshot | null {
  if (!error || typeof error !== 'object') return null
  const errObj = error as {
    snapshot?: UpstreamBillingSnapshot
    details?: Record<string, unknown>
    response?: { data?: Record<string, unknown> }
  }
  const errData = (errObj.response?.data ?? errObj) as Record<string, unknown> | undefined
  const candidate = (errData?.snapshot ??
    (errData?.details as Record<string, unknown> | undefined)?.snapshot) as
    | UpstreamBillingSnapshot
    | undefined
  if (candidate && typeof candidate === 'object') return candidate
  return null
}

export function extractErrorAnomalyCandidate(
  error: unknown,
): { value: number; reason: string } | null {
  if (!error || typeof error !== 'object') return null
  const errObj = error as {
    details?: Record<string, unknown>
    response?: { data?: Record<string, unknown> }
  }
  const errData = (errObj.response?.data ?? errObj) as Record<string, unknown> | undefined
  const details = (errData?.details ?? errData) as Record<string, unknown> | undefined
  if (!details || typeof details !== 'object') return null
  const rawValue =
    details.resolved_rate_multiplier ??
    details.rate_sync_rejected_value ??
    details.actual_rate_multiplier
  const value = typeof rawValue === 'number' ? rawValue : Number(rawValue)
  if (!Number.isFinite(value) || value <= 0) return null
  const rawReason = details.rate_sync_rejected_reason ?? details.reason ?? errData?.message ?? ''
  return {
    value,
    reason: typeof rawReason === 'string' ? rawReason : '',
  }
}

export function sameAccountIDOrder(left: number[], right: number[]): boolean {
  return left.length === right.length && left.every((id, index) => id === right[index])
}

export function useAccountUpstreamBilling(adapter: AccountUpstreamBillingAdapter) {
  const probingUpstreamBilling = reactive(new Set<number>())
  const batchProbingBilling = ref(false)
  const pendingAnomalyOverride = ref<PendingAnomalyOverride | null>(null)
  const upstreamBillingNow = ref(Date.now())
  const upstreamBillingRateETag = ref<string | null>(null)
  const upstreamBillingRateRefreshing = ref(false)
  let upstreamBillingEpoch = 0
  let upstreamBillingAbortController: AbortController | null = null
  let upstreamBillingTimer: ReturnType<typeof setInterval> | null = null
  let visibilityChangeHandler: (() => void) | null = null

  function invalidatePolls(resetETag = false) {
    upstreamBillingEpoch++
    if (upstreamBillingAbortController) {
      upstreamBillingAbortController.abort()
      upstreamBillingAbortController = null
      upstreamBillingRateRefreshing.value = false
    }
    if (resetETag) {
      upstreamBillingRateETag.value = null
    }
  }

  function patchSnapshot(accountId: number, snapshot: UpstreamBillingSnapshot) {
    let patchedAccount: Account | null = null
    adapter.accounts.value = adapter.accounts.value.map((acc) => {
      if (acc.id !== accountId) return acc
      const nextExtra = { ...(acc.extra ?? {}) }
      if (snapshot) nextExtra.upstream_billing_probe = snapshot
      else delete nextExtra.upstream_billing_probe
      const updated: Account = {
        ...acc,
        ...(typeof snapshot?.synced_rate_multiplier === 'number'
          ? { rate_multiplier: snapshot.synced_rate_multiplier }
          : {}),
        extra: nextExtra
      }
      patchedAccount = updated
      return updated
    })
    if (patchedAccount && adapter.detailAccount?.value?.id === accountId) {
      adapter.detailAccount.value = patchedAccount
    }
    upstreamBillingNow.value = Date.now()
  }

  function rateAnomalyTooltip(row: Account): string {
    const probe = row.extra?.upstream_billing_probe
    if (!probe?.rate_sync_rejected_reason) return ''
    const base = adapter.t(adapter.i18nKeys.anomalyTooltip, {
      value: formatMultiplier(probe.rate_sync_rejected_value ?? 0),
      reason: probe.rate_sync_rejected_reason,
      current: formatMultiplier(row.rate_multiplier ?? 1),
    })
    if (!probe.rate_sync_rejected_at) return base
    const parsed = Date.parse(probe.rate_sync_rejected_at)
    if (!Number.isFinite(parsed)) return base
    return `${base} (${new Date(parsed).toLocaleString()})`
  }

  function openAnomalyOverrideDialog(row: Account) {
    if (adapter.readOnly?.()) return
    const probe = row.extra?.upstream_billing_probe
    const expectedRateMultiplier = resolveAnomalyCandidateRate(probe)
    if (expectedRateMultiplier === null) return
    pendingAnomalyOverride.value = {
      account: row,
      expectedRateMultiplier,
      reason: probe?.rate_sync_rejected_reason ?? '',
      currentRateMultiplier: row.rate_multiplier ?? 1,
    }
  }

  async function handleProbeUpstreamBilling(
    row: Account,
    override?: { confirmRateAnomaly: true; expectedRateMultiplier: number },
  ) {
    if (adapter.readOnly?.() || probingUpstreamBilling.has(row.id)) return
    if (
      override &&
      (!Number.isFinite(override.expectedRateMultiplier) || override.expectedRateMultiplier <= 0)
    ) {
      return
    }
    invalidatePolls(true)
    probingUpstreamBilling.add(row.id)
    try {
      const res = await adapter.probeSingle(
        row.id,
        override
          ? {
              confirm_rate_anomaly: true,
              expected_rate_multiplier: override.expectedRateMultiplier,
            }
          : undefined,
      )
      if (res?.snapshot) {
        patchSnapshot(row.id, res.snapshot)
      }
      await adapter.reloadAccounts()
      if (override && res?.snapshot?.rate_sync_rejected_reason) {
        const freshCandidate = resolveAnomalyCandidateRate(res.snapshot)
        const refreshedAccount = adapter.accounts.value.find((acc) => acc.id === row.id) ?? {
          ...row,
          extra: {
            ...(row.extra ?? {}),
            upstream_billing_probe: res.snapshot,
          },
        }
        if (freshCandidate !== null) {
          pendingAnomalyOverride.value = {
            account: refreshedAccount,
            expectedRateMultiplier: freshCandidate,
            reason: res.snapshot.rate_sync_rejected_reason,
            currentRateMultiplier: refreshedAccount.rate_multiplier ?? row.rate_multiplier ?? 1,
          }
        }
        adapter.onWarning(
          rateAnomalyTooltip(refreshedAccount) || adapter.t(adapter.i18nKeys.anomalyBadge),
        )
        return
      }
      adapter.onSuccess(
        override
          ? adapter.t(adapter.i18nKeys.overrideSuccess, { name: row.name })
          : adapter.t(adapter.i18nKeys.probeTriggered),
      )
    } catch (error) {
      if (isStepUpCancelled(error)) return
      if (override) {
        const errSnapshot = extractErrorAnomalySnapshot(error)
        const errCandidate = extractErrorAnomalyCandidate(error)
        if (errSnapshot) {
          patchSnapshot(row.id, errSnapshot)
        }
        try {
          await adapter.reloadAccounts()
        } catch {
          // Ignore secondary refresh error while surfacing original probe error
        }
        const refreshedAccount =
          adapter.accounts.value.find((acc) => acc.id === row.id) ??
          (errSnapshot
            ? {
                ...row,
                extra: {
                  ...(row.extra ?? {}),
                  upstream_billing_probe: errSnapshot,
                },
              }
            : row)
        const snapshotCandidate = resolveAnomalyCandidateRate(
          errSnapshot ?? refreshedAccount.extra?.upstream_billing_probe,
        )
        const snapshotReason =
          errSnapshot?.rate_sync_rejected_reason ??
          refreshedAccount.extra?.upstream_billing_probe?.rate_sync_rejected_reason ??
          ''
        const hasNewSnapshotAnomaly =
          Boolean(errSnapshot?.rate_sync_rejected_reason) ||
          (snapshotCandidate !== null &&
            Boolean(snapshotReason) &&
            Math.abs(snapshotCandidate - override.expectedRateMultiplier) > 1e-9)
        if (hasNewSnapshotAnomaly && snapshotCandidate !== null) {
          pendingAnomalyOverride.value = {
            account: refreshedAccount,
            expectedRateMultiplier: snapshotCandidate,
            reason: snapshotReason,
            currentRateMultiplier: refreshedAccount.rate_multiplier ?? row.rate_multiplier ?? 1,
          }
        } else if (errCandidate !== null) {
          pendingAnomalyOverride.value = {
            account: refreshedAccount,
            expectedRateMultiplier: errCandidate.value,
            reason: errCandidate.reason,
            currentRateMultiplier: refreshedAccount.rate_multiplier ?? row.rate_multiplier ?? 1,
          }
        }
      }
      adapter.onError(adapter.formatError(error, adapter.t('common.unknownError')))
    } finally {
      probingUpstreamBilling.delete(row.id)
    }
  }

  async function confirmAnomalyRateOverride() {
    const target = pendingAnomalyOverride.value
    if (!target || adapter.readOnly?.()) return
    const { account, expectedRateMultiplier } = target
    if (!Number.isFinite(expectedRateMultiplier) || expectedRateMultiplier <= 0) return
    pendingAnomalyOverride.value = null
    await handleProbeUpstreamBilling(account, {
      confirmRateAnomaly: true,
      expectedRateMultiplier,
    })
  }

  async function handleBatchProbeUpstreamBilling() {
    const ids = adapter.getSelectedIds()
    if (adapter.readOnly?.() || ids.length === 0 || batchProbingBilling.value || !adapter.probeBatch) {
      return
    }
    invalidatePolls(true)
    batchProbingBilling.value = true
    try {
      const results = await adapter.probeBatch(ids)
      let success = 0
      let failed = 0
      for (const r of results) {
        if (r.snapshot) patchSnapshot(r.account_id, r.snapshot)
        if (r.snapshot?.status === 'ok') success += 1
        else failed += 1
      }
      await adapter.reloadAccounts()
      adapter.onSuccess(adapter.t(adapter.i18nKeys.probeBatchSummary, { success, failed }))
    } catch (error) {
      if (isStepUpCancelled(error)) return
      adapter.onError(adapter.formatError(error, adapter.t('common.unknownError')))
    } finally {
      batchProbingBilling.value = false
    }
  }

  async function refreshUpstreamBillingRates() {
    if (
      upstreamBillingRateRefreshing.value ||
      adapter.loading.value ||
      adapter.accounts.value.length === 0 ||
      probingUpstreamBilling.size > 0 ||
      batchProbingBilling.value ||
      adapter.isPollingPaused() ||
      (typeof document !== 'undefined' && document.hidden) ||
      !adapter.fetchRatesWithEtag
    ) {
      return
    }

    const pollEpoch = upstreamBillingEpoch
    const ctrl = new AbortController()
    upstreamBillingAbortController = ctrl
    upstreamBillingRateRefreshing.value = true
    try {
      const result = await adapter.fetchRatesWithEtag(upstreamBillingRateETag.value, ctrl.signal)
      if (pollEpoch !== upstreamBillingEpoch || ctrl.signal.aborted) return
      if (result.etag) upstreamBillingRateETag.value = result.etag
      if (!result.notModified && result.data) {
        const nextIDs = result.data.items.map((item) => item.account_id)
        const currentIDs = adapter.accounts.value.map((acc) => acc.id)
        if (result.data.total !== adapter.total.value || !sameAccountIDOrder(nextIDs, currentIDs)) {
          await adapter.reloadAccounts()
          return
        }
        const byId = new Map(result.data.items.map((item) => [item.account_id, item]))
        let changed = false
        let syncedRateChanged = false
        const nextAccounts = adapter.accounts.value.map((acc) => {
          const item = byId.get(acc.id)
          if (!item) return acc
          const nextSnapshot = item.snapshot ?? null
          const prevSnapshot = acc.extra?.upstream_billing_probe ?? null
          const nextAlertState = item.balance_alert_state ?? null
          const prevAlertState = acc.extra?.upstream_balance_alert_state ?? null
          const hasSchedulable = typeof item.schedulable === 'boolean'
          const schedulableChanged = hasSchedulable && acc.schedulable !== item.schedulable
          // When the backend includes `schedulable`, omitted pause fields explicitly mean cleared
          // (supports auto-pause recovery). Older backends omit `schedulable` and pause fields, so
          // we only mutate pauses when the key is explicitly present in the item.
          const syncBalancePause = hasSchedulable || 'balance_pause' in item
          const nextBalancePause = syncBalancePause ? (item.balance_pause ?? null) : (acc.extra?.upstream_balance_pause ?? null)
          const prevBalancePause = acc.extra?.upstream_balance_pause ?? null
          const syncRateGuardPause = hasSchedulable || 'rate_guard_pause' in item
          const nextRateGuardPause = syncRateGuardPause ? (item.rate_guard_pause ?? null) : (acc.extra?.upstream_rate_guard_pause ?? null)
          const prevRateGuardPause = acc.extra?.upstream_rate_guard_pause ?? null
          const snapshotChanged = JSON.stringify(prevSnapshot) !== JSON.stringify(nextSnapshot)
          const alertStateChanged = JSON.stringify(prevAlertState) !== JSON.stringify(nextAlertState)
          const balancePauseChanged = syncBalancePause && JSON.stringify(prevBalancePause) !== JSON.stringify(nextBalancePause)
          const rateGuardPauseChanged = syncRateGuardPause && JSON.stringify(prevRateGuardPause) !== JSON.stringify(nextRateGuardPause)
          if (!snapshotChanged && !alertStateChanged && !schedulableChanged && !balancePauseChanged && !rateGuardPauseChanged) return acc
          if (
            acc.extra?.upstream_billing_rate_sync_enabled === true &&
            nextSnapshot?.synced_rate_multiplier !== prevSnapshot?.synced_rate_multiplier
          ) {
            syncedRateChanged = true
          }
          const nextExtra = { ...(acc.extra ?? {}) }
          if (nextSnapshot) nextExtra.upstream_billing_probe = nextSnapshot
          else delete nextExtra.upstream_billing_probe
          if (nextAlertState) nextExtra.upstream_balance_alert_state = nextAlertState
          else delete nextExtra.upstream_balance_alert_state
          if (syncBalancePause) {
            if (nextBalancePause) nextExtra.upstream_balance_pause = nextBalancePause
            else delete nextExtra.upstream_balance_pause
          }
          if (syncRateGuardPause) {
            if (nextRateGuardPause) nextExtra.upstream_rate_guard_pause = nextRateGuardPause
            else delete nextExtra.upstream_rate_guard_pause
          }
          changed = true
          return {
            ...acc,
            ...(hasSchedulable ? { schedulable: item.schedulable! } : {}),
            extra: nextExtra
          }
        })
        if (changed) {
          adapter.accounts.value = nextAccounts
          upstreamBillingNow.value = Date.now()
          if (adapter.detailAccount?.value) {
            const refreshed = nextAccounts.find((a) => a.id === adapter.detailAccount?.value?.id)
            if (refreshed) adapter.detailAccount.value = refreshed
          }
          if (syncedRateChanged) {
            await adapter.reloadAccounts()
          }
        }
      }
    } catch {
      // Silent background ETag poll failure
    } finally {
      if (upstreamBillingAbortController === ctrl) {
        upstreamBillingAbortController = null
        upstreamBillingRateRefreshing.value = false
      }
    }
  }

  function startPolling(intervalMs = 30_000) {
    stopPolling()
    upstreamBillingTimer = setInterval(() => {
      if (typeof document !== 'undefined' && document.hidden) return
      upstreamBillingNow.value = Date.now()
      void refreshUpstreamBillingRates()
    }, intervalMs)
    if (typeof document !== 'undefined') {
      visibilityChangeHandler = () => {
        if (!document.hidden) {
          upstreamBillingNow.value = Date.now()
        }
      }
      document.addEventListener('visibilitychange', visibilityChangeHandler)
    }
  }

  function stopPolling() {
    if (upstreamBillingTimer) {
      clearInterval(upstreamBillingTimer)
      upstreamBillingTimer = null
    }
    if (visibilityChangeHandler && typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', visibilityChangeHandler)
      visibilityChangeHandler = null
    }
  }

  onUnmounted(() => {
    invalidatePolls(false)
    stopPolling()
  })

  return {
    probingUpstreamBilling,
    batchProbingBilling,
    pendingAnomalyOverride,
    upstreamBillingNow,
    upstreamBillingRateETag,
    upstreamBillingRateRefreshing,
    invalidatePolls,
    patchSnapshot,
    rateAnomalyTooltip,
    openAnomalyOverrideDialog,
    handleProbeUpstreamBilling,
    confirmAnomalyRateOverride,
    handleBatchProbeUpstreamBilling,
    refreshUpstreamBillingRates,
    startPolling,
    stopPolling,
  }
}
