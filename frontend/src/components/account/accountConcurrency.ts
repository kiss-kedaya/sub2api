export type ConcurrencyInputLike =
  | HTMLInputElement
  | { inputRef?: HTMLInputElement | null; $el?: Element | null }
  | null
  | undefined

export function resolveInputElement(target: ConcurrencyInputLike): HTMLInputElement | null {
  if (!target) return null
  if (typeof HTMLInputElement !== 'undefined' && target instanceof HTMLInputElement) return target
  const candidate = target as { inputRef?: unknown; $el?: unknown }
  if (typeof HTMLInputElement !== 'undefined' && candidate.inputRef instanceof HTMLInputElement) {
    return candidate.inputRef
  }
  if (typeof HTMLInputElement !== 'undefined' && candidate.$el instanceof HTMLInputElement) {
    return candidate.$el
  }
  if (candidate.$el && typeof (candidate.$el as Element).querySelector === 'function') {
    const found = (candidate.$el as Element).querySelector('input')
    if (typeof HTMLInputElement !== 'undefined' && found instanceof HTMLInputElement) {
      return found
    }
  }
  return null
}

/**
 * Account concurrency must be at least 1 when saved.
 * An empty draft is a normal in-progress edit and must not be coerced to 1.
 */
export function isSubmittableAccountConcurrency(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value >= 1
}

/** Returns false and reports the field when the draft cannot be saved. */
export function ensureSubmittableAccountConcurrency(
  value: unknown,
  input: ConcurrencyInputLike
): value is number {
  if (isSubmittableAccountConcurrency(value)) return true
  const el = resolveInputElement(input)
  el?.reportValidity?.()
  return false
}
