import { createHash } from 'node:crypto'
import type { IncomingMessage, ServerResponse } from 'node:http'
import { existsSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { deflateSync } from 'node:zlib'
import vue from '@vitejs/plugin-vue'
import ui from '@nuxt/ui/vite'
import type { InlineConfig, Plugin } from 'vite'
import { nuxtUiOptions } from '../nuxt-ui.config'
import { DEMO_TOKEN, DEMO_USER_ID, PREVIEW_LABEL, settings as fixtureSettings } from './fixtures'
import { DEFAULT_SITE_THEME, normalizeSiteTheme, type SiteThemeSettings } from '../src/theme/settings'

// The owner previews every console page here, so the feature-gated sections (risk control,
// on-chain deposits) are switched on; with the fixture defaults the router sends them to settings.
const settings = {
  ...fixtureSettings,
  hide_ccs_import_button: false,
  risk_control_enabled: true,
  crypto_enabled: true,
  teams_enabled: true,
  subsite_enabled: true,
  ai_tools_enabled: true,
  personal_api_key_enabled: true,
  api_key_create_verification_enabled: true,
  bark_notify_enabled: true,
  feishu_notify_enabled: true,
  wecom_notify_enabled: true,
  theme_primary: DEFAULT_SITE_THEME.theme_primary,
  theme_neutral: DEFAULT_SITE_THEME.theme_neutral,
  theme_radius: DEFAULT_SITE_THEME.theme_radius,
  theme_font: DEFAULT_SITE_THEME.theme_font,
  theme_default_mode: DEFAULT_SITE_THEME.theme_default_mode,
}
import { createMockApi, PreviewError } from './mock-api'

export const PREVIEW_MODE = 'console-preview'
const BODY_LIMIT = 64 * 1024
const TICKET_UPLOAD_LIMIT = 5 * 1024 * 1024
const ALIPAY_QR_UPLOAD_LIMIT = 2 * 1024 * 1024

const CRC32_TABLE = (() => {
  const table = new Uint32Array(256)
  for (let i = 0; i < 256; i++) {
    let c = i
    for (let k = 0; k < 8; k++) {
      c = (c & 1) ? (0xedb88320 ^ (c >>> 1)) : (c >>> 1)
    }
    table[i] = c >>> 0
  }
  return table
})()

function crc32(buf: Buffer): number {
  let c = 0xffffffff
  for (let i = 0; i < buf.length; i++) {
    c = CRC32_TABLE[(c ^ buf[i]) & 0xff] ^ (c >>> 8)
  }
  return (c ^ 0xffffffff) >>> 0
}

function pngChunk(type: string, data: Buffer): Buffer {
  const typeBuf = Buffer.from(type, 'ascii')
  const lenBuf = Buffer.alloc(4)
  lenBuf.writeUInt32BE(data.length, 0)
  const crcBuf = Buffer.alloc(4)
  crcBuf.writeUInt32BE(crc32(Buffer.concat([typeBuf, data])), 0)
  return Buffer.concat([lenBuf, typeBuf, data, crcBuf])
}

/**
 * Generates a crisp deterministic 240x240 QR-code-style PNG buffer for local console preview
 * so Alipay payout QR cards and admin manual-payout review modals render cleanly in Light & Dark themes.
 */
function generateDemoQrPng(seed: string): Buffer {
  const modules = 30
  const scale = 8
  const size = modules * scale
  const grid: Array<'w' | 'k' | 'b'> = new Array(modules * modules).fill('w')
  const setCell = (r: number, c: number, color: 'w' | 'k' | 'b') => {
    if (r >= 0 && r < modules && c >= 0 && c < modules) {
      grid[r * modules + c] = color
    }
  }
  const drawFinder = (top: number, left: number) => {
    for (let dr = -1; dr <= 7; dr++) {
      for (let dc = -1; dc <= 7; dc++) {
        const r = top + dr
        const c = left + dc
        if (dr === -1 || dr === 7 || dc === -1 || dc === 7) {
          setCell(r, c, 'w')
        } else if (dr === 0 || dr === 6 || dc === 0 || dc === 6) {
          setCell(r, c, 'k')
        } else if (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4) {
          setCell(r, c, 'k')
        } else {
          setCell(r, c, 'w')
        }
      }
    }
  }

  // Deterministic pseudo-random data modules inside the 26x26 matrix (2-module white quiet zone)
  const digest = createHash('sha256').update(seed).digest()
  for (let r = 2; r < modules - 2; r++) {
    for (let c = 2; c < modules - 2; c++) {
      const idx = (r * 31 + c * 17) & 31
      const bit = (digest[idx] >>> ((r + c) & 7)) & 1
      setCell(r, c, bit ? 'k' : 'w')
    }
  }

  // Timing patterns
  for (let i = 10; i < modules - 10; i++) {
    setCell(8, i, i % 2 === 0 ? 'k' : 'w')
    setCell(i, 8, i % 2 === 0 ? 'k' : 'w')
  }

  // Finder patterns (TL, TR, BL)
  drawFinder(2, 2)
  drawFinder(2, modules - 9)
  drawFinder(modules - 9, 2)

  // Bottom-right alignment pattern (5x5)
  for (let dr = 0; dr < 5; dr++) {
    for (let dc = 0; dc < 5; dc++) {
      const border = dr === 0 || dr === 4 || dc === 0 || dc === 4
      const center = dr === 2 && dc === 2
      setCell(modules - 9 + dr, modules - 9 + dc, border || center ? 'k' : 'w')
    }
  }

  // Center Alipay-blue badge with white quiet frame
  for (let r = 11; r <= 18; r++) {
    for (let c = 11; c <= 18; c++) {
      const isFrame = r === 11 || r === 18 || c === 11 || c === 18
      setCell(r, c, isFrame ? 'w' : 'b')
    }
  }
  // Clean white cross/bar glyph inside the blue badge
  for (let c = 13; c <= 16; c++) setCell(13, c, 'w')
  for (let r = 13; r <= 16; r++) setCell(r, 14, 'w')
  setCell(15, 15, 'w')
  setCell(16, 16, 'w')

  const raw = Buffer.alloc(size * (1 + size * 3))
  for (let y = 0; y < size; y++) {
    const rowOffset = y * (1 + size * 3)
    raw[rowOffset] = 0 // filter None
    const mr = Math.floor(y / scale)
    for (let x = 0; x < size; x++) {
      const mc = Math.floor(x / scale)
      const cell = grid[mr * modules + mc]
      const px = rowOffset + 1 + x * 3
      if (cell === 'k') {
        raw[px] = 0x11
        raw[px + 1] = 0x18
        raw[px + 2] = 0x27
      } else if (cell === 'b') {
        raw[px] = 0x16
        raw[px + 1] = 0x77
        raw[px + 2] = 0xff
      } else {
        raw[px] = 0xff
        raw[px + 1] = 0xff
        raw[px + 2] = 0xff
      }
    }
  }

  const ihdr = Buffer.alloc(13)
  ihdr.writeUInt32BE(size, 0)
  ihdr.writeUInt32BE(size, 4)
  ihdr[8] = 8 // bit depth
  ihdr[9] = 2 // RGB
  ihdr[10] = 0
  ihdr[11] = 0
  ihdr[12] = 0

  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    pngChunk('IHDR', ihdr),
    pngChunk('IDAT', deflateSync(raw)),
    pngChunk('IEND', Buffer.alloc(0)),
  ])
}

function parseMultipartForm(
  raw: Buffer,
  contentType: string,
): {
  fields: Record<string, string>
  file: { fileName: string; mime: string; data: Buffer } | null
} {
  const match = contentType.match(/boundary=(?:"([^"]+)"|([^;\s]+))/i)
  const boundary = match?.[1] || match?.[2]
  if (!boundary) throw new PreviewError(400, '缺少 multipart boundary')
  const marker = Buffer.from(`--${boundary}`)
  const fields: Record<string, string> = {}
  let file: { fileName: string; mime: string; data: Buffer } | null = null

  let pos = raw.indexOf(marker)
  if (pos < 0) throw new PreviewError(400, '无效的 multipart 请求体')

  while (pos >= 0) {
    const afterMarker = pos + marker.length
    if (raw.subarray(afterMarker, afterMarker + 2).toString('ascii') === '--') break
    const headerStart = afterMarker + (raw.subarray(afterMarker, afterMarker + 2).toString('ascii') === '\r\n' ? 2 : 0)
    const sep = raw.indexOf(Buffer.from('\r\n\r\n'), headerStart)
    if (sep < 0) break
    const nextPos = raw.indexOf(Buffer.from(`\r\n--${boundary}`), sep + 4)
    const bodyEnd = nextPos >= 0 ? nextPos : raw.length
    const headersText = raw.subarray(headerStart, sep).toString('utf8')
    const bodyBuf = raw.subarray(sep + 4, bodyEnd)

    const fieldNameMatch = headersText.match(/name="([^"]+)"/i)
    const fileNameMatch = headersText.match(/filename="([^"]*)"/i)
    const mimeMatch = headersText.match(/content-type:\s*([^\r\n;]+)/i)
    const fieldName = fieldNameMatch?.[1] || ''
    if (fileNameMatch || fieldName === 'file') {
      file = {
        fileName: fileNameMatch?.[1] || 'alipay-qr.png',
        mime: (mimeMatch?.[1] || 'image/png').trim().toLowerCase(),
        data: Buffer.from(bodyBuf),
      }
    } else if (fieldName) {
      fields[fieldName] = bodyBuf.toString('utf8')
    }
    pos = nextPos >= 0 ? nextPos + 2 : -1
  }

  return { fields, file }
}

function extensionForImageMime(mime: string): string {
  if (mime === 'image/jpeg') return 'jpg'
  if (mime === 'image/webp') return 'webp'
  if (mime === 'image/gif') return 'gif'
  return 'png'
}

function sendPrivateQrImage(res: ServerResponse, blob: { contentType: string; data: Buffer }) {
  const ext = extensionForImageMime(blob.contentType)
  res.writeHead(200, {
    'Content-Type': blob.contentType,
    'Cache-Control': 'private, no-store',
    Vary: 'Authorization, Cookie',
    'X-Content-Type-Options': 'nosniff',
    'Content-Security-Policy': "default-src 'none'; sandbox",
    'Content-Disposition': `inline; filename="alipay-qr.${ext}"`,
  })
  res.end(blob.data)
}

// Real bundled WebP screenshot (with valid PNG fallback) for seeded demo ticket attachment preview.
const DEMO_TICKET_IMAGE = (() => {
  const samplePath = fileURLToPath(new URL('../src/assets/docs/agent-setup/site-create-key.webp', import.meta.url))
  if (existsSync(samplePath)) {
    return { contentType: 'image/webp', data: readFileSync(samplePath) }
  }
  return {
    contentType: 'image/png',
    data: Buffer.from(
      'iVBORw0KGgoAAAANSUhEUgAAAAQAAAAECAIAAAAmkwkpAAAAEElEQVR4nGNkaGBgYGBgAAAABQABYf1lOAAAAABJRU5ErkJggg==',
      'base64',
    ),
  }
})()

function parseMultipartImage(raw: Buffer, contentType: string): { fileName: string; mime: string; data: Buffer } {
  const match = contentType.match(/boundary=(?:"([^"]+)"|([^;\s]+))/i)
  const boundary = match?.[1] || match?.[2]
  if (!boundary) throw new PreviewError(400, '缺少 multipart boundary')
  const marker = Buffer.from(`--${boundary}`)
  const start = raw.indexOf(marker)
  if (start < 0) throw new PreviewError(400, '无效的 multipart 请求体')
  const headerStart = start + marker.length + 2
  const sep = raw.indexOf(Buffer.from('\r\n\r\n'), headerStart)
  if (sep < 0) throw new PreviewError(400, '无效的上传分段')
  const headersText = raw.subarray(headerStart, sep).toString('utf8')
  const nextBoundary = raw.indexOf(Buffer.from(`\r\n--${boundary}`), sep + 4)
  const bodyBuf = nextBoundary > sep + 4 ? raw.subarray(sep + 4, nextBoundary) : raw.subarray(sep + 4)
  const nameMatch = headersText.match(/filename="([^"]+)"/i)
  const mimeMatch = headersText.match(/content-type:\s*([^\r\n;]+)/i)
  return {
    fileName: nameMatch?.[1] || 'screenshot.png',
    mime: (mimeMatch?.[1] || 'image/png').trim().toLowerCase(),
    data: Buffer.from(bodyBuf),
  }
}

function send(res: ServerResponse, status: number, body: unknown) {
  res.writeHead(status, { 'Content-Type': 'application/json; charset=utf-8', 'Cache-Control': 'no-store' })
  res.end(JSON.stringify(body))
}

export function isLocalRequest(req: IncomingMessage) {
  const address = req.socket.remoteAddress
  const host = `127.0.0.1:${req.socket.localPort}`
  if (address !== '127.0.0.1' && address !== '::ffff:127.0.0.1') return false
  if (req.headers.host !== host) return false
  if (req.headers.origin && req.headers.origin !== `http://${host}`) return false
  if (req.headers['sec-fetch-site'] === 'cross-site') return false
  return !req.headers.forwarded && !req.headers['x-forwarded-host'] && !req.headers['x-forwarded-for']
}

async function readBody(req: IncomingMessage): Promise<Record<string, unknown>> {
  if (!['POST', 'PUT', 'PATCH'].includes(req.method || '')) return {}
  if (Number(req.headers['content-length'] || 0) > BODY_LIMIT) throw new PreviewError(413, '演示请求体过大')
  const chunks: Buffer[] = []
  let size = 0
  for await (const chunk of req) {
    size += Buffer.byteLength(chunk)
    if (size > BODY_LIMIT) throw new PreviewError(413, '演示请求体过大')
    chunks.push(Buffer.from(chunk))
  }
  if (!size) return {}
  if (!req.headers['content-type']?.startsWith('application/json')) throw new PreviewError(415, '演示接口仅接受 JSON')
  try {
    const body: unknown = JSON.parse(Buffer.concat(chunks).toString('utf8'))
    if (!body || typeof body !== 'object' || Array.isArray(body)) throw new Error('object required')
    return body as Record<string, unknown>
  } catch { throw new PreviewError(400, '无效的 JSON 请求体') }
}

export function consolePreviewPlugin(): Plugin {
  const api = createMockApi()
  let previewTheme: SiteThemeSettings = { ...DEFAULT_SITE_THEME }
  let nextAttachmentId = 502
  const ticketAttachmentBlobs = new Map<number, { contentType: string; data: Buffer }>([
    [501, DEMO_TICKET_IMAGE],
  ])
  let nextAlipayQrSeq = 1
  const alipayQrBlobs = new Map<string, { contentType: string; data: Buffer }>([
    ['seed-alipay-qr-current', { contentType: 'image/png', data: generateDemoQrPng('subsite-101-current-qr') }],
    ['seed-alipay-qr-aff-current', { contentType: 'image/png', data: generateDemoQrPng('affiliate-user-current-qr') }],
    ['seed-alipay-qr-7101', { contentType: 'image/png', data: generateDemoQrPng('subsite-101-withdrawal-7101') }],
    ['seed-alipay-qr-7105', { contentType: 'image/png', data: generateDemoQrPng('subsite-101-withdrawal-7105') }],
    ['seed-alipay-qr-7202', { contentType: 'image/png', data: generateDemoQrPng('affiliate-withdrawal-7202') }],
  ])
  let active = false
  return {
    name: 'local-console-preview',
    apply: 'serve',
    enforce: 'pre',
    configResolved(config) {
      active = config.command === 'serve' && config.mode === PREVIEW_MODE
      if (!active) return
      if (config.server.host !== '127.0.0.1' || config.server.https || config.server.proxy ||
          config.server.cors !== false || config.server.strictPort !== true || config.server.hmr === false) {
        throw new Error('Console preview requires HTTP on 127.0.0.1 with strictPort, no CORS or proxy')
      }
    },
    configureServer(server) {
      if (!active) return
      // Vite handles upgrades outside Connect; apply the same boundary to HMR.
      server.httpServer?.prependListener('upgrade', (req, socket) => {
        if (!isLocalRequest(req) || req.headers['sec-websocket-protocol'] !== 'vite-hmr') socket.destroy()
      })
      server.middlewares.use((req, res, next) => {
        if (!isLocalRequest(req)) {
          send(res, 403, { code: 403, message: '仅允许本机同源预览请求' })
          return
        }
        const host = req.headers.host!
        res.setHeader('Content-Security-Policy', [
          "default-src 'self'", "script-src 'self' 'unsafe-inline'", "style-src 'self' 'unsafe-inline'",
          "img-src 'self' data: blob:", "font-src 'self' data:",
          `connect-src 'self' ws://${host}`, "object-src 'none'", "frame-src 'none'",
          "frame-ancestors 'none'", "base-uri 'self'", "form-action 'self'",
        ].join('; '))
        res.setHeader('X-Content-Type-Options', 'nosniff')
        res.setHeader('Referrer-Policy', 'no-referrer')
        res.setHeader('X-Console-Preview', 'local-demo')
        res.setHeader('Cache-Control', 'no-store')
        let url: URL
        let path: string
        try {
          if (!req.url?.startsWith('/') || req.url.startsWith('//') || req.url.includes('\\')) throw new Error('invalid path')
          url = new URL(req.url, `http://${host}`)
          path = decodeURIComponent(url.pathname).replace(/\/+$/, '') || '/'
        } catch {
          send(res, 400, { code: 400, message: '无效的预览请求地址' })
          return
        }
        if (path === '/') {
          res.writeHead(302, { Location: '/dashboard' })
          res.end()
          return
        }
        if (path === '/admin/keys') {
          res.writeHead(302, { Location: '/keys' })
          res.end()
          return
        }
        if (path === '/__preview/admin' || path === '/__preview/user') {
          const role = path.endsWith('/admin') ? 'admin' : 'user'
          api.handle('POST', '/api/v1/__preview/role', new URLSearchParams(), { role })
          // Only admin id 1 is a full admin; other admin ids are observers limited to /admin/usage.
          api.user.id = role === 'admin' ? 1 : DEMO_USER_ID
          res.writeHead(302, { Location: role === 'admin' ? '/admin/dashboard' : '/dashboard' })
          res.end()
          return
        }
        if (!/^\/(api|v1|v1beta|setup)(\/|$)/i.test(path)) { next(); return }
        if (req.method === 'POST' && /^\/api\/v1\/(?:admin\/)?tickets\/attachments$/.test(path)) {
          void (async () => {
            try {
              api.assertCanUploadTicketAttachment(path.startsWith('/api/v1/admin/'))
              const ct = String(req.headers['content-type'] || '')
              if (!ct.toLowerCase().startsWith('multipart/form-data')) {
                throw new PreviewError(415, '图片上传仅接受 multipart/form-data')
              }
              const chunks: Buffer[] = []
              let size = 0
              for await (const chunk of req) {
                size += Buffer.byteLength(chunk)
                if (size > TICKET_UPLOAD_LIMIT) throw new PreviewError(413, '演示图片超过 5MB 上限')
                chunks.push(Buffer.from(chunk))
              }
              const parsed = parseMultipartImage(Buffer.concat(chunks), ct)
              const id = nextAttachmentId++
              const safeMime = ['image/png', 'image/jpeg', 'image/webp', 'image/gif'].includes(parsed.mime)
                ? parsed.mime
                : 'image/png'
              ticketAttachmentBlobs.set(id, { contentType: safeMime, data: parsed.data })
              const meta = {
                id,
                file_name: parsed.fileName,
                content_type: safeMime,
                size_bytes: parsed.data.length,
                width: 640,
                height: 360,
                created_at: new Date().toISOString(),
              }
              api.registerTicketAttachment(meta)
              send(res, 200, { code: 0, message: '本地演示数据', data: meta })
            } catch (error) {
              const status = error instanceof PreviewError ? error.status : 500
              const payload: Record<string, unknown> = {
                code: status,
                message: error instanceof PreviewError ? error.message : '演示图片上传失败',
              }
              if (error instanceof PreviewError && error.reason) {
                payload.reason = error.reason
              }
              if (error instanceof PreviewError && error.metadata) {
                payload.metadata = error.metadata
              }
              send(res, status, payload)
            }
          })()
          return
        }
        const delAttachment = path.match(/^\/api\/v1\/(?:admin\/)?tickets\/attachments\/(\d+)$/)
        if (req.method === 'DELETE' && delAttachment) {
          const id = Number(delAttachment[1])
          ticketAttachmentBlobs.delete(id)
          api.unregisterTicketAttachment(id)
          send(res, 200, { code: 0, message: '本地演示数据', data: { deleted: true } })
          return
        }
        const getAttachment = path.match(/^\/api\/v1\/(?:admin\/)?tickets\/\d+\/attachments\/(\d+)$/)
        if (req.method === 'GET' && getAttachment) {
          const blob = ticketAttachmentBlobs.get(Number(getAttachment[1]))
          if (!blob) {
            send(res, 404, { code: 404, message: '演示工单图片不存在' })
            return
          }
          res.writeHead(200, {
            'Content-Type': blob.contentType,
            'Cache-Control': 'private, no-store',
            'X-Content-Type-Options': 'nosniff',
          })
          res.end(blob.data)
          return
        }
        const invoiceDownload = path.match(/^\/api\/v1\/(admin\/)?payment\/invoices\/(\d+)\/download$/)
        if (req.method === 'GET' && invoiceDownload) {
          try {
            const isAdmin = Boolean(invoiceDownload[1])
            const id = Number(invoiceDownload[2])
            const format = url.searchParams.get('format') || 'pdf'
            const file = api.downloadInvoice(id, isAdmin, format)
            res.writeHead(200, {
              'Content-Type': file.contentType,
              'Content-Disposition': `attachment; filename="${file.filename}"`,
              'Cache-Control': 'private, no-store',
              'X-Content-Type-Options': 'nosniff',
            })
            res.end(file.data)
          } catch (error) {
            const status = error instanceof PreviewError ? error.status : 500
            const payload: Record<string, unknown> = {
              code: status,
              message: error instanceof PreviewError ? error.message : '演示发票下载失败',
            }
            if (error instanceof PreviewError && error.reason) {
              payload.reason = error.reason
            }
            send(res, status, payload)
          }
          return
        }
        if (req.method === 'GET' && path === '/api/v1/subsite-admin/usage/export') {
          const csv = api.exportSubsiteUsageCsv(url.searchParams)
          res.writeHead(200, {
            'Content-Type': 'text/csv; charset=utf-8',
            'Content-Disposition': 'attachment; filename="subsite_usage.csv"',
            'Cache-Control': 'no-store',
          })
          res.end(csv)
          return
        }
        const usageExportDownload = path.match(/^\/api\/v1\/(admin\/)?usage\/exports\/(\d+)\/download$/)
        if (req.method === 'GET' && usageExportDownload) {
          try {
            const isAdmin = Boolean(usageExportDownload[1])
            const id = Number(usageExportDownload[2])
            const file = api.downloadUsageExport(id, isAdmin)
            res.writeHead(200, {
              'Content-Type': file.contentType,
              'Content-Disposition': `attachment; filename="${file.filename}"`,
              'Cache-Control': 'private, no-store',
              'X-Content-Type-Options': 'nosniff',
            })
            res.end(file.data)
          } catch (error) {
            const status = error instanceof PreviewError ? error.status : 500
            const payload: Record<string, unknown> = {
              code: status,
              message: error instanceof Error ? error.message : 'Download failed',
            }
            if (error instanceof PreviewError && error.reason) {
              payload.reason = error.reason
            }
            send(res, status, payload)
          }
          return
        }
        if (
          req.method === 'POST' &&
          (path === '/api/v1/subsite-admin/payout-account/alipay-qr' || path === '/api/v1/user/aff/payout-account/alipay-qr')
        ) {
          const isAffiliateQr = path === '/api/v1/user/aff/payout-account/alipay-qr'
          void (async () => {
            try {
              const ct = String(req.headers['content-type'] || '')
              if (!ct.toLowerCase().startsWith('multipart/form-data')) {
                throw new PreviewError(415, '收款码上传仅接受 multipart/form-data')
              }
              const chunks: Buffer[] = []
              let size = 0
              for await (const chunk of req) {
                size += Buffer.byteLength(chunk)
                if (size > ALIPAY_QR_UPLOAD_LIMIT) {
                  throw new PreviewError(413, '收款码图片不能超过 2MB')
                }
                chunks.push(Buffer.from(chunk))
              }
              const parsed = parseMultipartForm(Buffer.concat(chunks), ct)
              if (!parsed.file || parsed.file.data.length === 0) {
                throw new PreviewError(400, '请上传有效的收款码图片文件', 'FILE_REQUIRED')
              }
              const headAscii = parsed.file.data.subarray(0, 64).toString('utf8').trimStart().toLowerCase()
              if (
                parsed.file.mime.includes('svg') ||
                parsed.file.fileName.toLowerCase().endsWith('.svg') ||
                headAscii.startsWith('<svg') ||
                headAscii.startsWith('<?xml')
              ) {
                throw new PreviewError(400, '出于安全原因禁止上传 SVG 图片，请上传 PNG/JPG/WebP/GIF', 'SVG_FORBIDDEN')
              }
              const allowedMimes = ['image/png', 'image/jpeg', 'image/webp', 'image/gif']
              if (!allowedMimes.includes(parsed.file.mime)) {
                throw new PreviewError(400, '仅支持 PNG、JPEG、WebP 或 GIF 图片格式', 'UNSUPPORTED_IMAGE_FORMAT')
              }
              const sha256 = createHash('sha256').update(parsed.file.data).digest('hex')
              const blobKey = `uploaded-alipay-qr-${nextAlipayQrSeq++}`
              const payload = {
                mime: parsed.file.mime,
                sha256,
                width: 240,
                height: 240,
                alipay_account_name: parsed.fields.alipay_account_name,
                verify_method: parsed.fields.verify_method || '',
                verify_code: parsed.fields.verify_code || '',
                blobKey,
              }
              const updated = isAffiliateQr
                ? api.uploadAffiliatePayoutAlipayQR(payload)
                : api.uploadSubsitePayoutAlipayQR(payload)
              alipayQrBlobs.set(blobKey, { contentType: parsed.file.mime, data: parsed.file.data })
              send(res, 200, { code: 0, message: '本地演示数据', data: updated })
            } catch (error) {
              const status = error instanceof PreviewError ? error.status : 500
              const payload: Record<string, unknown> = {
                code: status,
                message: error instanceof PreviewError ? error.message : '演示收款码上传失败',
              }
              if (error instanceof PreviewError && error.reason) {
                payload.reason = error.reason
              }
              send(res, status, payload)
            }
          })()
          return
        }
        if (
          req.method === 'GET' &&
          (path === '/api/v1/subsite-admin/payout-account/alipay-qr' || path === '/api/v1/user/aff/payout-account/alipay-qr')
        ) {
          const isAffiliateQr = path === '/api/v1/user/aff/payout-account/alipay-qr'
          const ref = isAffiliateQr ? api.getAffiliatePayoutAlipayQRKey() : api.getSubsitePayoutAlipayQRKey()
          const blob = ref ? alipayQrBlobs.get(ref.blobKey) : undefined
          if (!blob || !ref) {
            send(res, 404, { code: 404, message: '尚未上传支付宝收款码' })
            return
          }
          const expectedSha = (url.searchParams.get('sha256') || '').trim().toLowerCase()
          if (expectedSha && ref.sha256 && expectedSha !== ref.sha256.trim().toLowerCase()) {
            send(res, 409, {
              code: 409,
              reason: isAffiliateQr ? 'PAYOUT_ACCOUNT_CHANGED' : 'SUBSITE_PAYOUT_ACCOUNT_CHANGED',
              message: '收款码已更新，请重新加载',
            })
            return
          }
          sendPrivateQrImage(res, blob)
          return
        }
        const withdrawalQrMatch = path.match(
          /^\/api\/v1\/(admin\/withdrawals|admin\/subsites\/withdrawals|subsite-admin\/withdrawals|user\/aff\/withdrawals)\/(\d+)\/alipay-qr$/,
        )
        if (req.method === 'GET' && withdrawalQrMatch) {
          const scope =
            withdrawalQrMatch[1].startsWith('admin/')
              ? 'admin'
              : withdrawalQrMatch[1] === 'user/aff/withdrawals'
                ? 'affiliate'
                : 'subsite'
          const withdrawalId = Number(withdrawalQrMatch[2])
          const ref = api.getWithdrawalAlipayQRKey(withdrawalId, scope)
          const blob = ref ? alipayQrBlobs.get(ref.blobKey) : undefined
          if (!blob) {
            send(res, 404, { code: 404, message: '该提现记录无支付宝收款码快照' })
            return
          }
          sendPrivateQrImage(res, blob)
          return
        }
        const subsiteTestMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/accounts\/(\d+)\/test$/)
        if (req.method === 'POST' && subsiteTestMatch) {
          void (async () => {
            try {
              const body = await readBody(req)
              const account = api.handle(
                'POST',
                `/api/v1/subsite-admin/self-operated/accounts/${subsiteTestMatch[1]}/test`,
                new URLSearchParams(),
                body,
              ) as { id: number; name: string; platform: string }
              const model = typeof body.model_id === 'string' && body.model_id.trim()
                ? body.model_id.trim()
                : account.platform === 'openai'
                  ? 'gpt-5'
                  : 'claude-sonnet-4-6'
              res.writeHead(200, {
                'Content-Type': 'text/event-stream; charset=utf-8',
                'Cache-Control': 'no-cache, no-store',
                Connection: 'keep-alive',
              })
              const events = [
                { type: 'test_start', model },
                { type: 'content', text: `Local preview probe OK for #${account.id} (${account.name}) using ${model}.` },
                { type: 'test_complete', success: true },
              ]
              for (const evt of events) {
                res.write(`data: ${JSON.stringify(evt)}\n\n`)
              }
              res.end()
            } catch (error) {
              const status = error instanceof PreviewError ? error.status : 500
              const payload: Record<string, unknown> = {
                code: status,
                message: error instanceof PreviewError ? error.message : '演示测试请求失败',
              }
              if (error instanceof PreviewError && error.reason) {
                payload.reason = error.reason
              }
              send(res, status, payload)
            }
          })()
          return
        }
        if (req.method === 'GET' && path === '/api/v1/subsite-admin/self-operated/accounts/upstream-billing-rates') {
          try {
            const result = api.handle('GET', path, url.searchParams, {})
            const etag = `"${createHash('sha256').update(JSON.stringify(result)).digest('hex')}"`
            const ifNoneMatch =
              typeof req.headers['if-none-match'] === 'string' ? req.headers['if-none-match'].trim() : ''
            const matched =
              ifNoneMatch === '*' ||
              ifNoneMatch
                .split(',')
                .map((tag) => tag.trim().replace(/^W\//i, ''))
                .includes(etag)
            if (matched) {
              res.writeHead(304, {
                'Cache-Control': 'private, no-cache',
                ETag: etag,
              })
              res.end()
              return
            }
            res.writeHead(200, {
              'Content-Type': 'application/json; charset=utf-8',
              'Cache-Control': 'private, no-cache',
              ETag: etag,
            })
            res.end(JSON.stringify({ code: 0, message: '本地演示数据', data: result }))
          } catch (error) {
            const status = error instanceof PreviewError ? error.status : 500
            send(res, status, {
              code: status,
              message: error instanceof PreviewError ? error.message : '演示请求处理失败',
            })
          }
          return
        }
        void (async () => {
          try {
            const body = await readBody(req)
            let result: unknown
            if (path === '/api/v1/admin/settings/theme') {
              if (req.method === 'GET') {
                result = { ...previewTheme }
              } else if (req.method === 'PUT') {
                previewTheme = normalizeSiteTheme({ ...previewTheme, ...body })
                result = { ...previewTheme }
              } else {
                throw new PreviewError(405, '演示主题接口仅支持 GET / PUT')
              }
            } else {
              result = api.handle(req.method || 'GET', path, url.searchParams, body, {
                authorization: typeof req.headers.authorization === 'string' ? req.headers.authorization : '',
                'x-goog-api-key': typeof req.headers['x-goog-api-key'] === 'string' ? req.headers['x-goog-api-key'] : '',
                'idempotency-key': typeof req.headers['idempotency-key'] === 'string' ? req.headers['idempotency-key'] : '',
              })
            }
            if (path === '/api/v1/settings/public' && url.searchParams.get('changelog') !== '1') {
              result = {
                ...settings,
                ...(result && typeof result === 'object' ? (result as Record<string, unknown>) : {}),
                ...previewTheme,
                api_base_url: `http://${host}`,
              }
            }
            const raw = path === '/setup/status' || path.startsWith('/v1/') || path.startsWith('/v1beta/')
            send(res, 200, raw ? result : { code: 0, message: '本地演示数据', data: result })
          } catch (error) {
            const status = error instanceof PreviewError ? error.status : 500
            const payload: Record<string, unknown> = {
              code: status,
              message: error instanceof PreviewError ? error.message : '演示请求处理失败',
            }
            if (error instanceof PreviewError && error.reason) {
              payload.reason = error.reason
            }
            if (error instanceof PreviewError && error.metadata) {
              payload.metadata = error.metadata
            }
            send(res, status, payload)
          }
        })()
      })
    },
    transformIndexHtml: {
      order: 'pre',
      handler(html) {
        if (!active) return html
        const json = (value: unknown) => JSON.stringify(value).replace(/</g, '\\u003c')
        return {
          html: html.replace(/<title>[^<]*<\/title>/i, `<title>AI API Gateway · ${PREVIEW_LABEL}</title>`),
          // 'head', not 'head-prepend': this script carries Chinese text, and putting it before
          // <meta charset> pushes the charset past the first 1024 bytes, so a zh-CN browser decodes
          // the page as GBK and the string literals break.
          tags: [{ tag: 'script', injectTo: 'head', children: `
            window.__APP_CONFIG__ = ${json({ ...settings, ...previewTheme })};
            window.__APP_CONFIG__.api_base_url = location.origin;
            localStorage.setItem('auth_token', ${json(DEMO_TOKEN)});
            localStorage.setItem('auth_user', ${json(JSON.stringify(api.user))});
            localStorage.removeItem('refresh_token');
            localStorage.removeItem('token_expires_at');
            localStorage.removeItem('pending_auth_session');
            if (!localStorage.getItem('theme')) localStorage.setItem('theme', 'system');
            if (!localStorage.getItem('app_locale')) localStorage.setItem('app_locale', 'zh');
            localStorage.setItem('user_guide_${api.user.id}_user_v4_interactive', 'true');
            localStorage.setItem('admin_guide_${api.user.id}_admin_v4_interactive', 'true');
            document.documentElement.classList.toggle('dark', localStorage.getItem('theme') === 'dark' || (localStorage.getItem('theme') === 'system' && window.matchMedia?.('(prefers-color-scheme: dark)').matches));
            document.documentElement.lang = localStorage.getItem('app_locale');
            document.addEventListener('DOMContentLoaded', function() {
              function labelTitle() {
                if (!document.title.includes(${json(PREVIEW_LABEL)})) document.title += ' · ' + ${json(PREVIEW_LABEL)};
              }
              labelTitle();
              new MutationObserver(labelTitle).observe(document.querySelector('title'), { childList: true });
            }, { once: true });
            function hasUnsafeHrefChars(value) {
              for (var i = 0; i < value.length; i += 1) {
                var code = value.charCodeAt(i);
                if (code < 0x20 || code === 0x7f || code === 0x5c) return true;
              }
              return false;
            }
            document.addEventListener('click', function(event) {
              var anchor = event.target instanceof Element ? event.target.closest('a[href]') : null;
              if (!anchor) return;
              try {
                var attrHref = typeof anchor.getAttribute === 'function' ? String(anchor.getAttribute('href') || '') : '';
                var resolvedHref = String(anchor.href || '');
                if (hasUnsafeHrefChars(attrHref) || hasUnsafeHrefChars(resolvedHref)) {
                  event.preventDefault(); event.stopImmediatePropagation();
                  return;
                }
                var targetUrl = new URL(resolvedHref, location.href);
                if (targetUrl.protocol === 'ccswitch:') return;
                if (targetUrl.protocol === 'magpie:') return;
                if (targetUrl.origin !== location.origin) {
                  event.preventDefault(); event.stopImmediatePropagation();
                }
              } catch (e) {
                event.preventDefault(); event.stopImmediatePropagation();
              }
            }, true);
          ` }],
        }
      },
    },
  }
}

export function consolePreviewConfig(): InlineConfig {
  const root = fileURLToPath(new URL('../', import.meta.url))
  const emptyEnvDir = resolve(root, 'dev/.no-env-files')
  if (existsSync(emptyEnvDir)) throw new Error('Reserved preview env directory must not exist')
  return {
    root,
    envFile: false,
    // Vite 5 only honors envFile from inline config; also protect direct CLI use.
    envDir: emptyEnvDir,
    // Do not expose inherited VITE_* variables in this isolated mode either.
    envPrefix: '__CONSOLE_PREVIEW_NO_ENV__',
    cacheDir: resolve(root, 'dev/.cache/vite'),
    // The app pins @vueuse/core 10 while Nuxt UI needs 14. Vite's dep optimizer keys pre-bundled deps by
    // bare name, so Nuxt UI's raw .vue files would get the app's v10 copy (no `createRef`). Excluding both
    // packages lets each importer resolve its own version.
    optimizeDeps: { exclude: ['@vueuse/core', '@vueuse/shared'] },
    // Same Nuxt UI options as vite.config.ts (nuxt-ui.config.ts) so local preview renders
    // the exact badge/card/modal/switch/input slot overrides shipped to production.
    plugins: [consolePreviewPlugin(), vue(), ui(nuxtUiOptions)],
    resolve: { alias: { '@runtime/context': resolve(root, 'src/runtime/context.ts'), '@': resolve(root, 'src'), 'vue-i18n': 'vue-i18n/dist/vue-i18n.runtime.esm-bundler.js' } },
    define: { __INTLIFY_JIT_COMPILATION__: true, 'import.meta.env.VITE_API_BASE_URL': JSON.stringify('/api/v1'),
      'import.meta.env.VITE_WS_BASE_URL': 'undefined', 'import.meta.env.VITE_INFINITE_CANVAS_URL': 'undefined' },
    server: { host: '127.0.0.1', port: 4317, strictPort: true, cors: false,
      fs: { strict: true, allow: [root] } },
  }
}
