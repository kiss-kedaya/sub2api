import type { InjectionKey, Ref } from 'vue'

/**
 * Shared page-level refresh countdown seconds for V3 monitor cards.
 *
 * ChannelStatusV3View provides the ref without reading it in its template,
 * ChannelMonitorRefreshCountdown drives the single 1s interval, and leaf
 * ChannelMonitorCardCountdown instances read it so cards never re-render on tick.
 */
export const CHANNEL_MONITOR_COUNTDOWN_KEY: InjectionKey<Ref<number | null>> = Symbol(
  'channel-monitor-countdown',
)
