import { describe, expect, it } from 'vitest'
import { extractPreviewableHtml } from '../scheduledTestHtml'

const documentHtml = '<!DOCTYPE html>\n<html lang="zh-CN">\n<body><svg></svg></body>\n</html>'

describe('extractPreviewableHtml', () => {
  it('accepts plain HTML documents and trims surrounding whitespace', () => {
    expect(extractPreviewableHtml(`\n  ${documentHtml}  \n`)).toBe(documentHtml)
  })

  it('extracts HTML from prose and a markdown html fence', () => {
    const response = `这是可直接运行的HTML文件，用内联SVG绘制动画。\n\`\`\`html\n${documentHtml}\n\`\`\`\n以上为说明文字。`
    expect(extractPreviewableHtml(response)).toBe(documentHtml)
  })

  it('drops prose before and after unfenced HTML', () => {
    const response = `说明文字：\n${documentHtml}\n尾部说明`
    expect(extractPreviewableHtml(response)).toBe(documentHtml)
  })

  it('supports tilde fences and fence languages without html marker', () => {
    const response = `~~~\n${documentHtml}\n~~~`
    expect(extractPreviewableHtml(response)).toBe(documentHtml)
  })

  it('returns null for plain text, JSON and empty responses', () => {
    expect(extractPreviewableHtml('just some text')).toBeNull()
    expect(extractPreviewableHtml('{"result":"ok"}')).toBeNull()
    expect(extractPreviewableHtml('{"html":"<html><body></body></html>"}')).toBeNull()
    expect(extractPreviewableHtml('   ')).toBeNull()
    expect(extractPreviewableHtml(undefined)).toBeNull()
  })

  it('does not render HTML embedded inside JSON fences', () => {
    const response = '结果如下：\n```json\n{"html":"<html><body>json</body></html>"}\n```'
    expect(extractPreviewableHtml(response)).toBeNull()
  })

  it('ignores other fenced code and keeps the unfenced HTML document', () => {
    const response = '输出如下：\n```bash\necho <html>\n```\n' + documentHtml
    expect(extractPreviewableHtml(response)).toBe(documentHtml)
  })

  it('keeps an unterminated HTML document intact', () => {
    expect(extractPreviewableHtml('前言\n<!doctype html><html><body><svg></svg>')).toBe('<!doctype html><html><body><svg></svg>')
  })
})
