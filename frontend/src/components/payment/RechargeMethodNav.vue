<template>
  <nav
    v-if="channels.length > 1"
    class="recharge-method-nav rounded-2xl border border-default bg-elevated/45 p-1.5"
    :aria-label="t('billing.rechargeChannels.ariaLabel')"
    data-testid="recharge-method-nav"
  >
    <div :class="gridClass">
      <component
        :is="hasRouter ? RouterLink : 'a'"
        v-for="ch in channels"
        :key="ch.id"
        v-bind="hasRouter ? { to: ch.to } : { href: ch.to }"
        :aria-current="ch.id === active ? 'page' : undefined"
        :data-testid="`recharge-method-tab-${ch.id}`"
        :class="[
          'recharge-method-nav__item group flex min-h-[54px] min-w-0 items-center gap-3 rounded-xl border px-3.5 py-2.5 transition-[color,background-color,border-color,box-shadow] duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary',
          ch.id === active
            ? 'border-primary/45 bg-default text-highlighted shadow-xs ring-1 ring-primary/15'
            : 'border-transparent bg-transparent text-muted hover:border-default/80 hover:bg-default/80 hover:text-highlighted',
        ]"
      >
        <span
          :class="[
            'flex size-9 shrink-0 items-center justify-center rounded-lg transition-colors',
            ch.id === active ? ch.activeIconClass : ch.idleIconClass,
          ]"
          aria-hidden="true"
        >
          <UIcon :name="ch.icon" class="size-[18px]" />
        </span>
        <span class="min-w-0 flex-1">
          <span class="flex items-center gap-1.5">
            <span
              class="truncate text-[13.5px] leading-5"
              :class="ch.id === active ? 'font-semibold text-highlighted' : 'font-medium text-default group-hover:text-highlighted'"
            >
              {{ ch.title }}
            </span>
            <span
              v-if="ch.id === active"
              class="inline-flex shrink-0 items-center rounded-full bg-primary/12 px-1.5 py-0.5 text-[10px] font-semibold leading-none text-primary"
            >
              {{ t('billing.rechargeChannels.activeTag') }}
            </span>
          </span>
          <span class="mt-0.5 block truncate text-[11.5px] leading-4 text-muted">
            {{ ch.desc }}
          </span>
        </span>
        <UIcon
          v-if="ch.id !== active"
          name="i-lucide-chevron-right"
          class="size-4 shrink-0 text-dimmed transition-transform duration-150 group-hover:translate-x-0.5 group-hover:text-toned motion-reduce:transform-none"
          aria-hidden="true"
        />
      </component>
    </div>
  </nav>
</template>

<script setup lang="ts">
import { computed, inject } from 'vue'
import { RouterLink, routerKey } from 'vue-router'
import { useI18n } from 'vue-i18n'

export type RechargeMethodId = 'payment' | 'crypto' | 'redeem'

const props = withDefaults(
  defineProps<{
    active: RechargeMethodId
    paymentEnabled?: boolean
    cryptoEnabled?: boolean
    redeemEnabled?: boolean
  }>(),
  {
    paymentEnabled: true,
    cryptoEnabled: false,
    redeemEnabled: true,
  },
)

const { t } = useI18n()
const hasRouter = Boolean(inject(routerKey, null))

interface ChannelItem {
  id: RechargeMethodId
  to: string
  icon: string
  title: string
  desc: string
  activeIconClass: string
  idleIconClass: string
}

const channels = computed<ChannelItem[]>(() => {
  const list: ChannelItem[] = []
  if (props.paymentEnabled) {
    list.push({
      id: 'payment',
      to: '/purchase',
      icon: 'i-lucide-credit-card',
      title: t('billing.rechargeChannels.onlineTitle'),
      desc: t('billing.rechargeChannels.onlineDesc'),
      activeIconClass: 'bg-primary/14 text-primary',
      idleIconClass: 'bg-primary/10 text-primary/85 group-hover:bg-primary/14 group-hover:text-primary',
    })
  }
  if (props.cryptoEnabled) {
    list.push({
      id: 'crypto',
      to: '/deposit',
      icon: 'i-lucide-wallet',
      title: t('billing.rechargeChannels.usdtTitle'),
      desc: t('billing.rechargeChannels.usdtDesc'),
      activeIconClass: 'bg-emerald-500/15 text-emerald-600 dark:text-emerald-400',
      idleIconClass: 'bg-emerald-500/10 text-emerald-600/85 dark:text-emerald-400/85 group-hover:bg-emerald-500/15 group-hover:text-emerald-600 dark:group-hover:text-emerald-400',
    })
  }
  if (props.redeemEnabled) {
    list.push({
      id: 'redeem',
      to: '/redeem',
      icon: 'i-lucide-gift',
      title: t('billing.rechargeChannels.redeemTitle'),
      desc: t('billing.rechargeChannels.redeemDesc'),
      activeIconClass: 'bg-violet-500/15 text-violet-600 dark:text-violet-400',
      idleIconClass: 'bg-violet-500/10 text-violet-600/85 dark:text-violet-400/85 group-hover:bg-violet-500/15 group-hover:text-violet-600 dark:group-hover:text-violet-400',
    })
  }
  return list
})

const gridClass = computed(() =>
  channels.value.length === 2
    ? 'grid grid-cols-1 gap-1.5 sm:grid-cols-2'
    : 'grid grid-cols-1 gap-1.5 sm:grid-cols-3',
)
</script>
