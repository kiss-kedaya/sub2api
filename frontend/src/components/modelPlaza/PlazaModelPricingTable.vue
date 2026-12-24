<template>
  <div class="plaza-pricing-table" :class="isDesktopViewport ? 'overflow-x-auto' : ''" :style="accentStyle">
    <!-- 移动端（< 768px）：卡片视图，避免 1000px 宽表在手机屏上裁切「实付输出 / 缓存 / 官方参考价 / 倍率」 -->
    <div
      v-if="!isDesktopViewport"
      class="divide-y divide-default tabular-nums"
      data-testid="plaza-mobile-cards"
    >
      <article
        v-for="row in sortedRows"
        :key="`mobile:${row.key}`"
        class="space-y-2.5 px-3.5 py-3.5 sm:px-4"
        data-testid="plaza-mobile-card"
      >
        <!-- 顶部：模型名 + 徽章 + 生效倍率 -->
        <div class="flex items-start justify-between gap-2.5">
          <div class="min-w-0 flex-1">
            <div class="flex flex-wrap items-center gap-1.5">
              <template v-if="row.toolSpec">
                <span
                  class="inline-flex items-center rounded bg-sky-500/12 px-1.5 py-0.5 font-mono text-xs font-semibold tracking-wide text-sky-700 ring-1 ring-inset ring-sky-500/20 dark:bg-sky-400/15 dark:text-sky-300 dark:ring-sky-400/25"
                >
                  {{ row.toolSpec.method }}
                </span>
                <span class="wrap-anywhere font-mono text-sm font-semibold text-highlighted">
                  {{ row.toolSpec.path }}
                </span>
                <span
                  class="rounded-md bg-elevated px-1.5 py-0.5 text-xs font-medium text-default"
                >
                  {{ t(row.toolSpec.titleKey) }}
                </span>
              </template>
              <span v-else class="wrap-anywhere text-sm font-semibold text-highlighted">{{ row.model.name }}</span>
              <span
                v-if="platform && row.model.platform !== platform"
                :class="[
                  'inline-flex items-center rounded-md px-1.5 py-0.5 text-xs font-medium',
                  platformBadgeLightClass(row.model.platform)
                ]"
              >
                {{ platformLabel(row.model.platform) }}
              </span>
              <span
                v-if="row.billingMode !== BILLING_MODE_TOKEN"
                class="rounded-md bg-muted px-1.5 py-0.5 text-xs font-medium text-muted"
              >
                {{ row.billingModeLabel }}
              </span>
              <span
                v-if="row.model.official_pricing?.custom"
                class="rounded-md bg-emerald-50 px-1.5 py-0.5 text-xs font-medium text-emerald-700 dark:bg-emerald-900/20 dark:text-emerald-300"
                :title="t('modelPlaza.table.customReferenceHint')"
              >
                {{ t('modelPlaza.table.customReference') }}
              </span>
              <span
                v-if="row.model.long_context_basis === 'marginal'"
                class="rounded-md bg-muted px-1.5 py-0.5 text-xs font-medium text-muted"
                :title="t('modelPlaza.table.tierHintMarginal')"
              >
                {{ t('modelPlaza.table.marginalBadge') }}
              </span>
              <span
                v-if="row.model.pricing?.max_reasoning_effort_multiplier"
                class="rounded-md bg-amber-50 px-1.5 py-0.5 text-xs font-medium text-amber-700 dark:bg-amber-900/20 dark:text-amber-300"
                :title="t('modelPlaza.table.maxReasoningMultiplierHint', { multiplier: row.model.pricing.max_reasoning_effort_multiplier })"
              >
                {{ t('modelPlaza.table.maxReasoningMultiplierBadge', { multiplier: row.model.pricing.max_reasoning_effort_multiplier }) }}
              </span>
            </div>
            <div
              v-if="row.toolSpec"
              class="mt-1 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11px] leading-4 text-dimmed"
              data-testid="plaza-tool-billing-label"
            >
              <span>{{ t('modelPlaza.table.billingLabel') }}:</span>
              <code class="rounded bg-elevated px-1.5 py-px font-mono text-[10.5px] text-muted">{{ row.model.name }}</code>
            </div>

            <!-- 元数据与能力芯片 -->
            <div
              v-if="row.hasModelMetadata"
              class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] leading-4 text-muted"
            >
              <span v-if="row.model.context_window" class="whitespace-nowrap" :title="t('modelPlaza.table.contextHint')">
                {{ t('modelPlaza.table.contextLabel') }}
                <span class="font-mono font-medium text-default">{{ formatContextSize(row.model.context_window) }}</span>
              </span>
              <span v-if="row.model.max_output_tokens" class="whitespace-nowrap" :title="t('modelPlaza.table.maxOutputHint')">
                {{ t('modelPlaza.table.maxOutputLabel') }}
                <span class="font-mono font-medium text-default">{{ formatContextSize(row.model.max_output_tokens) }}</span>
              </span>
              <span
                v-for="chip in row.capabilityChips"
                :key="chip.key"
                class="inline-flex whitespace-nowrap items-center rounded-md bg-muted px-1.5 py-0.5 text-xs font-medium text-muted"
              >
                {{ chip.label }}
              </span>
              <button
                v-if="row.model.description"
                type="button"
                class="plaza-meta-toggle inline-flex min-h-11 items-center whitespace-nowrap px-1.5 text-xs sm:min-h-0 sm:px-0"
                :title="row.model.description"
                :aria-expanded="isDescriptionOpen(row.model)"
                @click="toggleDescription(row.model)"
              >
                {{ isDescriptionOpen(row.model) ? t('modelPlaza.table.descriptionHide') : t('modelPlaza.table.descriptionToggle') }}
              </button>
            </div>
            <p v-if="isDescriptionOpen(row.model)" class="plaza-model-description">
              {{ row.model.description }}
            </p>
          </div>

          <!-- 右上角倍率 -->
          <div class="shrink-0 whitespace-nowrap rounded-md bg-elevated px-2 py-0.5 text-right font-mono text-xs" data-testid="plaza-mobile-rate">
            <span v-if="row.usesIndependentMediaRate" class="font-bold text-default">{{ row.requestRate }}x</span>
            <template v-else-if="hasCustomRate">
              <span class="mr-1 text-dimmed line-through">{{ rateMultiplier }}x</span>
              <span class="font-bold text-primary-600 dark:text-primary-400">{{ effectiveRate }}x</span>
            </template>
            <span v-else class="font-bold text-default">{{ effectiveRate }}x</span>
          </div>
        </div>

        <!-- 分时倍率芯片 -->
        <div v-if="row.timeGroups.length" class="flex flex-wrap gap-1">
          <span
            v-for="g in row.timeGroups"
            :key="g.multiplier"
            :class="[
              'inline-flex flex-wrap items-center gap-x-1 rounded-md px-1.5 py-0.5 text-xs font-medium leading-4',
              g.rate > effectiveRate
                ? 'bg-rose-50 text-rose-700 dark:bg-rose-900/20 dark:text-rose-300'
                : 'bg-emerald-50 text-emerald-700 dark:bg-emerald-900/20 dark:text-emerald-300'
            ]"
            :title="timePricingHint(row.model, g)"
          >
            <span class="font-mono font-bold">{{ g.rate }}x</span>
            <span v-if="row.model.time_pricing?.weekdays_only">{{ t('modelPlaza.table.timePricingWeekdays') }}</span>
            <span class="font-mono">{{ g.windows.join(' · ') }}</span>
          </span>
        </div>

        <!-- 实付价格区 -->
        <div class="pz-bg rounded-xl px-3 py-2.5 space-y-2">
          <div class="flex items-baseline justify-between gap-2">
            <span class="pz-title text-xs font-semibold">{{ t('modelPlaza.table.paidPrice') }}</span>
            <span v-if="row.billingMode === BILLING_MODE_TOKEN" class="pz-unit text-[11px]">
              {{ unitPerMillionLabel(row.paidCurrency) }}
            </span>
          </div>

          <template v-if="row.billingMode === BILLING_MODE_TOKEN">
            <!-- 阶梯价 -->
            <div v-if="row.paidIntervals.length" class="space-y-1.5">
              <div
                v-for="(iv, idx) in row.paidIntervals"
                :key="idx"
                class="rounded-lg bg-default/70 px-2.5 py-1.5 text-xs"
              >
                <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
                  <span class="font-medium text-dimmed" :title="row.tierHint">{{ tierLabel(iv) }}</span>
                  <div class="flex flex-wrap items-center gap-x-3 gap-y-0.5 font-mono font-semibold text-highlighted">
                    <span class="whitespace-nowrap">
                      <span class="mr-1 font-sans text-[11px] font-normal text-dimmed">{{ t('modelPlaza.table.input') }}</span>
                      {{ paidPerMillion(row.model, iv.input_price) }}
                    </span>
                    <span class="whitespace-nowrap">
                      <span class="mr-1 font-sans text-[11px] font-normal text-dimmed">{{ t('modelPlaza.table.output') }}</span>
                      {{ paidPerMillion(row.model, iv.output_price) }}
                    </span>
                  </div>
                </div>
                <div
                  v-if="row.hasPaidTierCache && hasIntervalCache(iv)"
                  class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 font-mono text-[11px] text-default"
                >
                  <span class="whitespace-nowrap">
                    <span class="font-sans text-dimmed">{{ t('modelPlaza.table.cacheWriteShort') }}</span>
                    {{ paidPerMillion(row.model, iv.cache_write_price) }}
                  </span>
                  <span v-if="iv.cache_write_1h_price != null" class="whitespace-nowrap text-dimmed">
                    (1h <span class="text-default">{{ paidPerMillion(row.model, iv.cache_write_1h_price) }}</span>)
                  </span>
                  <span v-if="iv.cache_write_12h_price != null" class="whitespace-nowrap text-dimmed">
                    (12h <span class="text-default">{{ paidPerMillion(row.model, iv.cache_write_12h_price) }}</span>)
                  </span>
                  <span class="whitespace-nowrap">
                    <span class="font-sans text-dimmed">{{ t('modelPlaza.table.cacheReadShort') }}</span>
                    {{ paidPerMillion(row.model, iv.cache_read_price) }}
                  </span>
                </div>
              </div>
              <div
                v-if="!row.hasPaidTierCache && row.hasCachePricing"
                class="flex flex-wrap items-center gap-x-2.5 gap-y-1 rounded-lg bg-default/55 px-2.5 py-1.5 font-mono text-xs text-default"
              >
                <span class="font-sans text-[11px] text-dimmed">{{ t('modelPlaza.table.cache') }}:</span>
                <span class="whitespace-nowrap">
                  <span class="mr-1 font-sans text-dimmed">{{ t('modelPlaza.table.cacheWrite') }}</span>
                  {{ paidPerMillion(row.model, row.model.pricing?.cache_write_price) }}
                </span>
                <span v-if="row.model.pricing?.cache_write_1h_price != null" class="whitespace-nowrap text-[11px] text-dimmed">
                  (1h <span class="text-default">{{ paidPerMillion(row.model, row.model.pricing.cache_write_1h_price) }}</span>)
                </span>
                <span v-if="row.model.pricing?.cache_write_12h_price != null" class="whitespace-nowrap text-[11px] text-dimmed">
                  (12h <span class="text-default">{{ paidPerMillion(row.model, row.model.pricing.cache_write_12h_price) }}</span>)
                </span>
                <span class="whitespace-nowrap">
                  <span class="mr-1 font-sans text-dimmed">{{ t('modelPlaza.table.cacheRead') }}</span>
                  {{ paidPerMillion(row.model, row.model.pricing?.cache_read_price) }}
                </span>
              </div>
            </div>

            <!-- 平价 token 模式 -->
            <template v-else>
              <div class="grid grid-cols-2 gap-2 text-xs">
                <div class="rounded-lg bg-default/70 px-2.5 py-1.5">
                  <div class="text-[11px] text-dimmed">{{ t('modelPlaza.table.input') }}</div>
                  <div class="mt-0.5 font-mono text-sm font-semibold text-highlighted">
                    {{ paidPerMillion(row.model, row.model.pricing?.input_price) }}
                  </div>
                </div>
                <div class="rounded-lg bg-default/70 px-2.5 py-1.5">
                  <div class="text-[11px] text-dimmed">{{ t('modelPlaza.table.output') }}</div>
                  <div class="mt-0.5 font-mono text-sm font-semibold text-highlighted">
                    {{ paidPerMillion(row.model, row.model.pricing?.output_price) }}
                  </div>
                </div>
              </div>
              <div
                v-if="row.hasCachePricing"
                class="flex flex-wrap items-center gap-x-2.5 gap-y-1 rounded-lg bg-default/55 px-2.5 py-1.5 font-mono text-xs text-default"
              >
                <span class="font-sans text-[11px] text-dimmed">{{ t('modelPlaza.table.cache') }}:</span>
                <span class="whitespace-nowrap">
                  <span class="mr-1 font-sans text-dimmed">{{ t('modelPlaza.table.cacheWrite') }}</span>
                  {{ paidPerMillion(row.model, row.model.pricing?.cache_write_price) }}
                </span>
                <span v-if="row.model.pricing?.cache_write_1h_price != null" class="whitespace-nowrap text-[11px] text-dimmed">
                  (1h <span class="text-default">{{ paidPerMillion(row.model, row.model.pricing.cache_write_1h_price) }}</span>)
                </span>
                <span v-if="row.model.pricing?.cache_write_12h_price != null" class="whitespace-nowrap text-[11px] text-dimmed">
                  (12h <span class="text-default">{{ paidPerMillion(row.model, row.model.pricing.cache_write_12h_price) }}</span>)
                </span>
                <span class="whitespace-nowrap">
                  <span class="mr-1 font-sans text-dimmed">{{ t('modelPlaza.table.cacheRead') }}</span>
                  {{ paidPerMillion(row.model, row.model.pricing?.cache_read_price) }}
                </span>
              </div>
            </template>
          </template>

          <!-- 按次 / 按图 / 按秒模式 -->
          <template v-else>
            <div v-if="row.requestIntervals.length" class="flex flex-wrap items-center gap-1.5">
              <span
                v-for="(iv, idx) in row.requestIntervals"
                :key="idx"
                class="inline-flex items-center gap-1 rounded-md bg-default/80 px-2 py-0.5 font-mono text-xs text-highlighted"
              >
                <span class="font-sans text-dimmed">{{ tierLabel(iv) }}</span>
                {{ paidRequestPrice(row.model, iv.per_request_price) }}<span class="font-sans text-dimmed">{{ row.perUnitSuffix }}</span>
              </span>
            </div>
            <div v-else-if="row.model.pricing?.per_request_price != null" class="flex items-baseline gap-1">
              <span class="font-mono text-sm font-semibold text-highlighted">
                {{ paidRequestPrice(row.model, row.model.pricing.per_request_price) }}
              </span>
              <span class="text-xs text-dimmed">{{ row.perUnitSuffix }}</span>
            </div>
            <span v-else class="text-xs text-dimmed">-</span>
          </template>
        </div>

        <!-- 官方参考价区（仅在有同口径官方价时展示） -->
        <div
          v-if="row.hasMobileOfficialPricing"
          class="rounded-xl bg-elevated/55 px-3 py-2 text-xs text-muted space-y-1.5"
          data-testid="plaza-mobile-official"
        >
          <div class="flex items-baseline justify-between gap-2 text-[11px] text-dimmed">
            <span class="font-medium">{{ t('modelPlaza.table.officialPrice') }}</span>
            <span v-if="row.billingMode === BILLING_MODE_TOKEN">{{ unitPerMillionLabel(row.officialCurrency) }}</span>
          </div>

          <template v-if="row.billingMode === BILLING_MODE_TOKEN && row.model.official_pricing">
            <div v-if="row.officialIntervals.length" class="space-y-1.5">
              <div
                v-for="(iv, idx) in row.officialIntervals"
                :key="idx"
                class="space-y-0.5 font-mono text-[11px]"
              >
                <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-0.5">
                  <span class="font-sans text-dimmed" :title="t('modelPlaza.table.tierHint')">{{ tierLabel(iv) }}</span>
                  <div class="flex flex-wrap items-center gap-x-2.5 gap-y-0.5">
                    <span class="whitespace-nowrap"><span class="mr-1 font-sans text-dimmed">{{ t('modelPlaza.table.input') }}</span>{{ official(row.model, iv.input_price) }}</span>
                    <span class="whitespace-nowrap"><span class="mr-1 font-sans text-dimmed">{{ t('modelPlaza.table.output') }}</span>{{ official(row.model, iv.output_price) }}</span>
                  </div>
                </div>
                <div
                  v-if="row.hasOfficialTierCache && hasIntervalCache(iv)"
                  class="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11px]"
                >
                  <span class="whitespace-nowrap">
                    <span class="font-sans text-dimmed">{{ t('modelPlaza.table.cacheWriteShort') }}</span>
                    {{ official(row.model, iv.cache_write_price) }}
                  </span>
                  <span v-if="iv.cache_write_1h_price != null" class="whitespace-nowrap text-dimmed">
                    (1h <span class="text-muted">{{ official(row.model, iv.cache_write_1h_price) }}</span>)
                  </span>
                  <span v-if="iv.cache_write_12h_price != null" class="whitespace-nowrap text-dimmed">
                    (12h <span class="text-muted">{{ official(row.model, iv.cache_write_12h_price) }}</span>)
                  </span>
                  <span class="whitespace-nowrap">
                    <span class="font-sans text-dimmed">{{ t('modelPlaza.table.cacheReadShort') }}</span>
                    {{ official(row.model, iv.cache_read_price) }}
                  </span>
                </div>
              </div>
              <div
                v-if="!row.hasOfficialTierCache && row.hasOfficialCache"
                class="flex flex-wrap items-center gap-x-2.5 gap-y-0.5 pt-0.5 font-mono text-[11px]"
              >
                <span class="whitespace-nowrap">
                  <span class="mr-1 font-sans text-dimmed">{{ t('modelPlaza.table.cacheWrite') }}</span>{{ official(row.model, row.model.official_pricing.cache_write_price) }}
                </span>
                <span v-if="row.model.official_pricing.cache_write_1h_price != null" class="whitespace-nowrap text-dimmed">
                  (1h <span class="text-muted">{{ official(row.model, row.model.official_pricing.cache_write_1h_price) }}</span>)
                </span>
                <span v-if="row.model.official_pricing.cache_write_12h_price != null" class="whitespace-nowrap text-dimmed">
                  (12h <span class="text-muted">{{ official(row.model, row.model.official_pricing.cache_write_12h_price) }}</span>)
                </span>
                <span class="whitespace-nowrap">
                  <span class="mr-1 font-sans text-dimmed">{{ t('modelPlaza.table.cacheRead') }}</span>{{ official(row.model, row.model.official_pricing.cache_read_price) }}
                </span>
              </div>
            </div>

            <div v-else class="flex flex-wrap items-center gap-x-2.5 gap-y-1 font-mono text-xs">
              <span class="whitespace-nowrap"><span class="mr-1 font-sans text-dimmed">{{ t('modelPlaza.table.input') }}</span>{{ official(row.model, row.model.official_pricing.input_price) }}</span>
              <span class="whitespace-nowrap"><span class="mr-1 font-sans text-dimmed">{{ t('modelPlaza.table.output') }}</span>{{ official(row.model, row.model.official_pricing.output_price) }}</span>
              <template v-if="row.hasOfficialCache">
                <span class="whitespace-nowrap">
                  <span class="mr-1 font-sans text-dimmed">{{ t('modelPlaza.table.cacheWrite') }}</span>{{ official(row.model, row.model.official_pricing.cache_write_price) }}
                </span>
                <span v-if="row.model.official_pricing.cache_write_1h_price != null" class="whitespace-nowrap text-[11px] text-dimmed">
                  (1h <span class="text-muted">{{ official(row.model, row.model.official_pricing.cache_write_1h_price) }}</span>)
                </span>
                <span v-if="row.model.official_pricing.cache_write_12h_price != null" class="whitespace-nowrap text-[11px] text-dimmed">
                  (12h <span class="text-muted">{{ official(row.model, row.model.official_pricing.cache_write_12h_price) }}</span>)
                </span>
                <span class="whitespace-nowrap">
                  <span class="mr-1 font-sans text-dimmed">{{ t('modelPlaza.table.cacheRead') }}</span>{{ official(row.model, row.model.official_pricing.cache_read_price) }}
                </span>
              </template>
            </div>
          </template>

          <div v-else-if="row.model.official_pricing?.per_request_price != null" class="flex items-baseline gap-1">
            <span class="font-mono text-xs font-medium text-default">
              {{ officialRequestPrice(row.model, row.model.official_pricing.per_request_price) }}
            </span>
            <span class="text-[11px] text-dimmed">{{ row.perUnitSuffix }}</span>
          </div>
        </div>
      </article>
    </div>

    <table v-else class="w-full min-w-[980px] table-auto border-collapse text-sm tabular-nums">
      <colgroup>
        <col class="w-[26%]" />
        <col class="w-[10%]" />
        <col class="w-[8%]" />
        <col class="w-[16%]" />
        <col class="w-[10%]" />
        <col class="w-[8%]" />
        <col class="w-[15%]" />
        <col class="w-[7%]" />
      </colgroup>
      <thead>
        <tr
          class="text-xs font-semibold uppercase tracking-wider text-muted"
        >
          <th
            rowspan="2"
            class="min-w-[240px] whitespace-nowrap border-r border-muted py-2.5 pl-5 pr-4 text-left align-middle"
          >
            {{ t('modelPlaza.table.model') }}
          </th>
          <th colspan="3" class="pz-bg px-3 pt-2 text-center">
            <div class="pz-title whitespace-nowrap border-b pb-2 font-semibold">
              {{ t('modelPlaza.table.paidPrice') }}
              <span class="pz-unit ml-1 normal-case font-normal">{{ paidHeaderUnitPerMillion }}</span>
            </div>
          </th>
          <th
            colspan="3"
            class="border-l border-muted px-3 pt-2 text-center"
          >
            <div class="whitespace-nowrap border-b border-default pb-2 text-dimmed">
              {{ t('modelPlaza.table.officialPrice') }}
              <span class="ml-1 normal-case font-normal text-dimmed">{{ officialHeaderUnitPerMillion }}</span>
            </div>
          </th>
          <th
            rowspan="2"
            class="whitespace-nowrap border-l border-muted py-2.5 pl-3 pr-5 text-right align-middle"
          >
            {{ t('modelPlaza.table.rate') }}
          </th>
        </tr>
        <tr
          class="border-b border-default text-left text-[11px] font-medium uppercase leading-4 tracking-wide text-dimmed"
        >
          <th class="pz-bg whitespace-nowrap px-3 py-2 font-medium">{{ t('modelPlaza.table.input') }}</th>
          <th class="pz-bg whitespace-nowrap px-3 py-2 font-medium">{{ t('modelPlaza.table.output') }}</th>
          <th class="pz-bg whitespace-nowrap px-3 py-2 font-medium">{{ t('modelPlaza.table.cache') }}</th>
          <th class="whitespace-nowrap border-l border-muted px-3 py-2 font-medium">
            {{ t('modelPlaza.table.input') }}
          </th>
          <th class="whitespace-nowrap px-3 py-2 font-medium">{{ t('modelPlaza.table.output') }}</th>
          <th class="whitespace-nowrap px-3 py-2 font-medium">{{ t('modelPlaza.table.cache') }}</th>
        </tr>
      </thead>
      <tbody>
        <tr
          v-for="row in sortedRows"
          :key="row.key"
          class="border-b border-muted transition-colors last:border-b-0 hover:bg-elevated/50"
        >
          <!-- 模型名 + 非 token 计费模式徽章;用固定保底宽度防止长缓存列在 table-auto 下挤压模型列 -->
          <td class="border-r border-muted py-3 pl-5 pr-4 align-middle">
            <div class="min-w-[228px] max-w-[320px]">
              <div class="flex flex-wrap items-center gap-1.5">
                <template v-if="row.toolSpec">
                  <span
                    class="inline-flex items-center rounded bg-sky-500/12 px-1.5 py-0.5 font-mono text-[10px] font-semibold tracking-wide text-sky-700 ring-1 ring-inset ring-sky-500/20 dark:bg-sky-400/15 dark:text-sky-300 dark:ring-sky-400/25"
                  >
                    {{ row.toolSpec.method }}
                  </span>
                  <span class="font-mono text-[13px] font-semibold text-highlighted">
                    {{ row.toolSpec.path }}
                  </span>
                  <span
                    class="rounded-md bg-elevated px-1.5 py-0.5 text-[10px] font-medium text-default"
                  >
                    {{ t(row.toolSpec.titleKey) }}
                  </span>
                </template>
                <span v-else class="wrap-anywhere font-medium leading-5 text-highlighted">{{ row.model.name }}</span>
                <span
                  v-if="platform && row.model.platform !== platform"
                  :class="[
                    'inline-flex whitespace-nowrap items-center rounded-md px-1.5 py-0.5 text-[10px] font-medium',
                    platformBadgeLightClass(row.model.platform)
                  ]"
                >
                  {{ platformLabel(row.model.platform) }}
                </span>
                <span
                  v-if="row.billingMode !== BILLING_MODE_TOKEN"
                  class="whitespace-nowrap rounded-md bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted"
                >
                  {{ row.billingModeLabel }}
                </span>
                <span
                  v-if="row.model.official_pricing?.custom"
                  class="whitespace-nowrap rounded-md bg-emerald-50 px-1.5 py-0.5 text-[11px] font-medium text-emerald-700 dark:bg-emerald-900/20 dark:text-emerald-300"
                  :title="t('modelPlaza.table.customReferenceHint')"
                >
                  {{ t('modelPlaza.table.customReference') }}
                </span>
                <span
                  v-if="row.model.long_context_basis === 'marginal'"
                  class="whitespace-nowrap rounded-md bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted"
                  :title="t('modelPlaza.table.tierHintMarginal')"
                >
                  {{ t('modelPlaza.table.marginalBadge') }}
                </span>
                <span
                  v-if="row.model.pricing?.max_reasoning_effort_multiplier"
                  class="whitespace-nowrap rounded-md bg-amber-50 px-1.5 py-0.5 text-[10px] font-medium text-amber-700 dark:bg-amber-900/20 dark:text-amber-300"
                  :title="t('modelPlaza.table.maxReasoningMultiplierHint', { multiplier: row.model.pricing.max_reasoning_effort_multiplier })"
                >
                  {{ t('modelPlaza.table.maxReasoningMultiplierBadge', { multiplier: row.model.pricing.max_reasoning_effort_multiplier }) }}
                </span>
              </div>
              <div
                v-if="row.toolSpec"
                class="mt-1 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11px] leading-4 text-dimmed"
                data-testid="plaza-tool-billing-label"
              >
                <span>{{ t('modelPlaza.table.billingLabel') }}:</span>
                <code class="rounded bg-elevated px-1.5 py-px font-mono text-[10.5px] text-muted">{{ row.model.name }}</code>
              </div>
              <!-- 元数据:规格参数与能力芯片分节排布，单行紧凑无折断 -->
              <div
                v-if="row.hasModelMetadata"
                class="mt-1.5 space-y-1 text-[11px] leading-4 text-muted"
              >
                <div
                  v-if="row.model.context_window || row.model.max_output_tokens"
                  class="flex flex-wrap items-center gap-x-2.5 gap-y-0.5"
                >
                  <span v-if="row.model.context_window" class="whitespace-nowrap" :title="t('modelPlaza.table.contextHint')">
                    {{ t('modelPlaza.table.contextLabel') }}
                    <span class="font-mono font-medium text-default">{{ formatContextSize(row.model.context_window) }}</span>
                  </span>
                  <span v-if="row.model.max_output_tokens" class="whitespace-nowrap" :title="t('modelPlaza.table.maxOutputHint')">
                    {{ t('modelPlaza.table.maxOutputLabel') }}
                    <span class="font-mono font-medium text-default">{{ formatContextSize(row.model.max_output_tokens) }}</span>
                  </span>
                </div>
                <div
                  v-if="row.capabilityChips.length || row.model.description"
                  class="flex flex-wrap items-center gap-1.5"
                >
                  <span
                    v-for="chip in row.capabilityChips"
                    :key="chip.key"
                    class="inline-flex whitespace-nowrap items-center rounded-md bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted"
                  >
                    {{ chip.label }}
                  </span>
                  <button
                    v-if="row.model.description"
                    type="button"
                    class="plaza-meta-toggle whitespace-nowrap"
                    :title="row.model.description"
                    :aria-expanded="isDescriptionOpen(row.model)"
                    @click="toggleDescription(row.model)"
                  >
                    {{ isDescriptionOpen(row.model) ? t('modelPlaza.table.descriptionHide') : t('modelPlaza.table.descriptionToggle') }}
                  </button>
                </div>
              </div>
              <p v-if="isDescriptionOpen(row.model)" class="plaza-model-description">
                {{ row.model.description }}
              </p>
              <!-- 分时倍率:相同倍率的时段合并成一个芯片,价格列只展示标准价;高于标准价用玫红,低于用翠绿 -->
              <div v-if="row.timeGroups.length" class="mt-1.5 flex flex-wrap gap-1">
                <span
                  v-for="g in row.timeGroups"
                  :key="g.multiplier"
                  :class="[
                    'inline-flex flex-wrap items-center gap-x-1 rounded-md px-1.5 py-0.5 text-xs font-medium leading-4',
                    g.rate > effectiveRate
                      ? 'bg-rose-50 text-rose-700 dark:bg-rose-900/20 dark:text-rose-300'
                      : 'bg-emerald-50 text-emerald-700 dark:bg-emerald-900/20 dark:text-emerald-300'
                  ]"
                  :title="timePricingHint(row.model, g)"
                >
                  <span class="font-mono font-bold">{{ g.rate }}x</span>
                  <span v-if="row.model.time_pricing?.weekdays_only">{{ t('modelPlaza.table.timePricingWeekdays') }}</span>
                  <span class="font-mono">{{ g.windows.join(' · ') }}</span>
                </span>
              </div>
            </div>
          </td>

          <!-- token 计费:输入 / 输出 / 缓存(写/读),有阶梯时每档一行;长 TTL 缓存折到次行并与输入/输出等高对齐 -->
          <template v-if="row.billingMode === BILLING_MODE_TOKEN">
            <td class="pz-cell px-3 py-3 align-middle font-mono font-semibold text-highlighted">
              <template v-if="row.paidIntervals.length">
                <div
                  v-for="(iv, idx) in row.paidIntervals"
                  :key="idx"
                  :class="tierRowClass(row, idx, 'whitespace-nowrap text-xs leading-5')"
                >
                  <span class="mr-1.5 inline-block min-w-[3.25rem] font-sans font-normal text-dimmed" :title="row.tierHint">{{ tierLabel(iv) }}</span>
                  {{ paidPerMillion(row.model, iv.input_price) }}
                </div>
              </template>
              <template v-else>{{ paidPerMillion(row.model, row.model.pricing?.input_price) }}</template>
            </td>
            <td class="pz-cell px-3 py-3 align-middle font-mono font-semibold text-highlighted">
              <template v-if="row.paidIntervals.length">
                <div
                  v-for="(iv, idx) in row.paidIntervals"
                  :key="idx"
                  :class="tierRowClass(row, idx, 'whitespace-nowrap text-xs leading-5')"
                  :title="row.tierHint"
                >
                  {{ paidPerMillion(row.model, iv.output_price) }}
                </div>
              </template>
              <template v-else>{{ paidPerMillion(row.model, row.model.pricing?.output_price) }}</template>
            </td>
            <td class="pz-cell px-3 py-3 align-middle">
              <template v-if="row.hasPaidTierCache">
                <div
                  v-for="(iv, idx) in row.paidIntervals"
                  :key="idx"
                  :class="tierRowClass(row, idx, 'font-mono text-xs leading-5 text-default')"
                  :title="row.tierHint"
                >
                  <template v-if="hasIntervalCache(iv)">
                    <div class="whitespace-nowrap">
                      <span class="font-sans font-normal text-dimmed">{{ t('modelPlaza.table.cacheWriteShort') }}</span>
                      {{ paidPerMillion(row.model, iv.cache_write_price) }}
                      <span class="ml-2 font-sans font-normal text-dimmed">{{ t('modelPlaza.table.cacheReadShort') }}</span>
                      {{ paidPerMillion(row.model, iv.cache_read_price) }}
                    </div>
                    <div
                      v-if="intervalHasExtendedCache(iv)"
                      class="mt-0.5 whitespace-nowrap text-[11px] leading-4 text-dimmed"
                    >
                      <span v-if="iv.cache_write_1h_price != null"
                        >(1h <span class="text-default">{{ paidPerMillion(row.model, iv.cache_write_1h_price) }}</span
                        >)</span
                      ><span
                        v-if="iv.cache_write_12h_price != null"
                        :class="iv.cache_write_1h_price != null ? 'ml-1.5' : ''"
                        >(12h <span class="text-default">{{ paidPerMillion(row.model, iv.cache_write_12h_price) }}</span
                        >)</span
                      >
                    </div>
                  </template>
                  <span v-else class="text-dimmed">-</span>
                </div>
              </template>
              <div
                v-else-if="row.hasCachePricing"
                class="space-y-0.5 font-mono text-xs text-default"
              >
                <div class="flex flex-wrap items-baseline gap-x-1.5 gap-y-0.5">
                  <span class="whitespace-nowrap">
                    <span class="mr-1 font-sans font-normal text-dimmed">{{ t('modelPlaza.table.cacheWrite') }}</span>
                    {{ paidPerMillion(row.model, row.model.pricing?.cache_write_price) }}
                  </span>
                  <span v-if="row.model.pricing?.cache_write_1h_price != null" class="whitespace-nowrap text-[11px] text-dimmed">
                    (1h <span class="text-default">{{ paidPerMillion(row.model, row.model.pricing.cache_write_1h_price) }}</span>)
                  </span>
                  <span v-if="row.model.pricing?.cache_write_12h_price != null" class="whitespace-nowrap text-[11px] text-dimmed">
                    (12h <span class="text-default">{{ paidPerMillion(row.model, row.model.pricing.cache_write_12h_price) }}</span>)
                  </span>
                </div>
                <div class="whitespace-nowrap">
                  <span class="mr-1 font-sans font-normal text-dimmed">{{ t('modelPlaza.table.cacheRead') }}</span>
                  {{ paidPerMillion(row.model, row.model.pricing?.cache_read_price) }}
                </div>
              </div>
              <span v-else class="text-dimmed">-</span>
            </td>
          </template>

          <!-- 按次 / 按图片计费:实付区整体合并,阶梯芯片或单一按次价 -->
          <template v-else>
            <td colspan="3" class="pz-cell px-3 py-3 align-middle">
              <div
                v-if="row.requestIntervals.length"
                class="flex flex-wrap items-center gap-1.5"
              >
                <span
                  v-for="(iv, idx) in row.requestIntervals"
                  :key="idx"
                  class="inline-flex items-center gap-1 rounded-md bg-muted px-2 py-0.5 font-mono text-xs text-default"
                >
                  <span class="font-sans text-dimmed">{{ tierLabel(iv) }}</span>
                  {{ paidRequestPrice(row.model, iv.per_request_price)
                  }}<span class="font-sans text-dimmed">{{ row.perUnitSuffix }}</span>
                </span>
              </div>
              <template v-else-if="row.model.pricing?.per_request_price != null">
                <span class="font-mono font-semibold text-highlighted">
                  {{ paidRequestPrice(row.model, row.model.pricing.per_request_price) }}
                </span>
                <span class="ml-1 text-xs text-dimmed">{{ row.perUnitSuffix }}</span>
              </template>
              <span v-else class="text-dimmed">-</span>
            </td>
          </template>

          <!-- 官方价格(参考价,不乘倍率;token 行拆三列,非 token 行合并一格展示同单位官方价或单个 -) -->
          <template v-if="row.billingMode === BILLING_MODE_TOKEN">
            <td
              class="border-l border-muted px-3 py-3 align-middle font-mono text-xs text-muted"
            >
              <template v-if="row.officialIntervals.length">
                <div
                  v-for="(iv, idx) in row.officialIntervals"
                  :key="idx"
                  :class="tierRowClass(row, idx, 'whitespace-nowrap leading-5')"
                >
                  <span class="mr-1.5 inline-block min-w-[3.25rem] font-sans text-dimmed" :title="t('modelPlaza.table.tierHint')">{{ tierLabel(iv) }}</span>
                  {{ official(row.model, iv.input_price) }}
                </div>
              </template>
              <template v-else>{{ official(row.model, row.model.official_pricing?.input_price) }}</template>
            </td>
            <td class="px-3 py-3 align-middle font-mono text-xs text-muted">
              <template v-if="row.officialIntervals.length">
                <div
                  v-for="(iv, idx) in row.officialIntervals"
                  :key="idx"
                  :class="tierRowClass(row, idx, 'whitespace-nowrap leading-5')"
                  :title="t('modelPlaza.table.tierHint')"
                >
                  {{ official(row.model, iv.output_price) }}
                </div>
              </template>
              <template v-else>{{ official(row.model, row.model.official_pricing?.output_price) }}</template>
            </td>
            <td class="px-3 py-3 align-middle">
              <template v-if="row.hasOfficialTierCache">
                <div
                  v-for="(iv, idx) in row.officialIntervals"
                  :key="idx"
                  :class="tierRowClass(row, idx, 'font-mono text-xs leading-5 text-muted')"
                  :title="t('modelPlaza.table.tierHint')"
                >
                  <template v-if="hasIntervalCache(iv)">
                    <div class="whitespace-nowrap">
                      <span class="font-sans text-dimmed">{{ t('modelPlaza.table.cacheWriteShort') }}</span>
                      {{ official(row.model, iv.cache_write_price) }}
                      <span class="ml-2 font-sans text-dimmed">{{ t('modelPlaza.table.cacheReadShort') }}</span>
                      {{ official(row.model, iv.cache_read_price) }}
                    </div>
                    <div
                      v-if="intervalHasExtendedCache(iv)"
                      class="mt-0.5 whitespace-nowrap text-[11px] leading-4 text-dimmed"
                    >
                      <span v-if="iv.cache_write_1h_price != null"
                        >(1h <span class="text-muted">{{ official(row.model, iv.cache_write_1h_price) }}</span
                        >)</span
                      ><span
                        v-if="iv.cache_write_12h_price != null"
                        :class="iv.cache_write_1h_price != null ? 'ml-1.5' : ''"
                        >(12h <span class="text-muted">{{ official(row.model, iv.cache_write_12h_price) }}</span
                        >)</span
                      >
                    </div>
                  </template>
                  <span v-else class="text-dimmed">-</span>
                </div>
              </template>
              <div
                v-else-if="row.model.official_pricing && row.hasOfficialCache"
                class="space-y-0.5 font-mono text-xs text-muted"
              >
                <div class="flex flex-wrap items-baseline gap-x-1.5 gap-y-0.5">
                  <span class="whitespace-nowrap">
                    <span class="mr-1 font-sans font-normal text-dimmed">{{ t('modelPlaza.table.cacheWrite') }}</span>
                    {{ official(row.model, row.model.official_pricing.cache_write_price) }}
                  </span>
                  <span v-if="row.model.official_pricing.cache_write_1h_price != null" class="whitespace-nowrap text-[11px] text-dimmed">
                    (1h <span class="text-muted">{{ official(row.model, row.model.official_pricing.cache_write_1h_price) }}</span>)
                  </span>
                  <span v-if="row.model.official_pricing.cache_write_12h_price != null" class="whitespace-nowrap text-[11px] text-dimmed">
                    (12h <span class="text-muted">{{ official(row.model, row.model.official_pricing.cache_write_12h_price) }}</span>)
                  </span>
                </div>
                <div class="whitespace-nowrap">
                  <span class="mr-1 font-sans font-normal text-dimmed">{{ t('modelPlaza.table.cacheRead') }}</span>
                  {{ official(row.model, row.model.official_pricing.cache_read_price) }}
                </div>
              </div>
              <span v-else class="text-dimmed">-</span>
            </td>
          </template>
          <template v-else>
            <td
              colspan="3"
              class="border-l border-muted px-3 py-3 align-middle"
              data-testid="plaza-official-non-token"
            >
              <template v-if="row.model.official_pricing?.per_request_price != null">
                <span class="font-mono text-xs font-medium text-muted">
                  {{ officialRequestPrice(row.model, row.model.official_pricing.per_request_price) }}
                </span>
                <span class="ml-1 text-xs text-dimmed">{{ row.perUnitSuffix }}</span>
              </template>
              <span v-else class="font-mono text-xs text-dimmed">-</span>
            </td>
          </template>

          <!-- 折扣倍率(生图/视频独立倍率行展示独立倍率;专属倍率划线展示原倍率;分时倍率见模型名下的芯片) -->
          <td
            class="whitespace-nowrap border-l border-muted py-3 pl-3 pr-5 text-right align-middle font-mono text-xs"
          >
            <span
              v-if="row.usesIndependentMediaRate"
              class="font-bold text-default"
              >{{ row.requestRate }}x</span
            >
            <template v-else-if="hasCustomRate">
              <span class="mr-1 text-dimmed line-through">{{ rateMultiplier }}x</span>
              <span class="font-bold text-primary-600 dark:text-primary-400">{{ effectiveRate }}x</span>
            </template>
            <span v-else class="font-bold text-default">{{ effectiveRate }}x</span>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatScaled, resolveIntervalPrices } from '@/utils/pricing'
import { deepSeekToolSortOrder, getDeepSeekToolSpec, isDeepSeekToolModel } from '@/utils/deepseekTools'
import { platformAccentColor, platformBadgeLightClass, platformLabel } from '@/utils/platformColors'
import {
  BILLING_MODE_TOKEN,
  BILLING_MODE_IMAGE,
  BILLING_MODE_VIDEO,
  type BillingMode
} from '@/constants/channel'
import type { PlazaModel, PlazaTimePricingPeriod } from '@/api/modelPlaza'
import type { UserPricingInterval } from '@/api/channels'

const props = defineProps<{
  models: PlazaModel[]
  /** 分组平台;实付分区底色随平台着色,未知平台回退品牌青。 */
  platform?: string
  /** 分组默认倍率。 */
  rateMultiplier: number
  /** 用户专属倍率;与默认不同,实付价按此计算并划线展示原倍率。 */
  userRateMultiplier?: number | null
  /** 生图独立倍率:true 时图片计费模型的实付倍率取 imageRateMultiplier,不取分组/专属倍率。 */
  imageRateIndependent?: boolean
  imageRateMultiplier?: number | null
  /** 视频独立倍率:true 时视频按秒计费模型的实付倍率取 videoRateMultiplier,不取分组/专属倍率。 */
  videoRateIndependent?: boolean
  videoRateMultiplier?: number | null
  /** 工具独立倍率:true 时 DeepSeek 工具端点的实付倍率取 toolRateMultiplier,不取分组/专属倍率。 */
  toolRateIndependent?: boolean
  toolRateMultiplier?: number | null
  /**
   * 高峰窗口描述(含倍率与服务器时区标注),空串/缺省 = 分组未启用高峰。
   * 表格所有价格均为不含高峰因子的口径,该窗口仅用于分时时段行的 tooltip 披露:
   * 与高峰重叠的部分实付还会再乘高峰倍率。
   */
  peakWindow?: string
  peakRateMultiplier?: number | null
}>()

const { t } = useI18n()

const desktopViewportQuery = '(min-width: 768px)'
const isDesktopViewport = ref(
  typeof window === 'undefined' || typeof window.matchMedia !== 'function'
    ? true
    : window.matchMedia(desktopViewportQuery).matches
)
let desktopViewportMedia: MediaQueryList | null = null

function onDesktopViewportChange(event: MediaQueryListEvent) {
  isDesktopViewport.value = event.matches
}

onMounted(() => {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return
  desktopViewportMedia = window.matchMedia(desktopViewportQuery)
  isDesktopViewport.value = desktopViewportMedia.matches
  if (typeof desktopViewportMedia.addEventListener === 'function') {
    desktopViewportMedia.addEventListener('change', onDesktopViewportChange)
  } else if (typeof desktopViewportMedia.addListener === 'function') {
    desktopViewportMedia.addListener(onDesktopViewportChange)
  }
})

onBeforeUnmount(() => {
  if (!desktopViewportMedia) return
  if (typeof desktopViewportMedia.removeEventListener === 'function') {
    desktopViewportMedia.removeEventListener('change', onDesktopViewportChange)
  } else if (typeof desktopViewportMedia.removeListener === 'function') {
    desktopViewportMedia.removeListener(onDesktopViewportChange)
  }
  desktopViewportMedia = null
})

/** 已展开简介的行(默认收起),key 与表格 v-for 一致。 */
const openDescriptions = ref<Set<string>>(new Set())

function modelRowKey(m: PlazaModel): string {
  return `${m.platform}:${m.name}`
}

function isDescriptionOpen(m: PlazaModel): boolean {
  return openDescriptions.value.has(modelRowKey(m))
}

function toggleDescription(m: PlazaModel): void {
  const next = new Set(openDescriptions.value)
  const key = modelRowKey(m)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  openDescriptions.value = next
}

/** 有任一可展示字段才渲染元数据行(旧后端不返回元数据时整行隐藏)。 */
function hasModelMetadata(m: PlazaModel): boolean {
  return Boolean(
    m.context_window ||
      m.max_output_tokens ||
      m.reasoning != null ||
      m.tool_call != null ||
      m.input_modalities?.length ||
      m.description
  )
}

interface CapabilityChip {
  key: string
  label: string
}

/** 能力芯片只展示明确的布尔能力;未知模态不猜。 */
function capabilityChips(m: PlazaModel): CapabilityChip[] {
  const chips: CapabilityChip[] = []
  if (m.reasoning) chips.push({ key: 'reasoning', label: t('modelPlaza.table.reasoning') })
  const input = m.input_modalities ?? []
  if (input.includes('image')) chips.push({ key: 'image', label: t('modelPlaza.table.imageInput') })
  if (input.includes('audio')) chips.push({ key: 'audio', label: t('modelPlaza.table.audioInput') })
  if (input.includes('video')) chips.push({ key: 'video', label: t('modelPlaza.table.videoInput') })
  if (input.includes('pdf')) chips.push({ key: 'pdf', label: t('modelPlaza.table.pdfInput') })
  if (m.tool_call) chips.push({ key: 'tools', label: t('modelPlaza.table.toolCall') })
  return chips
}

/** 上下文/输出按 1024 进制展示:1048576 → 1M,262144 → 256K,393216 → 384K。 */
function formatContextSize(n: number): string {
  if (n >= 1024 * 1024) return `${Math.round((n / (1024 * 1024)) * 10) / 10}M`
  if (n >= 1024) return `${Math.round((n / 1024) * 10) / 10}K`
  return String(n)
}

/** 实付分区只从平台拿一个主色,浅底/标题/下划线全部由 scoped CSS 用 color-mix 派生。 */
const accentStyle = computed(() => ({ '--plaza-accent': platformAccentColor(props.platform ?? '') }))

const PER_MILLION = 1_000_000

/**
 * 展示顺序:
 * 1. token 计费的排在前,按图/按次计费的沉到末尾——它们的官方 token 价与实付的按张/按次价不同量纲,混排无意义;
 * 2. 组内按官方输出价从高到低,无官方价的排最后;
 * 3. 同价按名称降序(新版本号在前,如 gpt-5.6 先于 gpt-5.5)。
 */
const sortedModels = computed(() => {
  return [...props.models].sort((a, b) => {
    const ta = billingMode(a) === BILLING_MODE_TOKEN
    const tb = billingMode(b) === BILLING_MODE_TOKEN
    if (ta !== tb) return ta ? -1 : 1
    if (!ta && !tb) {
      const da = deepSeekToolSortOrder(a.name)
      const db = deepSeekToolSortOrder(b.name)
      if (da !== db) return da - db
    }
    const pa = a.official_pricing?.output_price ?? null
    const pb = b.official_pricing?.output_price ?? null
    if (pa != null && pb != null && pa !== pb) return pb - pa
    if (pa != null && pb == null) return -1
    if (pa == null && pb != null) return 1
    return b.name.localeCompare(a.name)
  })
})

const effectiveRate = computed(() => props.userRateMultiplier ?? props.rateMultiplier)
const hasCustomRate = computed(
  () => props.userRateMultiplier != null && props.userRateMultiplier !== props.rateMultiplier
)

function billingMode(m: PlazaModel): BillingMode {
  return (m.pricing?.billing_mode || BILLING_MODE_TOKEN) as BillingMode
}

function billingModeLabel(m: PlazaModel): string {
  if (isDeepSeekToolModel(m.name)) {
    return t('modelPlaza.table.perTool')
  }
  switch (billingMode(m)) {
    case BILLING_MODE_IMAGE:
      return t('modelPlaza.table.perImage')
    case BILLING_MODE_VIDEO:
      return t('modelPlaza.table.perVideo')
    default:
      return t('modelPlaza.table.perRequest')
  }
}

/** 价格统一保底 2 位小数,更长的有效小数原样保留。 */
const MIN_DECIMALS = 2

function paidCurrency(m: PlazaModel): 'CNY' | 'USD' {
  const c = m.pricing_currency ?? m.pricing?.pricing_currency
  return c === 'CNY' ? 'CNY' : 'USD'
}

function officialCurrency(m: PlazaModel): 'CNY' | 'USD' {
  const c = m.official_pricing?.pricing_currency ?? m.pricing_currency ?? m.pricing?.pricing_currency
  return c === 'CNY' ? 'CNY' : 'USD'
}

function unitPerMillionLabel(currency: 'CNY' | 'USD'): string {
  return currency === 'CNY'
    ? t('modelPlaza.table.unitPerMillionCny')
    : t('modelPlaza.table.unitPerMillion')
}

function resolveHeaderUnitPerMillion(currencies: Array<'CNY' | 'USD'>): string {
  if (currencies.length === 0) return t('modelPlaza.table.unitPerMillion')
  const hasCny = currencies.includes('CNY')
  const hasUsd = currencies.includes('USD')
  if (hasCny && hasUsd) return t('modelPlaza.table.unitPerMillionNeutral')
  if (hasCny) return t('modelPlaza.table.unitPerMillionCny')
  return t('modelPlaza.table.unitPerMillion')
}

const paidHeaderUnitPerMillion = computed(() =>
  resolveHeaderUnitPerMillion(
    sortedModels.value
      .filter((m) => billingMode(m) === BILLING_MODE_TOKEN)
      .map((m) => paidCurrency(m))
  )
)

const officialHeaderUnitPerMillion = computed(() =>
  resolveHeaderUnitPerMillion(
    sortedModels.value
      .filter((m) => billingMode(m) === BILLING_MODE_TOKEN && m.official_pricing != null)
      .map((m) => officialCurrency(m))
  )
)

/** 实付价 = 渠道单价 × 生效倍率,按 $/1M 或 ¥/1M token 展示。分时倍率不进这里,见 timeGroups。 */
function paidPerMillion(m: PlazaModel, value: number | null | undefined): string {
  if (value == null) return '-'
  return formatScaled(value * effectiveRate.value, PER_MILLION, MIN_DECIMALS, paidCurrency(m))
}

/** 图片计费模型且分组开启生图独立倍率:实付倍率取独立倍率,与计费口径一致。 */
function usesIndependentImageRate(m: PlazaModel): boolean {
  return billingMode(m) === BILLING_MODE_IMAGE && props.imageRateIndependent === true
}

/** 视频按秒计费模型且分组开启视频独立倍率:实付倍率取独立倍率,与计费口径一致。 */
function usesIndependentVideoRate(m: PlazaModel): boolean {
  return billingMode(m) === BILLING_MODE_VIDEO && props.videoRateIndependent === true
}

/** DeepSeek 工具端点且分组开启工具独立倍率:实付倍率取独立倍率,与计费口径一致。 */
function usesIndependentToolRate(m: PlazaModel): boolean {
  return isDeepSeekToolModel(m.name) && props.toolRateIndependent === true
}

function usesIndependentMediaRate(m: PlazaModel): boolean {
  return usesIndependentImageRate(m) || usesIndependentVideoRate(m) || usesIndependentToolRate(m)
}

/** 按次/按图片/按秒/工具行的生效倍率。 */
function requestRate(m: PlazaModel): number {
  if (usesIndependentImageRate(m)) return props.imageRateMultiplier ?? 1
  if (usesIndependentVideoRate(m)) return props.videoRateMultiplier ?? 1
  if (usesIndependentToolRate(m)) return props.toolRateMultiplier ?? 1
  return effectiveRate.value
}

/** 按次 / 按图片 / 按秒单价(乘该行生效倍率,不换算 1M)。 */
function paidRequestPrice(m: PlazaModel, value: number | null | undefined): string {
  if (value == null) return '-'
  return formatScaled(value * requestRate(m), 1, MIN_DECIMALS, paidCurrency(m))
}

/** 官方参考价不乘倍率。 */
function official(m: PlazaModel, value: number | null | undefined): string {
  if (value == null) return '-'
  return formatScaled(value, PER_MILLION, MIN_DECIMALS, officialCurrency(m))
}

/** 非 token 模型的同单位官方参考价（不乘倍率，不换算 1M）。 */
function officialRequestPrice(m: PlazaModel, value: number | null | undefined): string {
  if (value == null) return '-'
  return formatScaled(value, 1, MIN_DECIMALS, officialCurrency(m))
}

function hasMobileOfficialPricing(m: PlazaModel): boolean {
  if (!m.official_pricing) return false
  if (billingMode(m) === BILLING_MODE_TOKEN) return true
  return m.official_pricing.per_request_price != null
}

/** 非 token 计费的单位后缀:DeepSeek 工具按各自单位展示,其余按图片 → "/ 张",按秒 → "/ 秒",按次 → "/ 次"。 */
function perUnitSuffix(m: PlazaModel): string {
  const toolSpec = getDeepSeekToolSpec(m.name)
  if (toolSpec) {
    return t(`modelPlaza.table.${toolSpec.unitKey}`)
  }
  switch (billingMode(m)) {
    case BILLING_MODE_IMAGE:
      return t('modelPlaza.table.perUnitImage')
    case BILLING_MODE_VIDEO:
      return t('modelPlaza.table.perUnitVideo')
    default:
      return t('modelPlaza.table.perUnitRequest')
  }
}

function hasCachePricing(m: PlazaModel): boolean {
  return m.pricing?.cache_write_price != null || m.pricing?.cache_write_1h_price != null || m.pricing?.cache_write_12h_price != null || m.pricing?.cache_read_price != null
}

function hasOfficialCache(o: NonNullable<PlazaModel['official_pricing']>): boolean {
  return o.cache_write_price != null || o.cache_read_price != null || o.cache_write_1h_price != null || o.cache_write_12h_price != null
}

/** 同一倍率的分时时段合并成一个芯片:rate = 生效倍率 × 时段倍率。 */
interface TimeGroup {
  multiplier: number
  rate: number
  windows: string[]
}

/** 分时倍率分组(后端只给出倍率 ≠ 1 的时段,已按开始时间升序):相同倍率的时段合并。 */
function timeGroups(m: PlazaModel): TimeGroup[] {
  const groups = new Map<number, TimeGroup>()
  for (const p of m.time_pricing?.periods ?? []) {
    let g = groups.get(p.multiplier)
    if (!g) {
      g = { multiplier: p.multiplier, rate: Math.round(effectiveRate.value * p.multiplier * 1000) / 1000, windows: [] }
      groups.set(p.multiplier, g)
    }
    g.windows.push(formatTimeWindow(p))
  }
  return [...groups.values()]
}

/**
 * 芯片 tooltip:时区、是否仅工作日、倍率算法;
 * 分组启用高峰倍率时追加披露——这里的倍率不含高峰因子,与高峰窗口重叠的部分实付再乘高峰倍率。
 */
function timePricingHint(m: PlazaModel, g: TimeGroup): string {
  const key = m.time_pricing?.weekdays_only
    ? 'modelPlaza.table.timePricingHintWeekdays'
    : 'modelPlaza.table.timePricingHint'
  let hint = t(key, {
    timezone: m.time_pricing?.timezone,
    rate: g.rate,
    base: effectiveRate.value,
    multiplier: g.multiplier
  })
  if (props.peakWindow) {
    hint += t('modelPlaza.table.timePricingHintPeak', {
      window: props.peakWindow,
      multiplier: props.peakRateMultiplier ?? 1
    })
  }
  return hint
}

/** “00:30–08:30”;整分钟的 HH:mm:ss 省略秒。 */
function formatTimeWindow(p: PlazaTimePricingPeriod): string {
  const clock = (v: string) => v.replace(/^(\d{2}:\d{2}):00$/, '$1')
  return `${clock(p.start_time)}–${clock(p.end_time)}`
}

/** 上下文档位按下限升序展示(后端已升序,此处兜底)。 */
function sortByContext(intervals: UserPricingInterval[]): UserPricingInterval[] {
  return [...intervals].sort((a, b) => a.min_tokens - b.min_tokens)
}

/** token 模式的阶梯定价(内联进输入/输出/缓存列)。 */
function tokenIntervals(m: PlazaModel): UserPricingInterval[] {
  return sortByContext(m.pricing?.intervals ?? []).map(iv => resolveIntervalPrices(iv, m.pricing!))
}

/** 官方阶梯(后端按目录规则合成,不受分组开关影响)。 */
function officialIntervals(m: PlazaModel): UserPricingInterval[] {
  return sortByContext(m.official_pricing?.intervals ?? [])
}

/** 任一档带缓存价才按档渲染缓存列;否则沿用平价的写入/读取两行。 */
function hasTierCachePricing(intervals: UserPricingInterval[]): boolean {
  return intervals.some((iv) =>
    iv.cache_write_price != null || iv.cache_write_1h_price != null || iv.cache_write_12h_price != null || iv.cache_read_price != null ||
    iv.cache_write_multiplier != null || iv.cache_read_multiplier != null
  )
}

interface PlazaModelRow {
  key: string
  model: PlazaModel
  toolSpec: ReturnType<typeof getDeepSeekToolSpec>
  billingMode: BillingMode
  billingModeLabel: string
  hasModelMetadata: boolean
  capabilityChips: CapabilityChip[]
  timeGroups: TimeGroup[]
  paidCurrency: 'CNY' | 'USD'
  officialCurrency: 'CNY' | 'USD'
  hasCachePricing: boolean
  hasOfficialCache: boolean
  hasMobileOfficialPricing: boolean
  usesIndependentMediaRate: boolean
  requestRate: number
  perUnitSuffix: string
  tierHint: string
  requestIntervals: UserPricingInterval[]
  paidIntervals: UserPricingInterval[]
  officialIntervals: UserPricingInterval[]
  hasPaidTierCache: boolean
  hasOfficialTierCache: boolean
  tierExtendedFlags: boolean[]
  hasAnyExtendedTierCache: boolean
}

const sortedRows = computed<PlazaModelRow[]>(() =>
  sortedModels.value.map((model) => {
    const spec = getDeepSeekToolSpec(model.name)
    const mode = billingMode(model)
    const paidIvs = tokenIntervals(model)
    const offIvs = officialIntervals(model)
    const hasPaidTier = hasTierCachePricing(paidIvs)
    const hasOfficialTier = hasTierCachePricing(offIvs)
    const tierCount = Math.max(paidIvs.length, offIvs.length)
    const tierExtendedFlags: boolean[] = []
    for (let i = 0; i < tierCount; i++) {
      tierExtendedFlags.push(
        (hasPaidTier && intervalHasExtendedCache(paidIvs[i])) ||
          (hasOfficialTier && intervalHasExtendedCache(offIvs[i]))
      )
    }
    return {
      key: modelRowKey(model),
      model,
      toolSpec: spec,
      billingMode: mode,
      billingModeLabel: billingModeLabel(model),
      hasModelMetadata: hasModelMetadata(model),
      capabilityChips: capabilityChips(model),
      timeGroups: timeGroups(model),
      paidCurrency: paidCurrency(model),
      officialCurrency: officialCurrency(model),
      hasCachePricing: hasCachePricing(model),
      hasOfficialCache: Boolean(model.official_pricing && hasOfficialCache(model.official_pricing)),
      hasMobileOfficialPricing: hasMobileOfficialPricing(model),
      usesIndependentMediaRate: usesIndependentMediaRate(model),
      requestRate: requestRate(model),
      perUnitSuffix: perUnitSuffix(model),
      tierHint: tierHint(model),
      requestIntervals: requestIntervals(model),
      paidIntervals: paidIvs,
      officialIntervals: offIvs,
      hasPaidTierCache: hasPaidTier,
      hasOfficialTierCache: hasOfficialTier,
      tierExtendedFlags,
      hasAnyExtendedTierCache: tierExtendedFlags.some(Boolean)
    }
  })
)

function hasIntervalCache(iv: UserPricingInterval): boolean {
  return (
    iv.cache_write_price != null ||
    iv.cache_write_1h_price != null ||
    iv.cache_write_12h_price != null ||
    iv.cache_read_price != null
  )
}

function intervalHasExtendedCache(iv: UserPricingInterval | undefined): boolean {
  return Boolean(iv && (iv.cache_write_1h_price != null || iv.cache_write_12h_price != null))
}

function tierRowClass(row: PlazaModelRow, idx: number, baseClass: string): string {
  const classes = [baseClass]
  const hasDivider = idx > 0 && row.hasAnyExtendedTierCache
  if (row.tierExtendedFlags[idx]) {
    classes.push(hasDivider ? 'min-h-[45px]' : 'min-h-[38px]')
  }
  if (idx > 0) {
    classes.push(
      hasDivider
        ? 'mt-1.5 border-t border-black/[0.06] pt-1.5 dark:border-white/[0.08]'
        : 'mt-0.5'
    )
  }
  return classes.join(' ')
}

/** 档位说明:整单按档计价,或(平台旧规则)仅超出部分按档计价。 */
function tierHint(m: PlazaModel): string {
  return m.long_context_basis === 'marginal'
    ? t('modelPlaza.table.tierHintMarginal')
    : t('modelPlaza.table.tierHint')
}


/** 按次/按图模式的阶梯定价(仅保留配了按次价的档位)。 */
function requestIntervals(m: PlazaModel): UserPricingInterval[] {
  return (m.pricing?.intervals ?? []).filter((iv) => iv.per_request_price != null)
}

/**
 * 档位标签:优先后端/管理员给出的 tier_label,否则按区间生成统一形态——
 * 有上限为「≤上限」,末档为「>下限」;档位升序排列,相邻的 ≤100K / ≤200K 即表示 (100K,200K]。
 */
function tierLabel(iv: UserPricingInterval): string {
  if (iv.tier_label) return iv.tier_label
  const { min_tokens: min, max_tokens: max } = iv
  return max == null ? `>${formatTokenCount(min)}` : `≤${formatTokenCount(max)}`
}

function formatTokenCount(n: number): string {
  if (n >= 1_000_000) return `${trimZero(n / 1_000_000)}M`
  if (n >= 1_000) return `${trimZero(n / 1_000)}K`
  return String(n)
}

function trimZero(n: number): string {
  return String(Math.round(n * 100) / 100)
}
</script>

<style scoped>
/* 实付分区配色统一从 --plaza-accent(平台主色)派生,新增平台无需扩展样式 */
.plaza-pricing-table {
  --pz-title: color-mix(in srgb, var(--plaza-accent) 88%, black);
  --pz-bg: color-mix(in srgb, var(--plaza-accent) 7%, transparent);
  --pz-bg-hover: color-mix(in srgb, var(--plaza-accent) 13%, transparent);
}

.pz-bg,
.pz-cell {
  background-color: var(--pz-bg);
}

.pz-cell {
  transition: background-color 140ms var(--motion-out, cubic-bezier(0.23, 1, 0.32, 1));
}

@media (hover: hover) and (pointer: fine) {
  tbody tr:hover .pz-cell {
    background-color: var(--pz-bg-hover);
  }
}

.pz-title {
  /* color-mix 不可用的老浏览器回退为平台原色 */
  color: var(--plaza-accent);
  color: var(--pz-title);
  border-color: color-mix(in srgb, var(--pz-title) 30%, transparent);
}

.pz-unit {
  color: color-mix(in srgb, var(--pz-title) 82%, transparent);
}

.plaza-meta-toggle {
  position: relative;
  padding: 0;
  border: 0;
  background: none;
  color: var(--signal-muted, #63636c);
  font-size: 11px;
  text-decoration: underline;
  cursor: pointer;
}

@media (pointer: coarse), (max-width: 767px) {
  .plaza-meta-toggle::before {
    content: '';
    position: absolute;
    inset: -12px -8px;
  }
}

@media (hover: hover) and (pointer: fine) {
  .plaza-meta-toggle:hover {
    color: var(--signal-text, #1c1c1e);
  }
}

.plaza-model-description {
  margin-top: 6px;
  max-width: 42ch;
  color: var(--signal-muted, #63636c);
  font-size: 11px;
  line-height: 1.5;
  white-space: normal;
}
</style>

<style>
html.dark .plaza-pricing-table {
  --pz-title: color-mix(in srgb, var(--plaza-accent) 72%, white);
  --pz-bg: color-mix(in srgb, var(--plaza-accent) 8%, transparent);
  --pz-bg-hover: color-mix(in srgb, var(--plaza-accent) 14%, transparent);
}
</style>
