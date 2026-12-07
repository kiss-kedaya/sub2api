/**
 * Type definitions for Vue Router meta fields
 * Extends the RouteMeta interface with custom properties
 */

import 'vue-router'

declare module 'vue-router' {
  interface RouteMeta {
    /**
     * Whether this route requires authentication
     * @default true
     */
    requiresAuth?: boolean

    /**
     * Whether this route requires admin role
     * @default false
     */
    requiresAdmin?: boolean

    /**
     * Page title for this route
     */
    title?: string

    /**
     * Optional breadcrumb items for navigation
     */
    breadcrumbs?: Array<{
      label: string
      to?: string
    }>

    /**
     * Icon name for this route (for sidebar navigation)
     */
    icon?: string

    /**
     * Whether to hide this route from navigation menu
     * @default false
     */
    hideInMenu?: boolean

    /**
     * Whether this route requires internal payment system to be enabled
     * @default false
     */
    requiresPayment?: boolean

    /**
     * Whether this route requires the invoice feature (public `invoice_enabled`) to be on.
     * @default false
     */
    requiresInvoice?: boolean

    /**
     * 是否要求风控中心功能开关已启用
     * @default false
     */
    requiresRiskControl?: boolean

    /**
     * Whether this route requires the crypto deposit channel to be enabled
     * @default false
     */
    requiresCrypto?: boolean

    /**
     * Whether this route requires the Teams feature to be enabled
     * @default false
     */
    requiresTeams?: boolean

    /**
     * Whether this route requires the Subsite feature to be enabled
     * @default false
     */
    requiresSubsite?: boolean

    /**
     * Whether this route requires the AI Tools feature to be enabled
     * @default false
     */
    requiresAITools?: boolean

    /**
     * Whether this route is restricted to the main site and silently redirected
     * on isolated tenant hosts before loading the view or its locale chunks.
     * @default false
     */
    mainSiteOnly?: boolean

    /**
     * i18n key for the page title
     */
    titleKey?: string

    /**
     * i18n key for the page description
     */
    descriptionKey?: string
  }
}
