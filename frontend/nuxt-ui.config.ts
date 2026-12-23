import type { NuxtUIOptions } from '@nuxt/ui/vite'

/**
 * Shared Nuxt UI theme for the Vite app and for Vitest.
 *
 * Both entrypoints call the same `ui()` plugin, so the theme lives here once:
 * a spec mounts the real component and asserts the same classes production ships.
 *
 * Switch state matrix (tokens only, no raw Tailwind grays):
 *
 * | state            | light                          | dark                            |
 * | ---------------- | ------------------------------ | ------------------------------- |
 * | unchecked track  | `--ui-bg-accented` #e5e5e5     | `--ui-bg-accented` #3a3441      |
 * | unchecked edge   | `--ui-border-accented`         | `--ui-border-accented`          |
 * | unchecked thumb  | `--ui-bg` (white)              | `--ui-bg-inverted` (near-white) |
 * | checked track    | `--ui-primary` (sakura-500)    | `--ui-primary` (sakura-400)     |
 * | checked edge     | `primary-600` (3.61:1 on card) | `--ui-primary` (same as fill)   |
 * | checked thumb    | `--ui-bg` (white)              | `--ui-bg` (ink)                 |
 * | focus ring       | `primary-600` (3.61:1 on white) | `primary/60` (4.33:1 on card)  |
 *
 * The dark thumb intentionally flips when the track flips: the thumb is always
 * the high-contrast element against the track, so both states stay readable
 * (checked 9.62:1, unchecked near-white on #3a3441). No hover recolour: the track
 * colour *is* the on/off state, and a second hover colour would compete with it.
 * `prefers-reduced-motion` drops the track cross-fade; Nuxt UI already drops the
 * thumb slide.
 */
export const nuxtUiOptions = {
  colorMode: false,
  ui: {
    // The site theme (useSiteTheme) owns the actual palettes through --ui-primary
    // and --ui-color-*; these aliases only keep Nuxt UI's variant generation happy.
    colors: { primary: 'neutral', neutral: 'neutral' },
    // All 43 built-in Nuxt UI icons switched to the offline `kubai` Iconify collection
    // registered synchronously in src/plugins/nuxtUi.ts.
    icons: {
      arrowDown: 'i-kubai-arrow-down',
      arrowLeft: 'i-kubai-arrow-left',
      arrowRight: 'i-kubai-arrow-right',
      arrowUp: 'i-kubai-arrow-up',
      caution: 'i-kubai-circle-alert',
      check: 'i-kubai-check',
      chevronDoubleLeft: 'i-kubai-chevrons-left',
      chevronDoubleRight: 'i-kubai-chevrons-right',
      chevronDown: 'i-kubai-chevron-down',
      chevronLeft: 'i-kubai-chevron-left',
      chevronRight: 'i-kubai-chevron-right',
      chevronUp: 'i-kubai-chevron-up',
      close: 'i-kubai-x',
      copy: 'i-kubai-copy',
      copyCheck: 'i-kubai-clipboard-check',
      dark: 'i-kubai-moon',
      drag: 'i-kubai-grip-vertical',
      ellipsis: 'i-kubai-more-horizontal',
      error: 'i-kubai-circle-x',
      external: 'i-kubai-arrow-up-right',
      eye: 'i-kubai-eye',
      eyeOff: 'i-kubai-eye-off',
      file: 'i-kubai-file',
      folder: 'i-kubai-folder',
      folderOpen: 'i-kubai-folder-open',
      hash: 'i-kubai-hash',
      info: 'i-kubai-info',
      light: 'i-kubai-sun',
      loading: 'i-kubai-loader-circle',
      menu: 'i-kubai-menu',
      minus: 'i-kubai-minus',
      panelClose: 'i-kubai-panel-left-close',
      panelOpen: 'i-kubai-panel-left-open',
      plus: 'i-kubai-plus',
      reload: 'i-kubai-rotate-ccw',
      search: 'i-kubai-search',
      stop: 'i-kubai-square',
      star: 'i-kubai-star',
      success: 'i-kubai-circle-check',
      system: 'i-kubai-monitor',
      tip: 'i-kubai-lightbulb',
      upload: 'i-kubai-upload',
      warning: 'i-kubai-triangle-alert',
    },
    button: {
      slots: {
        base: 'rounded-lg shadow-none cursor-pointer',
      },
    },
    card: {
      slots: {
        root: 'rounded-xl shadow-none',
        title: 'text-pretty',
        description: 'text-pretty',
      },
    },
    modal: {
      slots: {
        title: 'text-pretty',
        description: 'text-pretty',
      },
      variants: {
        fullscreen: {
          false: {
            content: 'rounded-2xl shadow-none ring-1 ring-default',
          },
        },
      },
    },
    slideover: {
      slots: {
        content: 'sm:ring-1 ring-default sm:shadow-none',
        title: 'text-pretty',
        description: 'text-pretty',
      },
      variants: {
        inset: {
          true: {
            content: 'rounded-2xl',
          },
        },
      },
    },
    empty: {
      slots: {
        root: 'rounded-xl shadow-none',
        title: 'text-pretty',
        description: 'text-pretty',
      },
    },
    badge: {
      slots: {
        base: 'tabular-nums shadow-none',
      },
      // Nuxt UI defaults `xs` to 8px (`text-[8px]/3`) and `sm` to 10px (`text-[10px]/3`),
      // which renders CJK status pills illegible; lift both to crisp 11px/12px legibility.
      variants: {
        size: {
          xs: {
            base: 'text-[11px]/4 px-1.5 py-0.5 gap-1 rounded-sm',
          },
          sm: {
            base: 'text-xs/4 px-2 py-0.5 gap-1 rounded-md',
          },
        },
      },
    },
    input: {
      slots: {
        base: 'rounded-lg shadow-none',
      },
    },
    textarea: {
      slots: {
        base: 'rounded-lg shadow-none',
      },
    },
    select: {
      slots: {
        base: 'rounded-lg shadow-none cursor-pointer',
        content: 'rounded-xl shadow-none ring-1 ring-default',
      },
    },
    selectMenu: {
      slots: {
        base: 'rounded-lg shadow-none cursor-pointer',
        content: 'rounded-xl shadow-none ring-1 ring-default',
      },
    },
    tabs: {
      slots: {
        trigger: 'cursor-pointer',
        indicator: 'shadow-none',
      },
      variants: {
        variant: {
          pill: {
            list: 'rounded-xl',
            indicator: 'rounded-lg shadow-none',
          },
        },
      },
    },
    switch: {
      slots: {
        base: 'cursor-pointer focus-visible:outline-offset-2 data-[state=unchecked]:border-accented motion-reduce:transition-none',
        // `bg-default` is white in light and ink in dark; the dark unchecked state
        // needs the inverted surface or the thumb disappears into the dark track.
        thumb: 'shadow-sm ring-1 ring-black/5 dark:shadow-none dark:ring-white/10 dark:data-[state=unchecked]:bg-inverted',
      },
      variants: {
        color: {
          primary: {
            // Same --ui-primary token as every other checked control. Sakura-500 on
            // white is 2.39:1, so the 2px edge takes the contrast-bearing step
            // (primary-600 = 3.61:1); in dark the fill is already 9.62:1 and the
            // edge stays the fill colour. One focus ring step per theme: 3.61:1 in
            // light, 4.33:1 in dark, instead of Nuxt UI's `outline-primary/25`.
            base: 'data-[state=checked]:bg-primary data-[state=checked]:border-primary-600 dark:data-[state=checked]:border-primary outline-primary-600 dark:outline-primary/60',
          },
        },
      },
      defaultVariants: { color: 'primary', size: 'md' },
    },
  },
  icon: { clientBundle: { scan: true } },
  components: { globs: [] },
} satisfies NuxtUIOptions
