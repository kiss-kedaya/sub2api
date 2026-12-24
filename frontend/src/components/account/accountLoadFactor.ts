import { resolveInputElement, type ConcurrencyInputLike } from './accountConcurrency'

/**
 * Normalizes an account load_factor value from API payloads or form inputs.
 * Positive finite numbers (>= 1) are preserved; empty, null, NaN, 0, or negative values
 * normalize to null (clear custom override and inherit concurrency).
 */
export function normalizeAccountLoadFactor(value: unknown): number | null {
  if (typeof value === 'number') {
    return Number.isFinite(value) && value >= 1 ? value : null
  }
  if (typeof value === 'string') {
    const trimmed = value.trim()
    if (trimmed === '') return null
    const parsed = Number(trimmed)
    return Number.isFinite(parsed) && parsed >= 1 ? parsed : null
  }
  return null
}

/**
 * Normalizes a UInput model-value update for load_factor and clears the raw DOM input
 * when a non-positive value (e.g. "0") is typed while the bound model is already null.
 */
export function applyAccountLoadFactorInputUpdate(
  value: unknown,
  input: ConcurrencyInputLike
): number | null {
  const next = normalizeAccountLoadFactor(value)
  if (next === null) {
    const el = resolveInputElement(input)
    if (el && el.value !== '') {
      el.value = ''
    }
  }
  return next
}
