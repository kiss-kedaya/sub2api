#!/usr/bin/env node
/**
 * Subsite Owner Console step-up call-site scanner.
 *
 * Enumerates every `/subsite-admin/*` API call site in `src/api/subsiteAdmin.ts`
 * that may return a 403 STEP_UP_REQUIRED response: all write methods
 * (POST/PUT/PATCH/DELETE) plus sensitive reads (export / attachments / security
 * config / user api-keys / clawback preview).
 *
 * Regenerate the baseline:
 *   UPDATE_SUBSITE_STEP_UP_BASELINE=1 pnpm exec vitest run src/api/__tests__/subsiteAdmin.stepUpCoverage.spec.ts
 *
 * Standalone report:
 *   node scripts/subsite-stepup-call-sites.mjs [--json]
 */
import { readFileSync } from 'node:fs'
import { dirname, join, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const HERE = dirname(fileURLToPath(import.meta.url))
const FRONTEND_ROOT = resolve(HERE, '..')
const SUBSITE_API_FILE = join(FRONTEND_ROOT, 'src', 'api', 'subsiteAdmin.ts')
const BASELINE_FILE = join(FRONTEND_ROOT, 'src', 'api', 'subsiteAdmin.stepUpCallSites.baseline.json')

/** GET endpoints whose response exposes secrets, attachments, or bulk export data. */
const SENSITIVE_GET_PATTERNS = [
  /\/export(?:\/|$|\?)/,
  /\/attachments\//,
  /\/security(?:\/|$|\?)/,
  /\/api-keys(?:\/|$|\?)/,
  /\/clawback-preview(?:\/|$|\?)/,
]

const WRITE_METHODS = new Set(['post', 'put', 'patch', 'delete'])

function ownerNameOf(source, callIndex) {
  const before = source.slice(0, callIndex)
  const lines = before.split(/\r?\n/)
  for (let i = lines.length - 1; i >= 0; i -= 1) {
    const line = lines[i]
    let match = line.match(/^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s+([A-Za-z0-9_$]+)/)
    if (match) return match[1]
    match = line.match(
      /^\s*(?:export\s+)?const\s+([A-Za-z0-9_$]+)\s*(?::[^=]+)?=\s*(?:async\s*)?(?:\([^)]*\)|[A-Za-z0-9_$]+)\s*=>/,
    )
    if (match) return match[1]
    match = line.match(/^\s{2,}(?:async\s+)?([A-Za-z0-9_$]+)\s*\([^)]*\)\s*\{/)
    if (match) return match[1]
  }
  return '<module>'
}

/**
 * Skip optional TypeScript generic type arguments `<...>` supporting nested
 * angle brackets (`PaginatedResponse<Foo>`), then find the opening `(`.
 */
function findCallOpenParen(source, startIdx) {
  let i = startIdx
  while (i < source.length && /\s/.test(source[i])) i += 1
  if (source[i] === '<') {
    let depth = 0
    let quote = null
    while (i < source.length) {
      const ch = source[i]
      if (quote) {
        if (ch === '\\') {
          i += 2
          continue
        }
        if (ch === quote) quote = null
      } else if (ch === '\'' || ch === '"' || ch === '`') {
        quote = ch
      } else if (ch === '<') {
        depth += 1
      } else if (ch === '>') {
        // Ignore arrow `=>` inside function type annotations
        if (source[i - 1] !== '=') {
          depth -= 1
          if (depth === 0) {
            i += 1
            break
          }
        }
      }
      i += 1
    }
    while (i < source.length && /\s/.test(source[i])) i += 1
  }
  return source[i] === '(' ? i : -1
}

function findMatchingCloseParen(source, openParenIdx) {
  let depth = 0
  let quote = null
  for (let i = openParenIdx; i < source.length; i += 1) {
    const ch = source[i]
    if (quote) {
      if (ch === '\\') {
        i += 1
        continue
      }
      if (ch === quote) quote = null
      continue
    }
    if (ch === '/' && source[i + 1] === '/') {
      const nl = source.indexOf('\n', i + 2)
      if (nl === -1) return -1
      i = nl
      continue
    }
    if (ch === '/' && source[i + 1] === '*') {
      const end = source.indexOf('*/', i + 2)
      if (end === -1) return -1
      i = end + 1
      continue
    }
    if (ch === '\'' || ch === '"' || ch === '`') {
      quote = ch
      continue
    }
    if (ch === '(') depth += 1
    else if (ch === ')') {
      depth -= 1
      if (depth === 0) return i
    }
  }
  return -1
}

function stripLeadingTrivia(text) {
  let i = 0
  while (i < text.length) {
    if (/\s/.test(text[i])) {
      i += 1
      continue
    }
    if (text[i] === '/' && text[i + 1] === '/') {
      const nl = text.indexOf('\n', i + 2)
      i = nl === -1 ? text.length : nl + 1
      continue
    }
    if (text[i] === '/' && text[i + 1] === '*') {
      const end = text.indexOf('*/', i + 2)
      if (end === -1) return ''
      i = end + 2
      continue
    }
    break
  }
  return text.slice(i)
}

function stripCommentsPreservingStrings(text) {
  let out = ''
  let quote = null
  for (let i = 0; i < text.length; i += 1) {
    const ch = text[i]
    if (quote) {
      out += ch
      if (ch === '\\' && i + 1 < text.length) {
        out += text[i + 1]
        i += 1
        continue
      }
      if (ch === quote) quote = null
      continue
    }
    if (ch === '/' && text[i + 1] === '/') {
      const nl = text.indexOf('\n', i + 2)
      if (nl === -1) break
      out += '\n'
      i = nl
      continue
    }
    if (ch === '/' && text[i + 1] === '*') {
      const end = text.indexOf('*/', i + 2)
      if (end === -1) break
      out += ' '
      i = end + 1
      continue
    }
    if (ch === '\'' || ch === '"' || ch === '`') {
      quote = ch
    }
    out += ch
  }
  return out
}

function firstStringArg(callBody) {
  const trimmed = stripLeadingTrivia(callBody)
  const match = trimmed.match(/^(['"`])((?:\\.|(?!\1)[\s\S])*)\1/)
  return match ? match[2] : ''
}

function escapeRegExp(value) {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

function resolveSilentStepUpHelperPattern(source) {
  const names = new Set(['withSilentStepUp'])
  const importRe = /import\s*\{([^}]*)\}\s*from\s*['"][^'"]*silentStepUp['"]/g
  let importMatch
  while ((importMatch = importRe.exec(source)) !== null) {
    for (const part of importMatch[1].split(',')) {
      const aliasMatch = part.trim().match(/^withSilentStepUp\s+as\s+([A-Za-z0-9_$]+)$/)
      if (aliasMatch) names.add(aliasMatch[1])
    }
  }
  const helperAlt = [...names].map(escapeRegExp).join('|')
  return new RegExp(`\\bSILENT_STEP_UP\\b|\\bsilentStepUp\\s*:|\\b(?:${helperAlt})\\s*\\(`)
}

export function normalizeRouteTemplate(rawPath) {
  return rawPath
    .replace(/^\/api\/v1/, '')
    .replace(/\$\{[^}]+\}/g, ':param')
    .replace(/:[A-Za-z0-9_]+/g, ':param')
    .replace(/\/+$/, '')
}

/**
 * Scan every `apiClient.(get|post|put|patch|delete)` call in `src/api/subsiteAdmin.ts`.
 */
export function scanAllSubsiteAdminCalls(file = SUBSITE_API_FILE) {
  const source = readFileSync(file, 'utf8')
  const silentStepUpRe = resolveSilentStepUpHelperPattern(source)
  const calls = []
  const pattern = /apiClient\s*\.\s*(get|post|put|patch|delete)\b/g
  let match
  while ((match = pattern.exec(source)) !== null) {
    const method = match[1].toLowerCase()
    const openParen = findCallOpenParen(source, pattern.lastIndex)
    if (openParen === -1) continue
    const closeParen = findMatchingCloseParen(source, openParen)
    const callBody = closeParen === -1 ? source.slice(openParen + 1) : source.slice(openParen + 1, closeParen)
    const rawPath = firstStringArg(callBody)
    if (!rawPath.startsWith('/subsite-admin')) continue
    const codeBody = stripCommentsPreservingStrings(callBody)
    calls.push({
      file: relative(FRONTEND_ROOT, file).replace(/\\/g, '/'),
      owner: ownerNameOf(source, match.index),
      method: method.toUpperCase(),
      path: rawPath,
      normalizedPath: normalizeRouteTemplate(rawPath),
      usesSilentStepUp: silentStepUpRe.test(codeBody),
    })
  }
  return calls.sort((a, b) => {
    const ka = `${a.file}|${a.owner}|${a.method}|${a.path}`
    const kb = `${b.file}|${b.owner}|${b.method}|${b.path}`
    return ka < kb ? -1 : ka > kb ? 1 : 0
  })
}

export function scanSubsiteAdminCallSites(file = SUBSITE_API_FILE) {
  return scanAllSubsiteAdminCalls(file).filter((entry) => {
    const method = entry.method.toLowerCase()
    if (WRITE_METHODS.has(method)) return true
    return method === 'get' && SENSITIVE_GET_PATTERNS.some((re) => re.test(entry.path))
  })
}

export function serializeSubsiteCallSite(entry) {
  return `${entry.method} ${entry.path} :: ${entry.file}#${entry.owner}`
}

export function serializeSubsiteCallSites(entries = scanSubsiteAdminCallSites()) {
  return entries.map(serializeSubsiteCallSite)
}

export function subsiteBaselinePath() {
  return BASELINE_FILE
}

export function loadSubsiteBaseline() {
  return JSON.parse(readFileSync(BASELINE_FILE, 'utf8'))
}

/**
 * Parse backend `stepUp`-guarded routes in `backend/internal/server/routes/subsite_admin.go`.
 */
export function scanBackendSubsiteStepUpRoutes(goRouteFile) {
  const source = readFileSync(goRouteFile, 'utf8')
  const groupPrefixes = new Map([['group', '/subsite-admin']])

  // Resolve nested `child := parent.Group("/...")` declarations.
  const groupRe = /^\s*([A-Za-z0-9_]+)\s*:=\s*([A-Za-z0-9_]+)\.Group\("([^"]+)"\)/gm
  let gMatch
  while ((gMatch = groupRe.exec(source)) !== null) {
    const [, child, parent, segment] = gMatch
    const parentPrefix = groupPrefixes.get(parent)
    if (parentPrefix) {
      groupPrefixes.set(child, `${parentPrefix}${segment}`)
    }
  }

  const routes = []
  const seen = new Set()
  const routeRe =
    /^\s*([A-Za-z0-9_]+)\.(GET|POST|PUT|PATCH|DELETE)\("([^"]*)",\s*([^)]*)\)/gm
  let rMatch
  while ((rMatch = routeRe.exec(source)) !== null) {
    const [, receiver, method, pathSegment, args] = rMatch
    if (!/\bstepUp\b/.test(args)) continue
    const prefix = groupPrefixes.get(receiver)
    if (!prefix) continue
    const fullPath = `${prefix}${pathSegment}`
    const normalizedPath = normalizeRouteTemplate(fullPath)
    const key = `${method} ${normalizedPath}`
    if (seen.has(key)) continue
    seen.add(key)
    routes.push({ method, path: fullPath, normalizedPath })
  }

  return routes.sort((a, b) => {
    const ka = `${a.method} ${a.normalizedPath}`
    const kb = `${b.method} ${b.normalizedPath}`
    return ka < kb ? -1 : ka > kb ? 1 : 0
  })
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const entries = scanSubsiteAdminCallSites()
  if (process.argv.includes('--json')) {
    process.stdout.write(JSON.stringify(entries, null, 2) + '\n')
  } else {
    for (const line of serializeSubsiteCallSites(entries)) process.stdout.write(line + '\n')
    process.stdout.write(`\n${entries.length} step-up-relevant subsite-admin call sites\n`)
  }
}
