# Common Components & Frontend UI Architecture

This directory is the **single source of truth** for reusable Vue 3 components, Design Token consumption, mobile-first interaction patterns, and icon integration across the console.

> Never introduce parallel thin wrappers around `@nuxt/ui` primitives (`UInput`, `UTextarea`, `USkeleton`, `UButton`, `UBadge`, `UAlert`, `UCheckbox`). Always use `@nuxt/ui` directly unless a component in this directory owns a real behavioral contract (dialog stack, portal hosting, bottom-sheet adaptation, pagination persistence, touch-safe popovers, etc.).

---

## 1. Design Tokens (`src/styles/tokens.css` & `src/style.css`)

Imported immediately after `src/styles/nuxt-ui-theme.css` in `src/style.css`:

- **4px Spacing Grid**: `--space-1` (4px) through `--space-8` (32px). `--space-0_5` (2px) is reserved strictly for micro-adjustments (compact badge padding / 1–2px stroke offsets). Layout sections, cards, forms, and toolbars must align to the 4px grid.
- **Progressive Radii & Concentric Inset Formula**:
  - Scale derived from `--ui-radius`: `--radius-chip`, `--radius-control`, `--radius-card`, `--radius-dialog`, `--radius-pill`.
  - Concentric inset rule: `--r-inner: max(4px, calc(var(--r-outer) - var(--r-pad)))`. Containers override `--r-outer` and `--r-pad` locally so nested controls remain optically parallel.
- **Continuous-Curvature Corners** (`src/style.css`): Progressive enhancement via `@supports (corner-shape: superellipse(1.25))` wrapped in `:where(...)` (zero specificity). Circles, pills (`rounded-full`, `.icon-orb`), and `[data-corner="round"]` explicitly stay `corner-shape: round`.
- **Unified Motion & Z-Index**:
  - Curves & durations: `--motion-ease-out`, `--motion-ease-drawer`, `--motion-ease-press`, `--motion-dur-fast` (140ms), `--motion-dur-base` (200ms).
  - Stacking scale: `--z-sticky: 20` < `--z-toolbar: 30` < `--z-navbar: 40` < `--z-modal: 50` < `--z-popover: 60` < `--z-tooltip: 90` < `--z-toast: 100`. Translucent (`backdrop-blur`) surfaces must declare an explicit z-index within this ladder.
- **Semantic Surfaces, Scrollbars & Typography**:
  - Always use semantic Nuxt UI / app tokens (`bg-default`, `bg-elevated`, `text-highlighted`, `text-muted`, `border-default`, `--scrollbar-thumb`, `--kl-bg: var(--ui-bg)`); avoid raw Tailwind grays (`dark:*-dark-*`) or unguarded `bg-white`.
  - Automatic `text-wrap: balance` on headings, `text-wrap: pretty` on body copy, and `:lang(zh)` CJK `text-autospace: normal` (disabled inside `code`, `pre`, `input`, `textarea`, `.font-mono`).

---

## 2. Single Source of Truth Component Layer

### Use These Common Wrappers (Owning Real Contracts)

| Component | Replaces / Wraps | Owned Behavioral Contract |
| --- | --- | --- |
| `BaseDialog.vue` | Direct `<UModal>` | Modal stack, scroll lock, portal host, `visualViewport` keyboard tracking, mobile Bottom Sheet (`mobileVariant="sheet"` default, drag handle + swipe-to-dismiss + safe-area sticky footer). |
| `ConfirmDialog.vue` | Ad-hoc confirm modals | Built on `BaseDialog`; supports `danger` tone, loading state, and `useConfirmation` (`ConfirmHost.vue`). |
| `Select.vue` | Direct `<USelectMenu>` | Searchable/multi-select contract; automatically switches to `<UDrawer>` Bottom Sheet on `<=639px` viewports with 16px search bar and `min-h-11` (44px) options. |
| `DateRangePicker.vue` / `TimeWheelPicker.vue` | Direct `<UPopover>` pickers | Upgrades to `<UDrawer>` Bottom Sheet on `<=639px` with safe-area footer and 44px touch targets. |
| `DataTable.vue` | Hand-rolled tables | Sorting + localStorage persistence, sticky columns, responsive mobile card list (`#mobile-card` slot + mobile sort bar), virtual scrolling for large sets. |
| `Pagination.vue` | Direct `<UPagination>` | Responsive desktop bar + mobile `<UDrawer>` jump/page-size sheet, persisted page size (`usePersistedPageSize`), `showPageSizeSelector`, `showJump`, `disabled`. |
| `EmptyState.vue` | Direct `<UEmpty>` | Unified empty/search-empty icon plate, primary CTA, and optional `variant="search"` / `showReset` filter-reset action. |
| `LoadingSpinner.vue` | Bare `<svg animate-spin>` | Single offline `i-kubai-loader-circle` spinner with `motion-reduce:animate-none`, `size` (`sm \| base \| md \| lg \| xl`), `color` (`primary \| secondary \| white \| gray \| current \| success`), and `decorative` mode for inline button labels. |
| `HelpTooltip.vue` | Hover-only `<UTooltip>` | Touch-safe help trigger (`trigger="auto"` by default: hover on fine pointers, tap-to-open popover on coarse/touch devices). |
| `ConsoleTabs.vue` | Hand-rolled reorderable tabs | Deterministic `${id}-tab-${key}` panel linking, drag-to-reorder, default landing star, and dynamic dual-side `useScrollFadeMask`. |
| `SearchInput.vue` | Ad-hoc debounced inputs | Debounced search, clear button, anti-autofill hardening. |
| `Toast.vue` | Direct toast rendering | Bridges `useAppStore()` toasts to Nuxt UI `useToast()` with Kubai icons. |
| `TransactionListCard.vue` / `TransactionList.vue` | Repeated record cards | Unified signed-amount tones (`positive \| negative \| reversal \| pending \| neutral`), `.icon-orb-*`, loading skeleton, and empty state. |
| `SocialLoginButtons.vue` | Per-page OAuth buttons | Shared provider button grid with `#icon-<id>` slots for multi-colour brand marks. |

### Use `@nuxt/ui` Directly (No Thin Wrapper Needed)

- Text / number inputs → `<UFormField>` + `<UInput>` (legacy `Input.vue` removed)
- Multi-line inputs → `<UFormField>` + `<UTextarea>` (legacy `TextArea.vue` removed)
- Loading placeholders → `<USkeleton>` (legacy `Skeleton.vue` removed)
- Buttons, badges, alerts, switches, drawers → `<UButton>`, `<UBadge>`, `<UAlert>`, `<USwitch>`, `<UDrawer>`

---

## 3. Mobile Bottom Sheet & Touch Ergonomics

- **Bottom Sheets (`<=639px`)**: Dialogs (`BaseDialog`), selects (`Select`), pickers (`DateRangePicker`, `TimeWheelPicker`), and pagination jump/size controls (`Pagination`) present as bottom-anchored sheets (`rounded-t-2xl rounded-b-none`) with `padding-bottom: max(0.75rem, env(safe-area-inset-bottom))`. Use `mobileVariant="center"` on `BaseDialog` only for compact critical alerts.
- **44px Touch Targets & 16px Inputs**: Interactive controls on touch devices enforce `min-h-11` (44px). Form inputs on coarse pointers / `<768px` enforce `font-size: max(16px, 1rem)` to prevent iOS focus zoom.
- **Hover Guard**: Always gate hover-only effects in CSS with `@media (hover: hover) and (pointer: fine)` to avoid sticky hover states on touchscreens.
- **Dynamic Dual-Side Scroll Fade (`src/composables/useScrollFadeMask.ts`)**: Never hardcode static right-side `mask-image` on horizontal tab/filter bars. Bind `useScrollFadeMask(containerRef)` (`v-bind="fadeAttrs"` and `:style="fadeMaskStyle"`, or CSS `[data-fade-start]` / `[data-fade-end]`) and call `scrollActiveIntoView()` on active-item change so edges fade only when scrollable and the final item is never clipped at scroll end.

---

## 4. Kubai Icons Dual-Track Architecture (`src/components/icons/`)

All UI icons converge on `kubai-icons/line` (single weight `stroke-width="1.75"`, `outline`, `currentColor`):

- **Track A (Default — Offline Static Iconify Collection)**:
  - Generated at build time by `pnpm run icons:build` (`frontend/scripts/build-kubai-collection.mjs`) into `src/components/icons/kubaiCollection.js`, registered synchronously in `src/plugins/nuxtUi.ts` with network fetch disabled (`_api.setFetch` throws).
  - Use `i-kubai-<name>` in `<UIcon>`, `<UButton icon="...">`, `<UAlert icon="...">`, etc., or `<Icon name="..." />` (which resolves legacy camelCase keys, kebab-case, `i-kubai-*`, and `i-lucide-*` aliases via `src/components/icons/iconAliases.ts`).
  - All 43 `@nuxt/ui` built-in `defaultIcons` (`nuxt-ui.config.ts`) point to `i-kubai-*`.
  - CI enforces `pnpm run icons:check` (zero unbundled icons, strict `< 40 KB gz` budget).
- **Track B (Opt-in Animated Icons)**:
  - `<Icon name="check" animated trigger="hover" />` lazily loads from `kubai-icons-vue/line/icons/*` (`animatedIconLoaders.js`) and automatically falls back to Track A static SVG whenever `prefers-reduced-motion: reduce` or `.motion-reduce` is active.
- **Explicit Non-Kubai Fallbacks**:
  - Only brand marks (`i-lucide-github`, custom brand SVGs like `PlatformIcon` / `ModelIcon`) and true omissions (`i-lucide-gavel`) stay outside `kubaiCollection`, explicitly listed in `LUCIDE_FALLBACK_ICONS`.

---

## 5. Semantic Utilities (`src/style.css`, `src/styles/nuxt-ui-theme.css`)

Prefer shared utility classes instead of repeating inline colour/shadow combinations:

- `surface-card` — card container with `--app-shadow-card` depth.
- `record-divide` — hairline dividers owned by a record list.
- `icon-orb`, `icon-orb-primary`, `icon-orb-positive|negative|reversal|pending|neutral` — circular icon plates.
- `amount`, `amount-positive|negative|reversal|pending` — tabular signed-amount colours backed by `--app-amount-*`.

## Usage Examples

```vue
<!-- DataTable + Kubai icon actions -->
<DataTable :columns="columns" :data="rows" :loading="loading">
  <template #cell-actions="{ row }">
    <UButton color="neutral" variant="ghost" icon="i-kubai-pencil" aria-label="Edit" @click="edit(row)" />
  </template>
</DataTable>

<!-- Pagination (desktop bar + mobile bottom sheet) -->
<Pagination
  :total="total"
  :page="page"
  :page-size="pageSize"
  @update:page="page = $event"
  @update:page-size="pageSize = $event"
/>

<!-- BaseDialog (centered desktop, Bottom Sheet on mobile) -->
<BaseDialog :show="open" title="Edit User" width="wide" @close="open = false">
  <form id="edit-user" @submit.prevent="save"><!-- fields --></form>
  <template #footer>
    <UButton color="neutral" variant="subtle" label="Cancel" @click="open = false" />
    <UButton type="submit" form="edit-user" label="Save" />
  </template>
</BaseDialog>

<!-- EmptyState & LoadingSpinner -->
<EmptyState variant="search" :title="t('common.noData')" @reset="resetFilters" />
<LoadingSpinner size="sm" color="current" decorative />
```
