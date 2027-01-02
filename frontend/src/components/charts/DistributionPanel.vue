<template>
  <!-- Doughnut + compact UTable (default), or full-width table-first mode for Usage pages.
       Sized by the card's own width (container queries) so all columns fit in half-width cards. -->
  <div class="@container">
  <div
    :class="isTableLayout
      ? 'w-full min-w-0'
      : 'flex flex-col items-center gap-4 @md:flex-row @md:gap-5'"
  >
    <div
      v-if="!isTableLayout"
      class="relative size-40 shrink-0 @md:size-36 @xl:size-44 @3xl:size-48"
    >
      <Doughnut :data="chartData" :options="chartOptions" />
      <div
        v-if="centerValue"
        class="pointer-events-none absolute inset-0 flex flex-col items-center justify-center px-5 text-center"
        data-testid="distribution-donut-center"
      >
        <span class="max-w-full truncate text-sm font-semibold tracking-tight text-highlighted tabular-nums @xl:text-base">
          {{ centerValue }}
        </span>
        <span v-if="centerLabel" class="mt-0.5 max-w-full truncate text-[11px] font-medium text-muted">
          {{ centerLabel }}
        </span>
      </div>
    </div>
    <div :class="[isTableLayout ? 'max-h-80' : 'max-h-56', 'w-full min-w-0 flex-1 overflow-auto [-webkit-overflow-scrolling:touch]']">
      <UTable
        :data="rows"
        :columns="columns"
        :get-row-id="getRowId"
        :expanded="expandedState"
        :on-select="selectable ? onRowSelect : undefined"
        :meta="tableMeta"
        sticky
        class="text-xs"
        :ui="isTableLayout ? tableFirstUi : doughnutTableUi"
      >
        <template v-for="(_, name) in $slots" #[name]="slotProps">
          <slot :name="name" v-bind="slotProps || {}" />
        </template>
      </UTable>
    </div>
  </div>
  </div>
</template>

<script setup lang="ts" generic="T extends object">
import { computed } from 'vue'
import { Doughnut } from 'vue-chartjs'
import type { TableColumn, TableRow } from '@nuxt/ui'

const props = withDefaults(defineProps<{
  chartData: any
  chartOptions: any
  rows: T[]
  columns: TableColumn<T>[]
  getRowId: (row: T, index: number) => string
  /** Layout mode: doughnut + compact table (default) or airy full-width table only. */
  layout?: 'doughnut' | 'table'
  /** Optional KPI metric displayed inside the doughnut cutout. */
  centerValue?: string
  /** Optional caption shown beneath centerValue inside the doughnut cutout. */
  centerLabel?: string
  /** Id of the row whose breakdown is open (rendered through the `expanded` slot). */
  expandedId?: string | null
  /** Rows the user can click; others stay static. */
  isSelectable?: (row: T) => boolean
}>(), {
  layout: 'doughnut',
})

const emit = defineEmits<{ select: [row: T] }>()

const isTableLayout = computed(() => props.layout === 'table')
const selectable = computed(() => !!props.isSelectable)
const expandedState = computed(() => (props.expandedId ? { [props.expandedId]: true } : {}))

const doughnutTableUi = {
  base: 'w-full text-[11px] @md:text-xs',
  thead: 'bg-default',
  th: 'px-1 py-1.5 text-[11px] font-medium text-muted whitespace-nowrap first:pl-0 last:pr-0 @md:px-1.5 @md:text-xs',
  td: 'px-1 py-1.5 text-[11px] text-muted whitespace-nowrap first:pl-0 last:pr-0 @md:px-1.5 @md:text-xs',
  separator: 'h-px bg-(--ui-border-muted)',
  tbody: 'divide-y divide-default'
}

const tableFirstUi = {
  base: 'w-full text-xs',
  thead: 'bg-default',
  th: 'px-2 py-2 text-xs font-medium text-muted whitespace-nowrap first:pl-0 last:pr-0',
  td: 'px-2 py-2.5 text-xs text-muted whitespace-nowrap first:pl-0 last:pr-0',
  separator: 'h-px bg-(--ui-border-muted)',
  tbody: 'divide-y divide-default'
}

const tableMeta = computed(() => ({
  class: {
    tr: (row: TableRow<T>) => (props.isSelectable?.(row.original) ? 'cursor-pointer hover:bg-elevated/50' : '')
  }
}))

function onRowSelect(_event: Event, row: TableRow<T>) {
  if (props.isSelectable?.(row.original)) emit('select', row.original)
}
</script>
