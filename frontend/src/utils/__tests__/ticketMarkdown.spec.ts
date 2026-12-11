import { describe, expect, it } from 'vitest'
import { renderTicketMarkdown, stripTicketMarkdownPreview } from '../ticketMarkdown'

describe('ticketMarkdown', () => {
  it('renders headings, bold, lists, nested lists, inline code, blockquotes, and safe links', () => {
    const md = [
      '您好，排查结果如下：',
      '',
      '1. **连续 503 (`No available accounts`) 原因**：绑定在**「Claude 混合号池」**分组，但目前**已恢复正常**。',
      '2. **解决方法**：',
      '   - 切至 **Claude「特价」**（0.8x）',
      '   - 参考 [帮助文档](https://example.test/docs)',
      '',
      '> 注：429/503 失败请求均为 **0 扣费**。',
    ].join('\n')

    const html = renderTicketMarkdown(md)
    expect(html).toContain('<ol>')
    expect(html).toContain('<ul>')
    expect(html).toContain('<strong>连续 503 (<code>No available accounts</code>) 原因</strong>')
    expect(html).toContain('<strong>「Claude 混合号池」</strong>')
    expect(html).toContain('<strong>已恢复正常</strong>')
    expect(html).toContain('<strong>Claude「特价」</strong>')
    expect(html).toContain('<blockquote>')
    expect(html).toContain('href="https://example.test/docs"')
    expect(html).toContain('target="_blank"')
    expect(html).toContain('rel="noopener noreferrer"')
    expect(html).not.toContain('**')
  })

  it('escapes raw HTML as literal visible text without executing or stripping it', () => {
    const html = renderTicketMarkdown('<img src=x onerror=alert(1)> <script>alert(2)</script>')
    expect(html).not.toContain('<img')
    expect(html).not.toContain('<script')
    expect(html).toContain('&lt;img src=x onerror=alert(1)&gt;')
    expect(html).toContain('&lt;script&gt;alert(2)&lt;/script&gt;')
  })

  it('disables external Markdown images and blocks javascript:/data: links', () => {
    const html = renderTicketMarkdown(
      '![tracking](https://evil.example/pixel.png) [click](javascript:alert(1)) [data](data:text/html;base64,abc)',
    )
    expect(html).not.toContain('<img')
    expect(html).not.toContain('javascript:')
    expect(html).not.toContain('data:text/html')
    expect(html).toContain('tracking')
  })

  it('preserves bold markers untouched inside inline code and fenced code blocks', () => {
    const html = renderTicketMarkdown('命令 `**「不要转」**`\n```\n**「代码块」**\n```')
    expect(html).toContain('<code>**「不要转」**</code>')
    expect(html).toContain('<pre><code>**「代码块」**\n</code></pre>')
  })

  it('does not close CJK bold inside inline code spans', () => {
    const withStars = renderTicketMarkdown('表达式**「`2**3`」**结果')
    expect(withStars).toContain('<strong>「<code>2**3</code>」</strong>')
    const control = renderTicketMarkdown('表达式**「`23`」**结果')
    expect(control).toContain('<strong>「<code>23</code>」</strong>')
  })

  it('strips Markdown markers for single-line inbox previews, preserving inline triple-backtick codes and truncated delimiters', () => {
    expect(stripTicketMarkdownPreview('**14:16 原因**：切至 `Claude` [文档](https://example.test)\n- 明细')).toBe(
      '14:16 原因：切至 Claude 文档 明细',
    )
    expect(stripTicketMarkdownPreview('```ECONNRESET```')).toBe('ECONNRESET')
    expect(stripTicketMarkdownPreview('```json\n{"error":"timeout"}\n```')).toBe('{"error":"timeout"}')
    const truncated = '**' + '排查日志说明'.repeat(33)
    expect(truncated.length).toBe(200)
    const cleaned = stripTicketMarkdownPreview(truncated)
    expect(cleaned).not.toContain('**')
    expect(cleaned.startsWith('排查日志说明')).toBe(true)
  })
})
