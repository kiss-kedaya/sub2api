import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import DataTable from '../DataTable.vue'
import Select from '../Select.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key
  })
}))

const stubDesktopMatchMedia = () => {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: true,
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn()
    }))
  })
}

const stubMobileMatchMedia = () => {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn()
    }))
  })
}

describe('DataTable', () => {
  beforeEach(() => {
    stubDesktopMatchMedia()
    localStorage.clear()
  })

  it('renders paired sort arrows and highlights the active direction', async () => {
    const wrapper = mount(DataTable, {
      props: {
        columns: [
          { key: 'name', label: 'Name', sortable: true },
          { key: 'created_at', label: 'Created', sortable: true }
        ],
        data: [
          { id: 1, name: 'Beta', created_at: '2026-01-02T00:00:00Z' },
          { id: 2, name: 'Alpha', created_at: '2026-01-01T00:00:00Z' }
        ],
        defaultSortKey: 'name',
        defaultSortOrder: 'asc'
      },
      slots: {
        'header-name': '<span data-test="custom-name-header">Name</span>'
      }
    })

    await wrapper.vm.$nextTick()

    const [nameHeader, createdHeader] = wrapper.findAll('th')
    expect(nameHeader.find('[data-test="custom-name-header"]').exists()).toBe(true)
    expect(nameHeader.attributes('aria-sort')).toBe('ascending')
    // Sortable headers are ghost buttons with one arrow icon showing the active direction.
    const nameSort = nameHeader.get('button.data-table-sort')
    expect(nameSort.attributes('data-sort')).toBe('ascending')
    expect(nameHeader.findComponent({ name: 'Button' }).props('icon')).toBe('i-kubai-arrow-up')
    expect(createdHeader.attributes('aria-sort')).toBe('none')
    expect(createdHeader.findComponent({ name: 'Button' }).props('icon')).toBe('i-kubai-arrow-up-down')

    await nameSort.trigger('click')
    await wrapper.vm.$nextTick()

    expect(nameHeader.attributes('aria-sort')).toBe('descending')
    expect(nameSort.attributes('data-sort')).toBe('descending')
    expect(nameHeader.findComponent({ name: 'Button' }).props('icon')).toBe('i-kubai-arrow-down')
    expect(createdHeader.findComponent({ name: 'Button' }).props('icon')).toBe('i-kubai-arrow-up-down')
  })

  it('renders every row with no virtual padding spacer for small datasets (virtualization off)', async () => {
    const data = Array.from({ length: 8 }, (_, i) => ({ id: i + 1, name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data
      }
    })

    await wrapper.vm.$nextTick()

    // Virtualization is OFF for a small list…
    expect((wrapper.vm as any).shouldVirtualize).toBe(false)
    // …every row is in the DOM…
    expect(wrapper.findAll('tbody tr[data-index]')).toHaveLength(data.length)
    // …and there are no aria-hidden virtual padding spacer rows.
    expect(wrapper.findAll('tbody tr[aria-hidden="true"]')).toHaveLength(0)
  })

  it('switches to windowed rendering once row count exceeds virtualizeThreshold', async () => {
    const data = Array.from({ length: 12 }, (_, i) => ({ id: i + 1, name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data,
        virtualizeThreshold: 3
      }
    })

    await wrapper.vm.$nextTick()

    // Virtualization is ON: the mode-switch decision flipped…
    expect((wrapper.vm as any).shouldVirtualize).toBe(true)
    // …and the virtualizer drives off the full row count.
    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    expect(instance.options.count).toBe(data.length)
  })

  it('keys the virtualizer size cache by row identity, not index (avoids stale heights on sort/filter)', async () => {
    const data = Array.from({ length: 12 }, (_, i) => ({ id: 100 + i, name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data,
        rowKey: 'id',
        virtualizeThreshold: 3
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    // getItemKey must resolve to the row's stable key (id), not the positional index.
    expect(instance.options.getItemKey(0)).toBe(100)
    expect(instance.options.getItemKey(5)).toBe(105)
  })

  it('clears stale row and element caches when pagination replaces the row ID set', async () => {
    const firstPage = Array.from({ length: 100 }, (_, i) => ({ id: i + 1, name: `First ${i + 1}` }))
    const secondPage = Array.from({ length: 100 }, (_, i) => ({ id: i + 101, name: `Second ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: firstPage,
        rowKey: 'id',
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    const firstPageIDs = firstPage.map(row => row.id)
    ;(instance as any).itemSizeCache = new Map(firstPageIDs.map(id => [id, 156]))
    instance.elementsCache.clear()
    for (const id of firstPageIDs) {
      instance.elementsCache.set(id, document.createElement('tr'))
    }
    const measureElementSpy = vi.spyOn(instance, 'measureElement')

    await wrapper.setProps({ data: secondPage })
    await wrapper.vm.$nextTick()

    const sizeCache = (instance as any).itemSizeCache as Map<number, number>
    expect(sizeCache.size).toBeLessThanOrEqual(secondPage.length)
    expect(instance.elementsCache.size).toBeLessThanOrEqual(secondPage.length)
    expect(firstPageIDs.some(id => sizeCache.has(id))).toBe(false)
    expect(firstPageIDs.some(id => instance.elementsCache.has(id))).toBe(false)
    expect(measureElementSpy.mock.calls.some(([node]) => node === null)).toBe(true)
  })

  it('clears stale caches when equal-length pages replace rows without stable keys', async () => {
    const firstPage = Array.from({ length: 12 }, (_, i) => ({ name: `First ${i + 1}` }))
    const secondPage = Array.from({ length: 12 }, (_, i) => ({ name: `Second ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: firstPage,
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    const measureElementSpy = vi.spyOn(instance, 'measureElement')

    await wrapper.setProps({ data: secondPage })
    await wrapper.vm.$nextTick()

    expect(measureElementSpy.mock.calls.some(([node]) => node === null)).toBe(true)
  })

  it('conservatively clears caches when duplicate row-key multiplicity changes', async () => {
    const firstPage = [
      { id: 1, name: 'First A' },
      { id: 1, name: 'First B' },
      { id: 2, name: 'First C' }
    ]
    const secondPage = [
      { id: 1, name: 'Second A' },
      { id: 2, name: 'Second B' },
      { id: 2, name: 'Second C' }
    ]
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: firstPage,
        rowKey: 'id',
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    const measureElementSpy = vi.spyOn(instance, 'measureElement')

    await wrapper.setProps({ data: secondPage })
    await wrapper.vm.$nextTick()

    expect(measureElementSpy.mock.calls.some(([node]) => node === null)).toBe(true)
  })

  it('preserves cache when rows without stable keys only reorder the same objects', async () => {
    const data = Array.from({ length: 12 }, (_, i) => ({ name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data,
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    const measureSpy = vi.spyOn(instance, 'measure')

    await wrapper.setProps({ data: [...data].reverse() })
    await wrapper.vm.$nextTick()

    expect(measureSpy).not.toHaveBeenCalled()
  })

  it('preserves stable row height cache when the same row IDs are only reordered', async () => {
    const data = Array.from({ length: 100 }, (_, i) => ({ id: i + 1, name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data,
        rowKey: 'id',
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    ;(instance as any).itemSizeCache = new Map(data.map(row => [row.id, 156]))
    const measureSpy = vi.spyOn(instance, 'measure')

    await wrapper.setProps({ data: [...data].reverse() })
    await wrapper.vm.$nextTick()

    const sizeCache = (instance as any).itemSizeCache as Map<number, number>
    expect(measureSpy).not.toHaveBeenCalled()
    expect(sizeCache.size).toBe(100)
  })

  it('emits controlled current-page selection while preserving off-page keys', async () => {
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: [
          { id: 1, name: 'One' },
          { id: 2, name: 'Two' }
        ],
        rowKey: 'id',
        selectable: true,
        selectedKeys: [99]
      }
    })

    // Nuxt UI checkboxes are buttons with role="checkbox"; they toggle on click.
    await wrapper.get('[data-test="select-all"]').trigger('click')

    const selectedAll = wrapper.emitted('update:selectedKeys')?.at(-1)?.[0]
    expect(selectedAll).toEqual([99, 1, 2])

    await wrapper.setProps({ selectedKeys: selectedAll as number[] })
    const rowCheckboxes = wrapper.findAll('[data-test="select-row"]')
    expect(rowCheckboxes.every((checkbox) => checkbox.attributes('aria-checked') === 'true')).toBe(true)
    // Selected rows carry the table's selected state (tinted row).
    expect(wrapper.findAll('tbody tr[data-selected="true"]')).toHaveLength(2)

    await rowCheckboxes[0].trigger('click')

    expect(wrapper.emitted('update:selectedKeys')?.at(-1)?.[0]).toEqual([99, 2])
    expect(wrapper.emitted('selectionChange')?.at(-1)?.[0]).toEqual([99, 2])
  })

  it('keeps the single usage field shrinkable in a 320px mobile card', () => {
    stubMobileMatchMedia()
    const viewport = document.createElement('div')
    viewport.style.width = '320px'
    document.body.appendChild(viewport)
    const wrapper = mount(DataTable, {
      attachTo: viewport,
      props: {
        columns: [{ key: 'usage', label: 'Usage' }],
        data: [{ id: 1, usage: 'snapshot' }],
        rowKey: 'id'
      },
      slots: {
        'cell-usage': '<div data-test="usage-cell">snapshot</div>'
      }
    })

    expect(viewport.style.width).toBe('320px')
    expect(wrapper.findAll('[data-field="usage"]')).toHaveLength(1)
    expect(wrapper.find('[data-field="ollama_cloud_usage"]').exists()).toBe(false)
    const field = wrapper.get('[data-field="usage"]')
    expect(field.classes()).toContain('min-w-0')
    expect(field.get('div').classes()).toEqual(expect.arrayContaining(['min-w-0', 'max-w-full']))
    expect(wrapper.findAll('[data-test="usage-cell"]')).toHaveLength(1)

    wrapper.unmount()
    viewport.remove()
  })

  it('offers current-page select all in the mobile card layout', async () => {
    stubMobileMatchMedia()
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: [
          { id: 1, name: 'One' },
          { id: 2, name: 'Two' }
        ],
        rowKey: 'id',
        selectable: true,
        selectedKeys: [99]
      }
    })

    await wrapper.get('[data-test="select-all-mobile"]').trigger('click')

    expect(wrapper.emitted('update:selectedKeys')?.at(-1)?.[0]).toEqual([99, 1, 2])
  })

  it('sorts from the mobile card toolbar with server-side sort enabled', async () => {
    stubMobileMatchMedia()
    const wrapper = mount(DataTable, {
      props: {
        columns: [
          { key: 'name', label: 'Name', sortable: true },
          { key: 'notes', label: 'Notes' },
          { key: 'balance', label: 'Balance', sortable: true }
        ],
        data: [
          { id: 1, name: 'One', balance: 5 },
          { id: 2, name: 'Two', balance: 90 }
        ],
        rowKey: 'id',
        serverSideSort: true
      }
    })

    const bar = wrapper.find('[data-test="mobile-sort-bar"]')
    expect(bar.exists()).toBe(true)

    const select = wrapper.findComponent(Select)
    expect(select.props('options')).toEqual([
      { value: 'name', label: 'Name' },
      { value: 'balance', label: 'Balance' }
    ])

    select.vm.$emit('change', 'balance')
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted('sort')?.at(-1)).toEqual(['balance', 'asc'])

    await wrapper.get('[data-test="mobile-sort-direction"]').trigger('click')
    expect(wrapper.emitted('sort')?.at(-1)).toEqual(['balance', 'desc'])
  })

  it('sorts the mobile cards locally when the table is not server-side sorted', async () => {
    stubMobileMatchMedia()
    const wrapper = mount(DataTable, {
      props: {
        columns: [
          { key: 'name', label: 'Name', sortable: true },
          { key: 'balance', label: 'Balance', sortable: true }
        ],
        data: [
          { id: 1, name: 'One', balance: 5 },
          { id: 2, name: 'Two', balance: 90 }
        ],
        rowKey: 'id'
      }
    })

    wrapper.findComponent(Select).vm.$emit('change', 'balance')
    await wrapper.vm.$nextTick()

    const names = wrapper.findAll('[data-field="name"]').map((cell) => cell.text())
    expect(names[0]).toContain('One')
    expect(names[1]).toContain('Two')

    await wrapper.get('[data-test="mobile-sort-direction"]').trigger('click')
    const namesDesc = wrapper.findAll('[data-field="name"]').map((cell) => cell.text())
    expect(namesDesc[0]).toContain('Two')
    expect(namesDesc[1]).toContain('One')
  })

  it('stamps each rendered row with its key and sorted index', async () => {
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name', sortable: true }],
        data: [
          { id: 7, name: 'Gamma' },
          { id: 3, name: 'Alpha' }
        ],
        defaultSortKey: 'name'
      }
    })
    await wrapper.vm.$nextTick()

    const rows = wrapper.findAll('tbody tr[data-row-id]')
    expect(rows.map((row) => row.attributes('data-row-id'))).toEqual(['3', '7'])
    expect(rows.map((row) => row.attributes('data-index'))).toEqual(['0', '1'])
  })

  it('emits rowClick with the source row, but not from the selection checkbox', async () => {
    const data = [{ id: 1, name: 'One' }, { id: 2, name: 'Two' }]
    const wrapper = mount(DataTable, {
      props: { columns: [{ key: 'name', label: 'Name' }], data, clickableRows: true, selectable: true }
    })
    await wrapper.vm.$nextTick()

    await wrapper.findAll('tbody tr[data-row-id]')[1].find('td:last-child').trigger('click')
    expect(wrapper.emitted('rowClick')).toEqual([[data[1]]])

    await wrapper.findAll('[data-test="select-row"]')[0].trigger('click')
    expect(wrapper.emitted('rowClick')).toHaveLength(1)
    expect(wrapper.emitted('update:selectedKeys')?.at(-1)?.[0]).toEqual([1])
  })

  it('shows skeleton rows while loading and the empty slot when there is no data', async () => {
    const wrapper = mount(DataTable, {
      props: { columns: [{ key: 'name', label: 'Name' }], data: [{ id: 1, name: 'One' }], loading: true },
      slots: { empty: '<p data-test="custom-empty">Nothing yet</p>' }
    })
    await wrapper.vm.$nextTick()

    expect(wrapper.findAll('tbody tr')).toHaveLength(5)
    expect(wrapper.findAll('tbody tr[data-row-id]')).toHaveLength(0)
    expect(wrapper.text()).not.toContain('One')

    await wrapper.setProps({ loading: false, data: [] })
    expect(wrapper.find('[data-test="custom-empty"]').exists()).toBe(true)
  })

  it('pins the first column and the actions column, and the checkbox column with the first', async () => {
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }, { key: 'notes', label: 'Notes' }, { key: 'actions', label: 'Actions' }],
        data: [{ id: 1, name: 'One', notes: 'n' }]
      }
    })
    await wrapper.vm.$nextTick()
    const cells = wrapper.find('tbody tr').findAll('td')
    expect(cells[0].classes()).toEqual(expect.arrayContaining(['data-table-pin', 'sticky', 'left-0']))
    expect(cells[1].classes()).not.toContain('sticky')
    expect(cells[2].classes()).toEqual(expect.arrayContaining(['data-table-pin', 'sticky', 'right-0']))

    await wrapper.setProps({ selectable: true })
    const selectableCells = wrapper.find('tbody tr').findAll('td')
    expect(selectableCells[0].classes()).toEqual(expect.arrayContaining(['sticky', 'left-0']))
    expect(selectableCells[1].classes()).toEqual(expect.arrayContaining(['sticky', 'left-(--data-table-pin-offset)']))
  })

  it('sorts from a click anywhere in a sortable header cell, once', async () => {
    const wrapper = mount(DataTable, {
      props: { columns: [{ key: 'name', label: 'Name', sortable: true }, { key: 'notes', label: 'Notes' }], data: [], serverSideSort: true }
    })
    const [nameHeader, notesHeader] = wrapper.findAll('th')

    await nameHeader.trigger('click')
    expect(wrapper.emitted('sort')).toEqual([['name', 'asc']])
    await nameHeader.get('button.data-table-sort').trigger('click')
    expect(wrapper.emitted('sort')).toEqual([['name', 'asc'], ['name', 'desc']])
    await notesHeader.trigger('click')
    expect(wrapper.emitted('sort')).toHaveLength(2)
  })

  it('hides the mobile sort bar when no column is sortable', () => {
    stubMobileMatchMedia()
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: [{ id: 1, name: 'One' }],
        rowKey: 'id'
      }
    })

    expect(wrapper.find('[data-test="mobile-sort-bar"]').exists()).toBe(false)
  })

  it('re-stamps rendered rows when a new page replaces the row objects', async () => {
    const firstPage = [{ id: 1, name: 'One' }, { id: 2, name: 'Two' }]
    const wrapper = mount(DataTable, {
      props: { columns: [{ key: 'name', label: 'Name' }], data: firstPage, clickableRows: true }
    })
    await wrapper.vm.$nextTick()

    const secondPage = [{ id: 9, name: 'Nine' }, { id: 10, name: 'Ten' }]
    await wrapper.setProps({ data: secondPage })
    await wrapper.vm.$nextTick()

    expect(wrapper.findAll('tbody tr[data-row-id]').map(row => row.attributes('data-row-id'))).toEqual(['9', '10'])

    // rowClick must resolve to the new row object, not the row that used to sit there.
    await wrapper.findAll('tbody tr[data-row-id]')[1].trigger('click')
    expect(wrapper.emitted('rowClick')).toEqual([[secondPage[1]]])
  })

  it('does not re-measure rendered rows when an unrelated prop changes', async () => {
    const data = Array.from({ length: 60 }, (_, index) => ({ id: index + 1, name: `Row ${index + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data,
        rowKey: 'id',
        virtualizeThreshold: 3,
        estimateRowHeight: 40
      }
    })
    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    const measureSpy = vi.spyOn(instance, 'measureElement')

    await wrapper.setProps({ clickableRows: true })
    await wrapper.vm.$nextTick()

    // The window did not change, so the re-render must not walk the rows again and
    // force a layout measurement on every one of them (the old onUpdated hook did).
    expect(measureSpy).not.toHaveBeenCalled()
  })

  it('contains only horizontal overscroll so vertical mouse wheel chains to page scroll containers', async () => {
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: [{ id: 1, name: 'Row 1' }],
        rowKey: 'id'
      }
    })
    await wrapper.vm.$nextTick()

    const root = wrapper.get('[data-data-table]')
    expect(root.classes()).toContain('overscroll-x-contain')
    expect(root.classes()).not.toContain('overscroll-contain')
    expect(root.classes()).not.toContain('overscroll-y-contain')
    wrapper.unmount()
  })

  it('keeps header cells and sort controls single-line so narrow columns never wrap mid-label', async () => {
    const wrapper = mount(DataTable, {
      props: {
        columns: [
          { key: 'rate_multiplier', label: '账号倍率', sortable: true },
          { key: 'actions', label: '操作' }
        ],
        data: [{ id: 1, rate_multiplier: 1.5 }],
        rowKey: 'id'
      }
    })
    await wrapper.vm.$nextTick()

    const headers = wrapper.findAll('th')
    expect(headers).toHaveLength(2)
    for (const th of headers) {
      expect(th.classes()).toContain('whitespace-nowrap')
    }
    expect(headers[0].get('button.data-table-sort').classes()).toContain('whitespace-nowrap')
    wrapper.unmount()
  })

  it('renders custom #mobile-card slot on narrow viewports and forwards selection state', async () => {
    stubMobileMatchMedia()
    const wrapper = mount(DataTable, {
      props: {
        columns: [
          { key: 'name', label: 'Name', sortable: true },
          { key: 'status', label: 'Status' }
        ],
        data: [
          { id: 11, name: 'Key Alpha', status: 'active' },
          { id: 12, name: 'Key Beta', status: 'inactive' }
        ],
        rowKey: 'id',
        selectable: true,
        selectedKeys: [11]
      },
      slots: {
        'mobile-card': `<template #mobile-card="{ row, selected, setSelected }">
          <div data-test="custom-mobile-card" :data-selected="String(selected)">
            <span>{{ row.name }}</span>
            <button data-test="toggle-custom" @click="setSelected(!selected)">toggle</button>
          </div>
        </template>`
      }
    })

    await wrapper.vm.$nextTick()

    const cards = wrapper.findAll('[data-test="custom-mobile-card"]')
    expect(cards).toHaveLength(2)
    expect(cards[0].attributes('data-selected')).toBe('true')
    expect(cards[1].attributes('data-selected')).toBe('false')
    // Default generic row fields are replaced by the custom mobile-card slot.
    expect(wrapper.find('[data-field="name"]').exists()).toBe(false)

    await cards[1].get('[data-test="toggle-custom"]').trigger('click')
    expect(wrapper.emitted('update:selectedKeys')?.at(-1)?.[0]).toEqual([11, 12])
    wrapper.unmount()
  })

  it('stamps data-mobile-card/data-selected, keeps 44px mobile sort button, and collapses >5 default columns', async () => {
    stubMobileMatchMedia()
    const wrapper = mount(DataTable, {
      props: {
        columns: [
          { key: 'c1', label: 'Col 1', sortable: true },
          { key: 'c2', label: 'Col 2' },
          { key: 'c3', label: 'Col 3' },
          { key: 'c4', label: 'Col 4' },
          { key: 'c5', label: 'Col 5' },
          { key: 'c6', label: 'Col 6' },
          { key: 'c7', label: 'Col 7' }
        ],
        data: [{ id: 1, c1: 'v1', c2: 'v2', c3: 'v3', c4: 'v4', c5: 'v5', c6: 'v6', c7: 'v7' }],
        rowKey: 'id',
        selectable: true,
        selectedKeys: [1]
      }
    })
    await wrapper.vm.$nextTick()

    const sortDir = wrapper.get('[data-test="mobile-sort-direction"]')
    expect(sortDir.classes()).toContain('max-md:h-11')
    expect(sortDir.classes()).toContain('max-md:w-11')

    const card = wrapper.get('[data-mobile-card]')
    expect(card.attributes('data-selected')).toBe('true')
    expect(card.findAll('[data-field]')).toHaveLength(5)
    expect(card.find('[data-field="c6"]').exists()).toBe(false)

    await card.get('[data-test="mobile-card-toggle-more"]').trigger('click')
    await wrapper.vm.$nextTick()
    expect(card.findAll('[data-field]')).toHaveLength(7)
    expect(card.find('[data-field="c7"]').exists()).toBe(true)

    // Replacing data with a new page drops stale expanded keys.
    await wrapper.setProps({
      data: [{ id: 2, c1: 'n1', c2: 'n2', c3: 'n3', c4: 'n4', c5: 'n5', c6: 'n6', c7: 'n7' }]
    })
    await wrapper.vm.$nextTick()
    expect(wrapper.get('[data-mobile-card]').findAll('[data-field]')).toHaveLength(5)
    wrapper.unmount()
  })

  it('skips scroll edge work on vertical-only scrolling and coalesces horizontal scroll updates via rAF', async () => {
    const rafQueue: FrameRequestCallback[] = []
    const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
      rafQueue.push(cb)
      return rafQueue.length
    })
    const cancelSpy = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
    const flushRaf = async () => {
      const pending = rafQueue.splice(0, rafQueue.length)
      for (const cb of pending) cb(16)
      await wrapper.vm.$nextTick()
    }
    const wrapper = mount(DataTable, {
      props: {
        columns: [
          { key: 'name', label: 'Name' },
          { key: 'notes', label: 'Notes' },
          { key: 'actions', label: 'Actions' }
        ],
        data: [{ id: 1, name: 'One', notes: 'n' }],
        rowKey: 'id'
      }
    })
    try {
      // Wait for post-flush desktop tracking watch to attach scroll listener.
      await wrapper.vm.$nextTick()
      await wrapper.vm.$nextTick()
      await flushRaf()

      const el = wrapper.get('[data-data-table]').element as HTMLElement
      let scrollLeft = 0
      let scrollWidthReads = 0
      Object.defineProperties(el, {
        scrollLeft: { configurable: true, get: () => scrollLeft, set: (v: number) => { scrollLeft = v } },
        clientWidth: { configurable: true, get: () => 200 },
        scrollWidth: {
          configurable: true,
          get: () => {
            scrollWidthReads += 1
            return 500
          }
        }
      })

      // Horizontal scroll updates edges in rAF.
      scrollLeft = 10
      el.dispatchEvent(new Event('scroll'))
      expect(rafQueue).toHaveLength(1)
      await flushRaf()
      const baselineReads = scrollWidthReads
      expect(wrapper.get('[data-data-table]').attributes('data-hidden-start')).toBe('true')
      expect(wrapper.get('[data-data-table]').attributes('data-hidden-end')).toBe('true')

      // Vertical-only scroll leaves scrollLeft unchanged -> early return without scheduling rAF or reading scrollWidth.
      el.dispatchEvent(new Event('scroll'))
      el.dispatchEvent(new Event('scroll'))
      expect(rafQueue).toHaveLength(0)
      expect(scrollWidthReads).toBe(baselineReads)

      // Burst horizontal scroll coalesces to a single rAF edge read.
      scrollLeft = 120
      el.dispatchEvent(new Event('scroll'))
      scrollLeft = 300
      el.dispatchEvent(new Event('scroll'))
      expect(rafQueue).toHaveLength(1)
      await flushRaf()
      expect(wrapper.get('[data-data-table]').attributes('data-hidden-start')).toBe('true')
      expect(wrapper.get('[data-data-table]').attributes('data-hidden-end')).toBeUndefined()
      expect(scrollWidthReads - baselineReads).toBe(1)
    } finally {
      wrapper.unmount()
      rafSpy.mockRestore()
      cancelSpy.mockRestore()
    }
  })
})
