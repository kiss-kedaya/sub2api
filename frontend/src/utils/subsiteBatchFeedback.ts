import type { SubsiteBatchResult } from '@/api/subsiteAdmin'
import { formatSubsiteUsd } from './subsiteFormat'

type TranslateFn = (key: string, params?: Record<string, unknown>) => string

interface ToastTarget {
  showSuccess: (message: string) => unknown
  showWarning: (message: string) => unknown
  showError: (message: string) => unknown
}

export function notifySubsiteBatchResult(
  result: SubsiteBatchResult,
  appStore: ToastTarget,
  t: TranslateFn,
): void {
  const refundedSuffix =
    typeof result.refunded_amount === 'number' && result.refunded_amount > 0
      ? ` (${t('subsiteAdmin.batch.refundedSummary', { amount: formatSubsiteUsd(result.refunded_amount) })})`
      : ''

  if (result.failed_count === 0) {
    appStore.showSuccess(
      `${t('subsiteAdmin.batch.allSuccess', { success: result.success_count })}${refundedSuffix}`,
    )
    return
  }

  if (result.success_count > 0) {
    appStore.showWarning(
      `${t('subsiteAdmin.batch.partialSummary', {
        success: result.success_count,
        failed: result.failed_count,
      })}${refundedSuffix}`,
    )
    return
  }

  appStore.showError(
    t('subsiteAdmin.batch.allFailed', { failed: result.failed_count || result.total }),
  )
}
