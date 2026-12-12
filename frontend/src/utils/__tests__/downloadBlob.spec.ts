import { afterEach, describe, expect, it, vi } from 'vitest'
import { downloadBlob } from '../downloadBlob'

describe('downloadBlob', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('creates an object URL, triggers an anchor download, and revokes the URL', () => {
    vi.useFakeTimers()
    const originalCreateObjectURL = URL.createObjectURL
    const originalRevokeObjectURL = URL.revokeObjectURL
    const createObjectURL = vi.fn(() => 'blob:test-download')
    const revokeObjectURL = vi.fn()
    URL.createObjectURL = createObjectURL
    URL.revokeObjectURL = revokeObjectURL

    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    const appendSpy = vi.spyOn(document.body, 'appendChild')
    const removeSpy = vi.spyOn(document.body, 'removeChild')

    try {
      const blob = new Blob(['hello'], { type: 'text/plain' })
      downloadBlob(blob, 'hello.txt')

      expect(createObjectURL).toHaveBeenCalledWith(blob)
      expect(appendSpy).toHaveBeenCalledTimes(1)
      const link = appendSpy.mock.calls[0]?.[0] as HTMLAnchorElement
      expect(link.tagName).toBe('A')
      expect(link.href).toBe('blob:test-download')
      expect(link.download).toBe('hello.txt')
      expect(clickSpy).toHaveBeenCalledTimes(1)
      expect(removeSpy).toHaveBeenCalledWith(link)
      expect(revokeObjectURL).not.toHaveBeenCalled()

      vi.advanceTimersByTime(1000)
      expect(revokeObjectURL).toHaveBeenCalledWith('blob:test-download')
    } finally {
      URL.createObjectURL = originalCreateObjectURL
      URL.revokeObjectURL = originalRevokeObjectURL
    }
  })
})
