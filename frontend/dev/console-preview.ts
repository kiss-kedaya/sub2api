import { createHash } from 'node:crypto'
import type { IncomingMessage, ServerResponse } from 'node:http'
import { existsSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import vue from '@vitejs/plugin-vue'
import ui from '@nuxt/ui/vite'
import type { InlineConfig, Plugin } from 'vite'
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
            if (path === '/api/v1/settings/public') {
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
    // Same Nuxt UI options as vite.config.ts.
    plugins: [consolePreviewPlugin(), vue(), ui({
      colorMode: false,
      ui: { colors: { primary: 'neutral', neutral: 'neutral' } },
      icon: { clientBundle: { scan: true } },
      components: { globs: [] },
    })],
    resolve: { alias: { '@runtime/context': resolve(root, 'src/runtime/context.ts'), '@': resolve(root, 'src'), 'vue-i18n': 'vue-i18n/dist/vue-i18n.runtime.esm-bundler.js' } },
    define: { __INTLIFY_JIT_COMPILATION__: true, 'import.meta.env.VITE_API_BASE_URL': JSON.stringify('/api/v1'),
      'import.meta.env.VITE_WS_BASE_URL': 'undefined', 'import.meta.env.VITE_INFINITE_CANVAS_URL': 'undefined' },
    server: { host: '127.0.0.1', port: 4317, strictPort: true, cors: false,
      fs: { strict: true, allow: [root] } },
  }
}
