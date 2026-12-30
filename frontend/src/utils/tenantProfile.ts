import type { CurrentUserTenantProfile, CustomMenuItem, PublicSettings, User } from '@/types'
import { resolveSiteDisplayName } from '@/utils/siteBrand'
import {
  hasUnsafeControlOrBackslash,
  isForbiddenSvgUrl,
  sanitizeHttpsUrl,
  sanitizeSupportContactText,
  sanitizeUrl,
} from '@/utils/url'

type TenantScopedUser = Pick<User, 'tenant_isolated' | 'is_subsite_user' | 'subsite_id' | 'tenant_profile'>

export function isTenantIsolatedUser(user: TenantScopedUser | null | undefined): boolean {
  if (!user) return false
  return Boolean(
    user.tenant_isolated ||
    user.is_subsite_user ||
    (typeof user.subsite_id === 'number' && user.subsite_id > 0),
  )
}

export function isTenantProfileOverlayActive(
  isHostIsolated: boolean,
  user: TenantScopedUser | null | undefined,
): boolean {
  return !isHostIsolated && isTenantIsolatedUser(user)
}

export function getActiveTenantProfile(
  isHostIsolated: boolean,
  user: TenantScopedUser | null | undefined,
): CurrentUserTenantProfile | null {
  if (!isTenantProfileOverlayActive(isHostIsolated, user)) {
    return null
  }
  return user?.tenant_profile ?? null
}

/**
 * Sanitize a tenant profile logo URL for rendering on the main host.
 * Unlike host-level public settings (which map raster data URLs to `/site-logo`),
 * an overlaid tenant profile on the main host must keep safe raster `data:image/*`
 * URLs inline so it never loads the main host's `/site-logo` asset.
 */
export function normalizeTenantProfileLogo(value: string | null | undefined): string {
  const trimmed = value?.trim() || ''
  if (!trimmed || hasUnsafeControlOrBackslash(trimmed) || isForbiddenSvgUrl(trimmed)) {
    return ''
  }
  if (/^data:image\//i.test(trimmed)) {
    return sanitizeUrl(trimmed, { allowRelative: false, allowDataUrl: true, forbidSvg: true })
  }
  return sanitizeUrl(trimmed, { allowRelative: true, allowDataUrl: false, forbidSvg: true })
}

export interface EffectiveBrandContext {
  isHostIsolated: boolean
  hostDomain?: string | null
  fallbackSiteName?: string
  fallbackSiteLogo?: string
  fallbackContactInfo?: string
  fallbackDocUrl?: string
  fallbackFooterText?: string
  fallbackContactUrl?: string
  publicSettings?: PublicSettings | null
  user?: TenantScopedUser | null
}

export function resolveEffectiveSiteName(ctx: EffectiveBrandContext): string {
  if (isTenantProfileOverlayActive(ctx.isHostIsolated, ctx.user)) {
    return resolveSiteDisplayName(ctx.user?.tenant_profile?.site_name, {
      isSubsite: true,
    })
  }
  return resolveSiteDisplayName(ctx.publicSettings?.site_name || ctx.fallbackSiteName, {
    isSubsite: ctx.isHostIsolated,
    subsiteDomain: ctx.hostDomain,
  })
}

export function resolveEffectiveSiteSubtitle(ctx: EffectiveBrandContext): string {
  if (isTenantProfileOverlayActive(ctx.isHostIsolated, ctx.user)) {
    return (ctx.user?.tenant_profile?.site_subtitle ?? '').trim()
  }
  return (ctx.publicSettings?.site_subtitle ?? '').trim()
}

export function resolveEffectiveSiteLogo(ctx: EffectiveBrandContext): string {
  if (isTenantProfileOverlayActive(ctx.isHostIsolated, ctx.user)) {
    return normalizeTenantProfileLogo(ctx.user?.tenant_profile?.site_logo)
  }
  return normalizeTenantProfileLogo(ctx.publicSettings?.site_logo || ctx.fallbackSiteLogo)
}

export function resolveEffectiveContactUrl(ctx: EffectiveBrandContext): string {
  if (isTenantProfileOverlayActive(ctx.isHostIsolated, ctx.user)) {
    return sanitizeHttpsUrl(ctx.user?.tenant_profile?.contact_url ?? '')
  }
  const raw =
    ctx.publicSettings?.site_contact_url ??
    ctx.publicSettings?.subsite_contact_url ??
    ctx.fallbackContactUrl ??
    ''
  return sanitizeHttpsUrl(raw)
}

export function resolveEffectiveContactText(ctx: EffectiveBrandContext): string {
  if (isTenantProfileOverlayActive(ctx.isHostIsolated, ctx.user)) {
    return sanitizeSupportContactText(ctx.user?.tenant_profile?.contact_url ?? '')
  }
  const raw =
    ctx.publicSettings?.site_contact_url ??
    ctx.publicSettings?.subsite_contact_url ??
    ctx.fallbackContactUrl ??
    ''
  return sanitizeSupportContactText(raw)
}

export function resolveEffectiveFooterText(ctx: EffectiveBrandContext): string {
  if (isTenantProfileOverlayActive(ctx.isHostIsolated, ctx.user)) {
    return (ctx.user?.tenant_profile?.footer_text ?? '').trim()
  }
  return (
    ctx.publicSettings?.site_footer_text ??
    ctx.publicSettings?.subsite_footer_text ??
    ctx.fallbackFooterText ??
    ''
  ).trim()
}

export function resolveEffectiveDocUrl(ctx: EffectiveBrandContext): string {
  if (ctx.isHostIsolated || isTenantIsolatedUser(ctx.user)) {
    return ''
  }
  return (ctx.publicSettings?.doc_url || ctx.fallbackDocUrl || '').trim()
}

export function resolveEffectiveCustomMenuItems(ctx: EffectiveBrandContext): CustomMenuItem[] {
  if (ctx.isHostIsolated || isTenantIsolatedUser(ctx.user)) {
    return []
  }
  return ctx.publicSettings?.custom_menu_items ?? []
}

export function resolveEffectiveAffiliateEnabled(ctx: EffectiveBrandContext): boolean {
  if (isTenantProfileOverlayActive(ctx.isHostIsolated, ctx.user)) {
    return ctx.user?.tenant_profile?.affiliate_enabled === true
  }
  return ctx.publicSettings?.affiliate_enabled === true
}

export function resolveEffectiveUsageUserRankingEnabled(ctx: EffectiveBrandContext): boolean {
  if (isTenantProfileOverlayActive(ctx.isHostIsolated, ctx.user)) {
    return ctx.user?.tenant_profile?.usage_user_ranking_enabled === true
  }
  return ctx.publicSettings?.usage_user_ranking_enabled === true
}

export function resolveEffectiveInvoiceEnabled(ctx: EffectiveBrandContext): boolean {
  return ctx.publicSettings?.invoice_enabled === true
}

export function resolveEffectivePurchaseSubscriptionEnabled(ctx: EffectiveBrandContext): boolean {
  if (ctx.isHostIsolated || isTenantIsolatedUser(ctx.user)) {
    return false
  }
  return ctx.publicSettings?.purchase_subscription_enabled === true
}

export function resolveEffectiveAvailableChannelsEnabled(ctx: EffectiveBrandContext): boolean {
  if (ctx.isHostIsolated || isTenantIsolatedUser(ctx.user)) {
    return false
  }
  return ctx.publicSettings?.available_channels_enabled === true
}

export function resolveEffectiveTenantActive(ctx: EffectiveBrandContext): boolean {
  if (isTenantProfileOverlayActive(ctx.isHostIsolated, ctx.user)) {
    return ctx.user?.tenant_profile?.tenant_active ?? true
  }
  return true
}

export function resolveEffectiveModelPlazaDescription(ctx: EffectiveBrandContext): string {
  if (isTenantProfileOverlayActive(ctx.isHostIsolated, ctx.user)) {
    return (ctx.user?.tenant_profile?.model_plaza_description ?? '').trim()
  }
  return ''
}

export function resolveEffectiveContactInfo(ctx: EffectiveBrandContext): string {
  if (isTenantProfileOverlayActive(ctx.isHostIsolated, ctx.user)) {
    return resolveEffectiveContactText(ctx)
  }
  return (ctx.publicSettings?.contact_info || ctx.fallbackContactInfo || '').trim()
}

export function resolveEffectiveApiKeyPlatformOrder(ctx: EffectiveBrandContext): string[] {
  if (isTenantProfileOverlayActive(ctx.isHostIsolated, ctx.user)) {
    const profileOrder = ctx.user?.tenant_profile?.api_key_platform_order
    if (Array.isArray(profileOrder) && profileOrder.length > 0) {
      return profileOrder
    }
  }
  return Array.isArray(ctx.publicSettings?.api_key_platform_order)
    ? ctx.publicSettings.api_key_platform_order
    : []
}

export function resolveEffectiveDefaultSmartRoutingEnabled(ctx: EffectiveBrandContext): boolean {
  if (isTenantProfileOverlayActive(ctx.isHostIsolated, ctx.user)) {
    if (typeof ctx.user?.tenant_profile?.default_smart_routing_enabled === 'boolean') {
      return ctx.user.tenant_profile.default_smart_routing_enabled
    }
  }
  return ctx.publicSettings?.default_smart_routing_enabled === true
}
