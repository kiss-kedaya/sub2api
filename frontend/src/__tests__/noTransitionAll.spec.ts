import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { describe, expect, it } from 'vitest'

// Guard against Tailwind `transition-all` regressions in Vue SFCs.
// Always specify explicit transition properties (e.g. `transition-colors`,
// `transition-[width]`, `transition-[color,background-color,border-color,box-shadow]`)
// to avoid unintended layout/paint transitions and compositing overhead.
const SRC_DIR = join(process.cwd(), 'src')
const TRANSITION_ALL_PATTERN = /\btransition-all\b/

function collectVueFiles(dir: string, out: string[] = []): string[] {
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry)
    if (statSync(full).isDirectory()) {
      collectVueFiles(full, out)
      continue
    }
    if (!entry.endsWith('.vue')) continue
    out.push(full)
  }
  return out
}

describe('Vue SFC transition discipline', () => {
  it('never uses transition-all in frontend/src/**/*.vue', () => {
    const vueFiles = collectVueFiles(SRC_DIR)
    expect(vueFiles.length).toBeGreaterThan(0)

    const offenders: string[] = []
    for (const file of vueFiles) {
      const lines = readFileSync(file, 'utf8').split(/\r?\n/)
      lines.forEach((line, idx) => {
        if (TRANSITION_ALL_PATTERN.test(line)) {
          offenders.push(`${relative(process.cwd(), file)}:${idx + 1}: ${line.trim()}`)
        }
      })
    }

    expect(
      offenders,
      'Replace transition-all with explicit transition-* utilities (e.g. transition-colors, transition-[width])',
    ).toEqual([])
  })
})
