/**
 * Payment Store
 * Manages tenant-scoped payment configuration and order operations
 */

import { defineStore } from 'pinia'
import { ref } from 'vue'
import { paymentAPI } from '@/api/payment'
import type { PaymentConfig, PaymentOrder, CreateOrderRequest } from '@/types/payment'

export const usePaymentStore = defineStore('payment', () => {
  // ==================== State ====================

  /** Payment configuration from backend (tenant-scoped) */
  const config = ref<PaymentConfig | null>(null)

  const configLoading = ref(false)
  const configLoaded = ref(false)
  let configPromise: Promise<PaymentConfig | null> | null = null
  let configGeneration = 0

  // ==================== Actions ====================

  /** Fetch payment configuration */
  async function fetchConfig(force = false): Promise<PaymentConfig | null> {
    if (configLoaded.value && !force) return config.value
    if (configPromise) return configPromise

    configPromise = loadConfig()
    return configPromise
  }

  async function loadConfig(): Promise<PaymentConfig | null> {
    const gen = configGeneration
    configLoading.value = true
    try {
      const response = await paymentAPI.getConfig()
      if (gen !== configGeneration) return null
      config.value = response.data
      configLoaded.value = true
      return config.value
    } catch (error: unknown) {
      if (gen !== configGeneration) return null
      console.error('[payment] Failed to fetch config:', error)
      return null
    } finally {
      if (gen === configGeneration) {
        configLoading.value = false
        configPromise = null
      }
    }
  }

  /** Create a new order */
  async function createOrder(params: CreateOrderRequest) {
    const response = await paymentAPI.createOrder(params)
    return response.data
  }

  /** Poll order status by ID (read-only, no upstream check) */
  async function pollOrderStatus(orderId: number): Promise<PaymentOrder | null> {
    try {
      const response = await paymentAPI.getOrder(orderId)
      return response.data
    } catch (error: unknown) {
      console.error('[payment] Failed to poll order status:', error)
      return null
    }
  }

  /** Clear cached tenant-scoped payment configuration on session/account change */
  function clear() {
    configGeneration += 1
    config.value = null
    configLoaded.value = false
    configLoading.value = false
    configPromise = null
  }

  return {
    config,
    configLoading,
    configLoaded,
    fetchConfig,
    createOrder,
    pollOrderStatus,
    clear
  }
})
