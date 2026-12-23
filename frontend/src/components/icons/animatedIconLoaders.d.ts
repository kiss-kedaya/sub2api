import type { Component } from 'vue'

export type AnimatedIconLoader = () => Promise<{ default: Component }>

export declare const ANIMATED_ICON_LOADERS: Readonly<Record<string, AnimatedIconLoader>>
