#!/usr/bin/env node
/**
 * Build-time offline Kubai Iconify collection generator.
 *
 * Extracts a single-weight (`stroke-width="1.75"`, outline, `currentColor`) Iconify JSON
 * collection from `kubai-icons/line` covering:
 *   1. All 43 `@nuxt/ui` defaultIcons (`i-kubai-*` in `nuxt-ui.config.ts`)
 *   2. All 85 legacy `<Icon name="..." />` aliases (`iconAliases.ts`)
 *   3. All mapped `i-lucide-*`, `i-mdi-*`, and `i-kubai-*` usages scanned across `src/`
 *
 * Usage:
 *   node scripts/build-kubai-collection.mjs         # regenerate src/components/icons/kubaiCollection.ts
 *   node scripts/build-kubai-collection.mjs --check # verify committed file is up-to-date & <40KB gz
 */

import fs from 'node:fs'
import path from 'node:path'
import zlib from 'node:zlib'
import { createRequire } from 'node:module'
import { fileURLToPath, pathToFileURL } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const FRONTEND_ROOT = path.resolve(__dirname, '..')
const SRC_DIR = path.join(FRONTEND_ROOT, 'src')
const ALIASES_FILE = path.join(SRC_DIR, 'components/icons/iconAliases.ts')
const NUXT_UI_CONFIG_FILE = path.join(FRONTEND_ROOT, 'nuxt-ui.config.ts')
const OUTPUT_JS_FILE = path.join(SRC_DIR, 'components/icons/kubaiCollection.js')
const OUTPUT_DTS_FILE = path.join(SRC_DIR, 'components/icons/kubaiCollection.d.ts')

const MAX_GZIP_BYTES = 40 * 1024
const STROKE_WIDTH = 1.75

/** Resolve `kubai-icons` through `kubai-icons-vue` (works under pnpm strict node_modules). */
function resolveKubaiIconsDir() {
  const rootRequire = createRequire(path.join(FRONTEND_ROOT, 'package.json'))
  const vuePkgPath = rootRequire.resolve('kubai-icons-vue/package.json')
  const vueRequire = createRequire(vuePkgPath)
  const corePkgPath = vueRequire.resolve('kubai-icons/package.json')
  return path.dirname(corePkgPath)
}

/** Parse a `export const NAME = { ... } as const` string map from a TS source file. */
function parseConstStringMap(source, constName) {
  const re = new RegExp(`export\\s+const\\s+${constName}\\s*=\\s*\\{([\\s\\S]*?)\\}\\s*as\\s+const`)
  const match = source.match(re)
  if (!match) {
    throw new Error(`[build-kubai-collection] Failed to locate ${constName} in iconAliases.ts`)
  }
  const map = Object.create(null)
  const entryRe = /(?:'([^']+)'|"([^"]+)"|([a-zA-Z0-9_]+))\s*:\s*(?:'([^']+)'|"([^"]+)")/g
  for (const m of match[1].matchAll(entryRe)) {
    const key = m[1] ?? m[2] ?? m[3]
    const value = m[4] ?? m[5]
    if (key && value) map[key] = value
  }
  return map
}

function walkSourceFiles(dir, out = []) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (entry.name === 'node_modules' || entry.name === 'dist' || entry.name === '__tests__') continue
    const full = path.join(dir, entry.name)
    if (entry.isDirectory()) {
      walkSourceFiles(full, out)
    } else if (/\.(vue|ts|tsx|js|mjs)$/.test(entry.name) && !/\.(spec|test)\./.test(entry.name)) {
      const resolved = path.resolve(full)
      if (resolved === path.resolve(OUTPUT_JS_FILE) || resolved === path.resolve(OUTPUT_DTS_FILE)) continue
      out.push(full)
    }
  }
  return out
}

function collectRequiredKubaiNames() {
  const aliasesSource = fs.readFileSync(ALIASES_FILE, 'utf8')
  const nuxtConfigSource = fs.readFileSync(NUXT_UI_CONFIG_FILE, 'utf8')

  const legacyAliases = parseConstStringMap(aliasesSource, 'LEGACY_ICON_ALIASES')
  const lucideAliases = parseConstStringMap(aliasesSource, 'LUCIDE_TO_KUBAI_ALIASES')
  const lucideFallbacks = parseConstStringMap(aliasesSource, 'LUCIDE_FALLBACK_ICONS')
  const nuxtUiIcons = parseConstStringMap(aliasesSource, 'NUXT_UI_KUBAI_ICONS')

  const required = new Set()

  // 1. All 85 legacy Icon.vue targets
  for (const target of Object.values(legacyAliases)) required.add(target)

  // 2. All 43 Nuxt UI defaultIcons (from both iconAliases.ts and nuxt-ui.config.ts)
  for (const icon of Object.values(nuxtUiIcons)) {
    required.add(icon.replace(/^i-kubai-/, ''))
  }
  for (const match of nuxtConfigSource.matchAll(/\bi-kubai-([a-z0-9-]+)\b/g)) {
    required.add(match[1])
  }

  // 3. All mapped Lucide -> Kubai alias targets
  for (const target of Object.values(lucideAliases)) required.add(target)

  // 4. Scan src/ for all `i-lucide-*`, `i-kubai-*`, and `i-mdi-*` icon references
  for (const file of walkSourceFiles(SRC_DIR)) {
    const content = fs.readFileSync(file, 'utf8')
    for (const m of content.matchAll(/\bi-kubai-([a-z0-9-]+)\b/g)) {
      required.add(m[1])
    }
    for (const m of content.matchAll(/\bi-lucide-([a-z0-9-]+)\b/g)) {
      const name = m[1]
      if (Object.prototype.hasOwnProperty.call(lucideFallbacks, name)) continue
      required.add(lucideAliases[name] ?? name)
    }
    for (const m of content.matchAll(/\bi-mdi-([a-z0-9-]+)\b/g)) {
      const name = m[1]
      if (lucideAliases[name]) required.add(lucideAliases[name])
    }
  }

  // Optional legal fallback helper (`scale`) alongside explicit `lucide:gavel`
  required.add('scale')

  return [...required].sort((a, b) => a.localeCompare(b))
}

function extractSvgBody(svgMarkup, iconName) {
  const match = svgMarkup.match(/^<svg\b[^>]*>([\s\S]*)<\/svg>$/)
  if (!match) {
    throw new Error(`[build-kubai-collection] Unexpected SVG markup for "${iconName}"`)
  }
  return match[1].trim()
}

export async function generateKubaiCollectionModule() {
  const kubaiDir = resolveKubaiIconsDir()
  const lineIndexRaw = JSON.parse(fs.readFileSync(path.join(kubaiDir, 'dist/line/icons.json'), 'utf8'))
  const availableNames = new Set(
    Array.isArray(lineIndexRaw) ? lineIndexRaw.map((item) => (typeof item === 'string' ? item : item.name)) : Object.keys(lineIndexRaw),
  )

  const lineMod = await import(pathToFileURL(path.join(kubaiDir, 'dist/line.js')).href)
  const requiredNames = collectRequiredKubaiNames()

  const missing = requiredNames.filter((name) => !availableNames.has(name))
  if (missing.length > 0) {
    throw new Error(`[build-kubai-collection] Missing icons in kubai-icons/line: ${missing.join(', ')}`)
  }

  const icons = Object.create(null)
  for (const name of requiredNames) {
    const modPath = path.join(kubaiDir, 'dist/line/icons', `${name}.js`)
    const mod = await import(pathToFileURL(modPath).href)
    const data = mod.default
    const svg = lineMod.lineStill(data.line, {
      s: STROKE_WIDTH,
      variant: 'outline',
      color: 'currentColor',
    })
    icons[name] = { body: extractSvgBody(svg, name) }
  }

  const collection = {
    prefix: 'kubai',
    width: 24,
    height: 24,
    icons,
  }

  const jsonText = JSON.stringify(collection)
  const rawBytes = Buffer.byteLength(jsonText, 'utf8')
  const gzipBytes = zlib.gzipSync(Buffer.from(jsonText, 'utf8'), { level: 9 }).length

  if (gzipBytes >= MAX_GZIP_BYTES) {
    throw new Error(
      `[build-kubai-collection] Bundle size budget exceeded: ${(gzipBytes / 1024).toFixed(2)} KB gz >= ${(MAX_GZIP_BYTES / 1024).toFixed(0)} KB gz`,
    )
  }

  const iconEntries = requiredNames
    .map((name) => `    ${JSON.stringify(name)}: { body: ${JSON.stringify(icons[name].body)} },`)
    .join('\n')

  const jsSource = [
    '// AUTO-GENERATED by frontend/scripts/build-kubai-collection.mjs — DO NOT EDIT BY HAND.',
    '// Source: kubai-icons/line (MIT), single weight stroke-width=1.75, outline, currentColor.',
    "import { addCollection } from '@iconify/vue'",
    '',
    'export const KUBAI_COLLECTION_META = Object.freeze({',
    `  iconCount: ${requiredNames.length},`,
    `  strokeWidth: ${STROKE_WIDTH},`,
    `  jsonRawBytes: ${rawBytes},`,
    `  jsonGzipBytes: ${gzipBytes},`,
    '})',
    '',
    'export const kubaiCollection = {',
    "  prefix: 'kubai',",
    '  width: 24,',
    '  height: 24,',
    '  icons: {',
    iconEntries,
    '  },',
    '}',
    '',
    'export const KUBAI_ICON_NAMES = new Set(Object.keys(kubaiCollection.icons))',
    '',
    'let registered = false',
    '',
    '/** Synchronously registers the offline `kubai` Iconify collection (idempotent). */',
    'export function ensureKubaiCollectionRegistered() {',
    '  if (registered) return',
    '  addCollection(kubaiCollection)',
    '  registered = true',
    '}',
    '',
  ].join('\n')

  const dtsSource = [
    '// AUTO-GENERATED by frontend/scripts/build-kubai-collection.mjs — DO NOT EDIT BY HAND.',
    "import type { addCollection } from '@iconify/vue'",
    '',
    'export type KubaiIconifyCollection = Parameters<typeof addCollection>[0]',
    '',
    'export declare const KUBAI_COLLECTION_META: {',
    '  readonly iconCount: number',
    '  readonly strokeWidth: number',
    '  readonly jsonRawBytes: number',
    '  readonly jsonGzipBytes: number',
    '}',
    '',
    'export declare const kubaiCollection: KubaiIconifyCollection',
    'export declare const KUBAI_ICON_NAMES: ReadonlySet<string>',
    'export declare function ensureKubaiCollectionRegistered(): void',
    '',
  ].join('\n')

  return {
    jsSource,
    dtsSource,
    iconCount: requiredNames.length,
    rawBytes,
    gzipBytes,
  }
}

async function main() {
  const isCheck = process.argv.includes('--check')
  const { jsSource, dtsSource, iconCount, rawBytes, gzipBytes } = await generateKubaiCollectionModule()

  if (isCheck) {
    const existingJs = fs.existsSync(OUTPUT_JS_FILE) ? fs.readFileSync(OUTPUT_JS_FILE, 'utf8') : ''
    const existingDts = fs.existsSync(OUTPUT_DTS_FILE) ? fs.readFileSync(OUTPUT_DTS_FILE, 'utf8') : ''
    if (existingJs !== jsSource || existingDts !== dtsSource) {
      console.error(
        '[build-kubai-collection] src/components/icons/kubaiCollection.{js,d.ts} is out of date. Run `pnpm run icons:build`.',
      )
      process.exit(1)
    }
    console.log(
      `[build-kubai-collection] OK: ${iconCount} icons, ${(rawBytes / 1024).toFixed(2)} KB raw, ${(gzipBytes / 1024).toFixed(2)} KB gz (budget < 40 KB gz)`,
    )
    return
  }

  fs.mkdirSync(path.dirname(OUTPUT_JS_FILE), { recursive: true })
  fs.writeFileSync(OUTPUT_JS_FILE, jsSource, 'utf8')
  fs.writeFileSync(OUTPUT_DTS_FILE, dtsSource, 'utf8')
  console.log(
    `[build-kubai-collection] Wrote ${path.relative(FRONTEND_ROOT, OUTPUT_JS_FILE)} (+ .d.ts): ${iconCount} icons, ${(rawBytes / 1024).toFixed(2)} KB raw, ${(gzipBytes / 1024).toFixed(2)} KB gz`,
  )
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main().catch((err) => {
    console.error(err instanceof Error ? err.message : err)
    process.exit(1)
  })
}
