<template>
  <!-- Custom Home Content: Full Page Mode -->
  <div v-if="hasHomeContent" class="min-h-dvh">
    <!-- iframe mode -->
    <iframe
      v-if="isHomeContentUrl && safeHomeUrl"
      :src="safeHomeUrl"
      sandbox="allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads allow-modals"
      referrerpolicy="no-referrer"
      class="h-dvh w-full border-0"
      allowfullscreen
    ></iframe>
    <!-- HTML mode - SECURITY: homeContent is admin-only setting, XSS risk is acceptable -->
    <div v-else v-html="safeHomeContent"></div>
  </div>

  <!-- Compact Home Page -->
  <div
    v-else-if="compactHomeEnabled"
    data-testid="compact-home"
    class="flex min-h-svh flex-col bg-(--app-page-bg) text-default"
  >
    <header class="border-b border-default px-4 py-3.5 sm:px-6 sm:py-4">
      <nav class="mx-auto flex max-w-5xl items-center justify-between gap-2.5 sm:gap-4">
        <div class="flex min-w-0 flex-1 items-center gap-2 sm:gap-2.5">
          <img
            :src="siteLogo || '/logo.svg'"
            alt="Logo"
            class="h-8 w-8 shrink-0 rounded-lg object-contain"
          />
          <SidebarBrandWordmark :name="siteName" variant="header" />
        </div>
        <div class="flex shrink-0 items-center justify-end gap-1 sm:gap-2">
          <LocaleSwitcher />
          <router-link
            v-if="docUrl && !docsLink.external"
            :to="docsLink.to"
            class="hidden min-h-10 min-w-10 shrink-0 items-center justify-center rounded-full text-muted transition-colors hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:flex"
            :title="t('home.viewDocs')"
            :aria-label="t('home.viewDocs')"
          >
            <Icon name="book" size="md" />
          </router-link>
          <a
            v-else-if="docUrl"
            :href="docUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="hidden min-h-10 min-w-10 shrink-0 items-center justify-center rounded-full text-muted transition-colors hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:flex"
            :title="t('home.viewDocs')"
            :aria-label="t('home.viewDocs')"
          >
            <Icon name="book" size="md" />
          </a>
          <router-link
            to="/docs?page=agent-setup"
            data-testid="compact-home-agent-setup"
            class="hidden min-h-10 shrink-0 items-center gap-1.5 rounded-lg px-2.5 text-sm font-medium text-muted transition-colors hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:flex"
            :title="t('home.agentSetup.navLabel')"
          >
            <Icon name="terminal" size="md" />
            <span class="hidden md:inline">{{ t('home.agentSetup.navLabel') }}</span>
          </router-link>
          <router-link
            v-if="showModelPlazaEntry"
            to="/model-plaza"
            class="hidden min-h-10 shrink-0 items-center gap-1.5 rounded-lg px-2.5 text-sm font-medium text-muted transition-colors hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:flex"
            :title="t('nav.modelPlaza')"
          >
            <Icon name="grid" size="md" />
            <span class="hidden md:inline">{{ t('nav.modelPlaza') }}</span>
          </router-link>
          <button
            type="button"
            class="flex min-h-11 min-w-11 shrink-0 items-center justify-center rounded-lg text-muted transition-colors hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:min-h-10 sm:min-w-10"
            :title="isDark ? t('home.switchToLight') : t('home.switchToDark')"
            :aria-label="isDark ? t('home.switchToLight') : t('home.switchToDark')"
            @click="toggleTheme"
          >
            <Icon v-if="isDark" name="sun" size="md" />
            <Icon v-else name="moon" size="md" />
          </button>
          <router-link
            :to="isAuthenticated ? dashboardPath : '/login'"
            class="inline-flex min-h-11 shrink-0 items-center justify-center rounded-lg bg-inverted px-3.5 py-2 text-sm font-medium text-inverted transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:min-h-10 sm:px-4"
          >
            {{ isAuthenticated ? t('home.dashboard') : t('home.login') }}
          </router-link>
        </div>
      </nav>
    </header>

    <main class="flex min-w-0 flex-1 items-center justify-center px-4 py-16 sm:px-6">
      <div class="min-w-0 max-w-2xl text-center">
        <img
          :src="siteLogo || '/logo.svg'"
          alt="Logo"
          class="mx-auto mb-5 h-16 w-16 rounded-2xl object-contain sm:h-20 sm:w-20"
        />
        <h1 class="mx-auto max-w-full text-highlighted">
          <SidebarBrandWordmark :name="siteName" variant="hero" />
        </h1>
        <p class="mt-5 whitespace-pre-wrap wrap-anywhere text-[17px] leading-relaxed text-muted">{{ siteSubtitle }}</p>
        <div class="mt-9 flex flex-wrap items-center justify-center gap-3.5">
          <router-link
            :to="isAuthenticated ? dashboardPath : '/login'"
            class="inline-flex min-h-12 items-center justify-center rounded-full bg-primary px-7 py-3 text-[15px] font-medium text-inverted transition-[opacity,transform] hover:opacity-90 active:scale-[0.97] motion-reduce:active:scale-100 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
          >
            {{ isAuthenticated ? t('home.goToDashboard') : t('home.login') }}
          </router-link>
          <router-link
            to="/docs?page=agent-setup"
            data-testid="compact-home-agent-setup-cta"
            class="inline-flex min-h-12 items-center justify-center gap-2 rounded-full border border-default bg-default px-6 py-3 text-[15px] font-medium text-default transition-[background-color,transform] hover:bg-elevated active:scale-[0.97] motion-reduce:active:scale-100 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
          >
            <Icon name="terminal" size="sm" />
            <span>{{ t('home.agentSetup.navLabel') }}</span>
          </router-link>
        </div>
        <!-- Mobile entry points for links moved out of the compact header below sm -->
        <div
          v-if="docUrl || showModelPlazaEntry"
          class="mt-5 flex flex-wrap items-center justify-center gap-2 sm:hidden"
          data-testid="compact-home-mobile-links"
        >
          <router-link
            v-if="docUrl && !docsLink.external"
            :to="docsLink.to"
            data-testid="compact-home-mobile-docs"
            class="inline-flex min-h-11 items-center justify-center gap-1.5 rounded-full border border-default bg-default px-4 text-sm font-medium text-muted transition-colors hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
          >
            <Icon name="book" size="sm" />
            <span>{{ t('home.viewDocs') }}</span>
          </router-link>
          <a
            v-else-if="docUrl"
            :href="docUrl"
            target="_blank"
            rel="noopener noreferrer"
            data-testid="compact-home-mobile-docs"
            class="inline-flex min-h-11 items-center justify-center gap-1.5 rounded-full border border-default bg-default px-4 text-sm font-medium text-muted transition-colors hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
          >
            <Icon name="book" size="sm" />
            <span>{{ t('home.viewDocs') }}</span>
          </a>
          <router-link
            v-if="showModelPlazaEntry"
            to="/model-plaza"
            data-testid="compact-home-mobile-model-plaza"
            class="inline-flex min-h-11 items-center justify-center gap-1.5 rounded-full border border-default bg-default px-4 text-sm font-medium text-muted transition-colors hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
          >
            <Icon name="grid" size="sm" />
            <span>{{ t('nav.modelPlaza') }}</span>
          </router-link>
        </div>
      </div>
    </main>

    <footer class="min-w-0 border-t border-default px-4 py-5 text-center text-sm text-muted wrap-anywhere sm:px-6">
      <p class="mx-auto max-w-3xl text-xs leading-6">{{ t('home.footer.riskStrip') }}</p>
      <p v-if="subsiteFooterText" data-testid="home-subsite-footer" class="mx-auto mt-2 max-w-3xl text-xs leading-6 wrap-anywhere">
        {{ subsiteFooterText }}
      </p>
      <p v-if="subsiteContactUrl" class="mt-2 text-xs">
        <a
          :href="subsiteContactUrl"
          target="_blank"
          rel="noopener noreferrer"
          data-testid="home-subsite-contact"
          class="font-medium text-primary transition-colors hover:text-primary/80"
        >
          {{ t('common.contactSupport') }}
        </a>
      </p>
      <p v-else-if="subsiteContactText" data-testid="home-subsite-contact-text" class="mt-2 text-xs wrap-anywhere">
        {{ t('common.contactSupport') }}: <span class="font-medium text-default select-all">{{ subsiteContactText }}</span>
      </p>
      <p class="mt-3">&copy; {{ currentYear }} {{ siteName }}</p>
      <div class="mt-3">
        <LegalFooterLinks />
      </div>
    </footer>
  </div>

  <!-- Default Home Page -->
  <div
    v-else
    data-testid="default-home"
    class="relative flex min-h-svh flex-col bg-default text-default"
  >
    <!-- Background decoration: a static hairline grid that fades out below the hero. -->
    <div class="home-grid pointer-events-none absolute inset-0 opacity-50 dark:opacity-35" aria-hidden="true"></div>

    <!-- Header -->
    <header
      class="sticky top-0 z-30 border-b px-4 py-3.5 transition-[background-color,border-color] duration-200 sm:px-6"
      :class="headerScrolled
        ? 'border-default bg-default/80 backdrop-blur-md backdrop-saturate-150'
        : 'border-transparent bg-transparent'"
    >
      <nav class="mx-auto flex max-w-6xl items-center justify-between gap-3">
        <router-link
          to="/home"
          class="flex min-w-0 items-center gap-2.5 rounded-lg focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
        >
          <span
            class="flex h-8 w-8 shrink-0 items-center justify-center overflow-hidden rounded-lg border border-default bg-elevated"
          >
            <img :src="siteLogo || '/logo.svg'" alt="" class="h-full w-full object-contain" />
          </span>
          <SidebarBrandWordmark :name="siteName" variant="header" />
        </router-link>

        <div class="flex shrink-0 items-center gap-1 sm:gap-2">
          <LocaleSwitcher />

          <router-link
            v-if="docUrl && !docsLink.external"
            :to="docsLink.to"
            class="hidden h-9 w-9 items-center justify-center rounded-full text-muted transition-colors hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:flex"
            :title="t('home.viewDocs')"
            :aria-label="t('home.viewDocs')"
          >
            <Icon name="book" size="md" />
          </router-link>
          <a
            v-else-if="docUrl"
            :href="docUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="hidden h-9 w-9 items-center justify-center rounded-full text-muted transition-colors hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:flex"
            :title="t('home.viewDocs')"
            :aria-label="t('home.viewDocs')"
          >
            <Icon name="book" size="md" />
          </a>

          <router-link
            data-testid="home-header-agent-setup"
            to="/docs?page=agent-setup"
            class="hidden h-9 items-center gap-1.5 rounded-full px-3 text-sm text-muted transition-colors hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:flex"
            :title="t('home.agentSetup.navLabel')"
          >
            <Icon name="terminal" size="md" />
            <span class="hidden md:inline">{{ t('home.agentSetup.navLabel') }}</span>
          </router-link>

          <router-link
            v-if="showModelPlazaEntry"
            to="/model-plaza"
            class="hidden h-9 items-center gap-1.5 rounded-full px-3 text-sm text-muted transition-colors hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:flex"
            :title="t('nav.modelPlaza')"
          >
            <Icon name="grid" size="md" />
            <span class="hidden md:inline">{{ t('nav.modelPlaza') }}</span>
          </router-link>

          <UButton
            color="neutral"
            variant="ghost"
            size="md"
            square
            :icon="isDark ? 'i-kubai-sun' : 'i-kubai-moon'"
            :title="isDark ? t('home.switchToLight') : t('home.switchToDark')"
            :aria-label="isDark ? t('home.switchToLight') : t('home.switchToDark')"
            class="min-h-11 min-w-11 rounded-full sm:min-h-0 sm:min-w-0"
            @click="toggleTheme"
          />

          <UButton
            data-testid="home-header-cta"
            :to="headerCta.to"
            size="md"
            color="neutral"
            :variant="isAuthenticated ? 'solid' : 'outline'"
            class="ml-0.5 min-h-11 shrink-0 rounded-full px-4 sm:min-h-0"
          >
            {{ headerCta.label }}
          </UButton>
        </div>
      </nav>
    </header>

    <!-- Main Content -->
    <main class="relative z-10 flex-1 px-4 sm:px-6">
      <!-- Hero: editorial headline, crisp pill CTAs, subtle dual-row ecosystem marquee. -->
      <section data-testid="home-hero" class="mx-auto max-w-4xl pt-12 text-center sm:pt-20">
        <h1
          class="home-hero-title text-balance text-4xl font-semibold leading-[1.12] tracking-[-0.035em] text-highlighted sm:text-5xl md:text-[60px]"
        >
          {{ t('home.heroSubtitle') }}
        </h1>
        <p class="mx-auto mt-5 max-w-2xl text-balance text-[16.5px] leading-[1.7] text-muted sm:text-[18.5px]">
          {{ heroDescription }}
        </p>
        <div class="mt-8 flex flex-col items-stretch justify-center gap-3.5 sm:flex-row sm:items-center">
          <UButton
            data-testid="home-hero-cta"
            :to="primaryCta.to"
            size="lg"
            color="primary"
            variant="solid"
            trailing-icon="i-kubai-arrow-right"
            class="min-h-12 justify-center rounded-full px-7 text-[15px] font-medium"
          >
            {{ primaryCta.label }}
          </UButton>
          <UButton
            data-testid="home-hero-docs"
            :to="docsLink.to"
            :target="docsLink.external ? '_blank' : undefined"
            :rel="docsLink.external ? 'noopener noreferrer' : undefined"
            size="lg"
            color="neutral"
            variant="outline"
            class="min-h-12 justify-center rounded-full px-7 text-[15px]"
          >
            {{ t('home.viewDocs') }}
          </UButton>
        </div>

        <!-- Ecosystem Marquee + Direct Import Tool Pills -->
        <div class="mt-10 space-y-4" data-testid="home-ecosystem-strip">
          <div class="home-marquee-mask overflow-hidden" aria-hidden="true">
            <div class="home-marquee-track flex w-max gap-3 py-0.5">
              <div
                v-for="(item, idx) in ecosystemRowOneRepeated"
                :key="`row1-${idx}-${item.name}`"
                class="inline-flex shrink-0 items-center gap-2 rounded-full border border-default bg-elevated/85 px-3.5 py-1.5 text-[13px] font-medium text-toned"
              >
                <AgentBrandIcon :icon-key="item.iconKey" :platform="item.platform" size="sm" />
                <span>{{ item.name }}</span>
              </div>
            </div>
          </div>
          <div class="home-marquee-mask overflow-hidden" aria-hidden="true">
            <div class="home-marquee-track home-marquee-track--reverse flex w-max gap-3 py-0.5">
              <div
                v-for="(item, idx) in ecosystemRowTwoRepeated"
                :key="`row2-${idx}-${item.name}`"
                class="inline-flex shrink-0 items-center gap-2 rounded-full border border-default bg-elevated/85 px-3.5 py-1.5 text-[13px] font-medium text-toned"
              >
                <AgentBrandIcon :icon-key="item.iconKey" :platform="item.platform" size="sm" />
                <span>{{ item.name }}</span>
              </div>
            </div>
          </div>

          <p class="mx-auto max-w-2xl text-[13.5px] leading-6 text-muted">
            {{ t('home.ecosystem.subtitle') }}
          </p>

          <div class="flex flex-wrap items-center justify-center gap-2.5">
            <router-link
              v-if="!hideCcsImport"
              :to="isAuthenticated ? '/connect/cc-switch' : '/docs?page=agent-setup#site-ccswitch-workflow'"
              data-testid="home-direct-import-ccswitch"
              class="inline-flex min-h-9 items-center gap-2 rounded-full border border-default bg-elevated px-3.5 text-[13px] font-medium text-highlighted transition-colors hover:border-accented hover:bg-muted"
            >
              <AgentBrandIcon icon-key="ccswitch" size="sm" />
              <span>CC Switch</span>
            </router-link>
            <router-link
              :to="isAuthenticated ? '/connect/magpie' : '/docs?page=agent-setup'"
              data-testid="home-direct-import-magpie"
              class="inline-flex min-h-9 items-center gap-2 rounded-full border border-default bg-elevated px-3.5 text-[13px] font-medium text-highlighted transition-colors hover:border-accented hover:bg-muted"
            >
              <AgentBrandIcon icon-key="magpie" size="sm" />
              <span>magpie</span>
            </router-link>
            <span class="text-xs text-dimmed">{{ t('home.ecosystem.directImport') }}</span>
          </div>
        </div>
      </section>

      <!-- Key figures + supported platforms + real public pricing preview when available. -->
      <section data-testid="home-status" class="mx-auto mt-12 max-w-6xl sm:mt-16">
        <div v-if="stats.length">
          <h2 id="home-stats-title" class="text-[15px] font-semibold text-highlighted">{{ t('home.stats.title') }}</h2>

          <ul data-testid="home-stats" class="mt-4 flex flex-wrap gap-3.5">
            <UCard
              v-for="stat in stats"
              :key="stat.key"
              as="li"
              :ui="{ root: 'w-[calc(50%-0.4375rem)] min-w-0 rounded-2xl bg-elevated sm:w-52', body: 'px-5 py-5' }"
            >
              <span data-stat-label class="block text-xs font-medium text-toned">{{ stat.label }}</span>
              <span
                data-stat-value
                class="mt-2 block truncate text-2xl font-semibold tabular-nums tracking-tight text-highlighted"
              >
                {{ stat.value }}
              </span>
            </UCard>
          </ul>
        </div>

        <div :class="stats.length ? 'mt-9' : ''">
          <h2 id="home-providers-title" class="text-[13px] font-medium text-muted">{{ t('home.providers.title') }}</h2>
          <ul data-testid="home-provider-list" class="mt-3 flex flex-wrap gap-2.5">
            <li
              v-for="provider in providers"
              :key="provider.key"
              class="inline-flex items-center gap-2 rounded-full border border-default bg-elevated py-2 pl-3 pr-4"
            >
              <PlatformIcon v-if="provider.platform" :platform="provider.platform" size="md" />
              <Icon v-else name="plus" size="sm" class="text-dimmed" />
              <span class="text-[14px] font-medium text-toned">{{ provider.name }}</span>
            </li>
          </ul>
        </div>

        <!-- Hairline-divided borderless live pricing preview (rendered strictly from real plaza API prices) -->
        <div
          v-if="plazaPricingRows.length > 0"
          data-testid="home-pricing-preview"
          class="mt-12 border-t border-default pt-10"
        >
          <div class="flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
            <div class="min-w-0">
              <h2 class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[28px]">
                {{ t('home.pricing.title') }}
              </h2>
              <p class="mt-2 max-w-2xl text-[14.5px] leading-7 text-muted">
                {{ t('home.pricing.subtitle') }}
              </p>
            </div>
            <UButton
              v-if="showModelPlazaEntry"
              to="/model-plaza"
              size="md"
              color="neutral"
              variant="outline"
              trailing-icon="i-kubai-arrow-right"
              class="shrink-0 self-start rounded-full px-5 sm:self-auto"
              data-testid="home-pricing-view-all"
            >
              {{ t('home.pricing.viewAll', { count: plazaTotals.models }) }}
            </UButton>
          </div>

          <div class="mt-6 min-w-0 overflow-x-auto">
            <table class="w-full border-collapse text-left text-[13.5px] sm:text-[14px]">
              <thead>
                <tr class="border-b border-default text-xs font-medium text-muted">
                  <th class="py-3 pr-2 font-medium sm:pr-4">{{ t('home.pricing.model') }}</th>
                  <th class="whitespace-nowrap px-2 py-3 text-right font-medium sm:px-3">{{ t('home.pricing.input') }}</th>
                  <th class="hidden whitespace-nowrap px-2 py-3 text-right font-medium sm:table-cell sm:px-3">{{ t('home.pricing.cacheRead') }}</th>
                  <th class="whitespace-nowrap py-3 pl-2 text-right font-medium sm:pl-3">{{ t('home.pricing.output') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr
                  v-for="row in plazaPricingRows"
                  :key="row.name"
                  class="border-b border-default transition-colors hover:bg-muted/50"
                >
                  <td class="max-w-[10.5rem] py-3.5 pr-2 sm:max-w-none sm:pr-4">
                    <div class="flex min-w-0 items-center gap-2 sm:gap-2.5">
                      <PlatformIcon :platform="row.platform" size="sm" class="shrink-0" />
                      <div class="min-w-0">
                        <div class="truncate font-medium text-highlighted">{{ row.name }}</div>
                        <div class="truncate text-xs text-dimmed">{{ row.platformLabel }}</div>
                      </div>
                    </div>
                  </td>
                  <td class="whitespace-nowrap px-2 py-3.5 text-right font-mono text-[13px] tabular-nums text-highlighted sm:px-3 sm:text-[13.5px]">
                    {{ row.inputPerMillion }}
                  </td>
                  <td class="hidden whitespace-nowrap px-2 py-3.5 text-right font-mono text-[13.5px] tabular-nums text-muted sm:table-cell sm:px-3">
                    {{ row.cacheReadPerMillion }}
                  </td>
                  <td class="whitespace-nowrap py-3.5 pl-2 text-right font-mono text-[13px] tabular-nums text-highlighted sm:pl-3 sm:text-[13.5px]">
                    {{ row.outputPerMillion }}
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <!-- Quick start: three steps, vertical flow with interactive multi-protocol & language code showcase. -->
      <section
        data-testid="home-quickstart"
        class="mx-auto mt-14 max-w-6xl pb-10"
        aria-labelledby="home-quickstart-title"
      >
        <h2 id="home-quickstart-title" class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[28px]">
          {{ t('home.quickStart.title') }}
        </h2>
        <p class="mt-2.5 max-w-2xl text-[15px] leading-7 text-muted">
          {{ t('home.quickStart.description') }}
        </p>

        <ol class="mt-9 border-t border-default">
          <!-- Step 1: create a key -->
          <li class="grid gap-3 border-b border-default py-7 sm:grid-cols-[3.5rem_minmax(0,1fr)] sm:gap-4">
            <span class="font-mono text-sm tabular-nums text-muted" aria-hidden="true">01</span>
            <div class="min-w-0">
              <h3 class="text-[18px] font-semibold text-highlighted">
                {{ t('home.quickStart.createKey.title') }}
              </h3>
              <p class="mt-2 text-[15px] leading-7 text-muted">
                {{ t('home.quickStart.createKey.description') }}
              </p>
              <div class="mt-4">
                <UButton
                  data-testid="home-key-action"
                  :to="keyAction.to"
                  size="md"
                  color="neutral"
                  variant="outline"
                  leading-icon="i-kubai-key-round"
                  class="rounded-full px-5"
                >
                  {{ keyAction.label }}
                </UButton>
              </div>
            </div>
          </li>

          <!-- Step 2: point the SDK at the base URL -->
          <li class="grid gap-3 border-b border-default py-7 sm:grid-cols-[3.5rem_minmax(0,1fr)] sm:gap-4">
            <span class="font-mono text-sm tabular-nums text-muted" aria-hidden="true">02</span>
            <div class="min-w-0">
              <h3 class="text-[18px] font-semibold text-highlighted">
                {{ t('home.quickStart.config.title') }}
              </h3>
              <p class="mt-2 text-[15px] leading-7 text-muted">
                {{ t('home.quickStart.config.description') }}
              </p>
              <div class="mt-4 overflow-hidden rounded-2xl border border-default bg-muted">
                <div class="flex items-center justify-between gap-2 border-b border-default py-1.5 pl-4 pr-2">
                  <span class="truncate font-mono text-xs text-muted">base_url</span>
                  <UButton
                    data-testid="home-copy-base-url"
                    size="xs"
                    color="neutral"
                    variant="ghost"
                    :icon="copiedField === 'baseUrl' ? 'i-kubai-check' : 'i-kubai-copy'"
                    :aria-label="copiedField === 'baseUrl' ? t('common.copied') : t('common.copy')"
                    @click="copyExample('baseUrl', sdkBaseUrl)"
                  >
                    <span aria-live="polite">{{ copiedField === 'baseUrl' ? t('common.copied') : t('common.copy') }}</span>
                  </UButton>
                </div>
                <pre data-testid="home-base-url-example" class="overflow-x-auto px-4 py-3.5 font-mono text-[13.5px] leading-6 text-toned"><code>{{ sdkBaseUrl }}</code></pre>
              </div>
            </div>
          </li>

          <!-- Step 3: interactive multi-protocol & multi-language request showcase -->
          <li class="grid gap-3 border-b border-default py-7 sm:grid-cols-[3.5rem_minmax(0,1fr)] sm:gap-4">
            <span class="font-mono text-sm tabular-nums text-muted" aria-hidden="true">03</span>
            <div class="min-w-0">
              <h3 class="text-[18px] font-semibold text-highlighted">
                {{ t('home.quickStart.request.title') }}
              </h3>
              <p class="mt-2 text-[15px] leading-7 text-muted">
                {{ t('home.quickStart.request.description') }}
              </p>

              <!-- Protocol tabs (OpenAI | Anthropic | Gemini) -->
              <div class="mt-4 flex flex-col items-start gap-2.5 sm:flex-row sm:flex-wrap sm:items-center sm:justify-between sm:gap-3">
                <div
                  role="tablist"
                  :aria-label="t('home.quickStart.request.protocolLabel')"
                  class="flex max-w-full items-center gap-4 overflow-x-auto border-b border-default"
                  data-testid="home-code-protocols"
                >
                  <button
                    v-for="proto in codeProtocols"
                    :key="proto.id"
                    type="button"
                    role="tab"
                    :data-testid="`home-code-proto-${proto.id}`"
                    :aria-selected="activeCodeProtocol === proto.id"
                    class="-mb-px shrink-0 border-b-2 pb-2 text-[13.5px] font-medium transition-colors"
                    :class="activeCodeProtocol === proto.id
                      ? 'border-highlighted text-highlighted'
                      : 'border-transparent text-muted hover:text-highlighted'"
                    @click="activeCodeProtocol = proto.id"
                  >
                    {{ proto.label }}
                  </button>
                </div>

                <!-- Clickable inline endpoint button (interactive base_url copy pattern) -->
                <button
                  v-if="activeProtocolEndpointUrl"
                  type="button"
                  data-testid="home-code-endpoint-copy"
                  :title="t('home.quickStart.request.copyEndpoint')"
                  class="inline-flex w-full max-w-full items-center justify-between gap-1.5 rounded-full border border-default bg-elevated/80 px-3 py-1 font-mono text-xs text-toned transition-colors hover:border-accented hover:text-highlighted sm:w-auto sm:justify-start"
                  @click="copyExample('endpoint', activeProtocolEndpointUrl)"
                >
                  <span class="min-w-0 truncate underline decoration-dotted underline-offset-4">{{ activeProtocolEndpointPath }}</span>
                  <UIcon :name="copiedField === 'endpoint' ? 'i-kubai-check' : 'i-kubai-copy'" class="size-3 shrink-0" aria-hidden="true" />
                </button>
              </div>

              <div class="mt-3 overflow-hidden rounded-2xl border border-default bg-muted">
                <div class="flex flex-wrap items-center justify-between gap-2 border-b border-default py-1.5 pl-3 pr-2">
                  <div
                    role="tablist"
                    :aria-label="t('home.quickStart.request.languageLabel')"
                    class="flex items-center gap-1"
                    data-testid="home-code-languages"
                  >
                    <button
                      v-for="lang in codeLanguages"
                      :key="lang.id"
                      type="button"
                      role="tab"
                      :data-testid="`home-code-lang-${lang.id}`"
                      :aria-selected="activeCodeLang === lang.id"
                      class="rounded-full px-2.5 py-1 font-mono text-xs font-medium transition-colors"
                      :class="activeCodeLang === lang.id
                        ? 'bg-default text-highlighted ring-1 ring-inset ring-default'
                        : 'text-muted hover:text-highlighted'"
                      @click="activeCodeLang = lang.id"
                    >
                      {{ lang.label }}
                    </button>
                  </div>
                  <UButton
                    data-testid="home-copy-request"
                    size="xs"
                    color="neutral"
                    variant="ghost"
                    :icon="copiedField === 'request' ? 'i-kubai-check' : 'i-kubai-copy'"
                    :aria-label="copiedField === 'request' ? t('common.copied') : t('common.copy')"
                    @click="copyExample('request', requestExample)"
                  >
                    <span aria-live="polite">{{ copiedField === 'request' ? t('common.copied') : t('common.copy') }}</span>
                  </UButton>
                </div>
                <pre data-testid="home-request-example" class="overflow-x-auto px-4 py-3.5 font-mono text-[13.5px] leading-6 text-toned"><code>{{ requestExample }}</code></pre>
              </div>
              <div class="mt-4">
                <UButton
                  data-testid="home-docs-link"
                  :to="docsLink.to"
                  :target="docsLink.external ? '_blank' : undefined"
                  :rel="docsLink.external ? 'noopener noreferrer' : undefined"
                  color="neutral"
                  variant="link"
                  size="sm"
                  trailing-icon="i-kubai-arrow-up-right"
                  class="px-0 text-[14px]"
                >
                  {{ t('home.quickStart.request.docs') }}
                </UButton>
              </div>
            </div>
          </li>
        </ol>
      </section>

      <!-- Agent Setup Launcher: airy cards tied to one-click setup tools -->
      <section
        data-testid="home-agent-setup"
        class="mx-auto mt-4 max-w-6xl border-t border-default pb-20 pt-12"
        aria-labelledby="home-agent-setup-title"
      >
        <div class="flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
          <div class="min-w-0">
            <h2 id="home-agent-setup-title" class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[28px]">
              {{ t('home.agentSetup.title') }}
            </h2>
            <p class="mt-2.5 max-w-2xl text-[15px] leading-7 text-muted">
              {{ t('home.agentSetup.description') }}
            </p>
          </div>
          <UButton
            data-testid="home-agent-setup-all"
            to="/docs?page=agent-setup"
            size="md"
            color="neutral"
            variant="outline"
            trailing-icon="i-kubai-arrow-right"
            class="shrink-0 self-start rounded-full px-5 sm:self-auto"
          >
            {{ t('home.agentSetup.viewAll') }}
          </UButton>
        </div>

        <ul class="mt-8 grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
          <li v-for="agent in homeAgentHighlights" :key="agent.id" class="min-w-0">
            <router-link
              :to="{ path: '/docs', query: { page: 'agent-setup', agent: agent.id } }"
              :data-testid="`home-agent-card-${agent.id}`"
              class="home-agent-card group flex h-full flex-col justify-between rounded-2xl border border-default bg-elevated p-6 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
            >
              <div>
                <div class="flex items-center justify-between gap-2.5">
                  <div class="flex min-w-0 items-center gap-3">
                    <span class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-default bg-default">
                      <AgentBrandIcon :icon-key="agent.iconKey" :platform="agent.platform" size="md" />
                    </span>
                    <span class="truncate text-[16px] font-semibold text-highlighted">{{ agent.name }}</span>
                  </div>
                </div>
                <p class="mt-3.5 line-clamp-2 text-[14px] leading-6 text-muted">
                  {{ agent.summary }}
                </p>
              </div>
              <span class="mt-5 inline-flex items-center gap-1.5 text-[14px] font-medium text-highlighted">
                <span>{{ t('home.agentSetup.viewGuide') }}</span>
                <Icon name="arrowRight" size="xs" class="transition-transform group-hover:translate-x-0.5 motion-reduce:transition-none motion-reduce:group-hover:translate-x-0" />
              </span>
            </router-link>
          </li>
        </ul>

        <div class="mt-5 flex flex-col items-start justify-between gap-4 rounded-2xl border border-default bg-elevated px-5 py-4 sm:flex-row sm:items-center">
          <div class="flex min-w-0 items-center gap-3">
            <span class="flex shrink-0 items-center gap-1.5">
              <AgentBrandIcon v-if="!hideCcsImport" icon-key="ccswitch" size="sm" />
              <AgentBrandIcon icon-key="magpie" size="sm" />
            </span>
            <p class="text-[14px] leading-6 text-muted">
              {{ t('home.agentSetup.ccSwitchStrip') }}
            </p>
          </div>
          <div class="flex shrink-0 flex-wrap items-center gap-4">
            <UButton
              v-if="isAuthenticated"
              data-testid="home-agent-setup-magpie"
              to="/connect/magpie"
              size="sm"
              color="neutral"
              variant="link"
              trailing-icon="i-kubai-arrow-right"
              class="shrink-0 px-0 text-[14px]"
            >
              {{ t('home.agentSetup.openMagpieConnect') }}
            </UButton>
            <UButton
              v-if="!hideCcsImport"
              data-testid="home-agent-setup-ccs"
              to="/docs?page=agent-setup#site-ccswitch-workflow"
              size="sm"
              color="neutral"
              variant="link"
              trailing-icon="i-kubai-arrow-right"
              class="shrink-0 px-0 text-[14px]"
            >
              {{ t('home.agentSetup.openCcSwitchGuide') }}
            </UButton>
          </div>
        </div>
      </section>
    </main>

    <!-- Footer -->
    <footer class="relative z-10 border-t border-default px-4 py-8 sm:px-6">
      <div class="mx-auto flex max-w-7xl flex-col items-center gap-4 text-center">
        <p class="max-w-3xl text-xs leading-6 text-muted">
          {{ t('home.footer.riskStrip') }}
        </p>
        <p v-if="subsiteFooterText" data-testid="home-subsite-footer" class="max-w-3xl text-xs leading-6 text-muted wrap-anywhere">
          {{ subsiteFooterText }}
        </p>
        <LegalFooterLinks />
        <p class="text-xs text-muted">
          &copy; {{ currentYear }} {{ siteName }}. {{ t('home.footer.allRightsReserved') }}
        </p>
        <div class="flex flex-wrap items-center justify-center gap-4">
          <a
            v-if="subsiteContactUrl"
            :href="subsiteContactUrl"
            target="_blank"
            rel="noopener noreferrer"
            data-testid="home-subsite-contact"
            class="inline-flex min-h-11 items-center rounded-sm px-1 text-xs text-muted transition-colors hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:min-h-0"
          >
            {{ t('common.contactSupport') }}
          </a>
          <span
            v-else-if="subsiteContactText"
            data-testid="home-subsite-contact-text"
            class="inline-flex min-h-11 items-center px-1 text-xs text-muted wrap-anywhere sm:min-h-0"
          >
            {{ t('common.contactSupport') }}: <span class="ml-1 font-medium text-default select-all">{{ subsiteContactText }}</span>
          </span>
          <router-link
            v-if="docUrl && !docsLink.external"
            :to="docsLink.to"
            class="inline-flex min-h-11 items-center rounded-sm px-1 text-xs text-muted transition-colors hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:min-h-0"
          >
            {{ t('home.docs') }}
          </router-link>
          <a
            v-else-if="docUrl"
            :href="docUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="inline-flex min-h-11 items-center rounded-sm px-1 text-xs text-muted transition-colors hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:min-h-0"
          >
            {{ t('home.docs') }}
          </a>
          <a
            v-if="!isSubsite && githubUrl"
            :href="githubUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="inline-flex min-h-11 items-center rounded-sm px-1 text-xs text-muted transition-colors hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:min-h-0"
          >
            GitHub
          </a>
        </div>
      </div>
    </footer>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAuthStore, useAppStore } from '@/stores'
import { toggleColorMode, useSiteColorMode } from '@/composables/useSiteTheme'
import { useClipboard } from '@/composables/useClipboard'
import LocaleSwitcher from '@/components/common/LocaleSwitcher.vue'
import Icon from '@/components/icons/Icon.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import AgentBrandIcon from '@/components/docs/AgentBrandIcon.vue'
import LegalFooterLinks from '@/components/legal/LegalFooterLinks.vue'
import SidebarBrandWordmark from '@/components/layout/SidebarBrandWordmark.vue'
import { hasUnsafeControlOrBackslash, sanitizeHttpsUrl, sanitizeSupportContactText, sanitizeUrl } from '@/utils/url'
import { sanitizeHtml } from '@/utils/sanitize'
import { INTERNAL_DOCS_URL, resolveDocsUrl } from '@/utils/docsUrl'
import { apiSiteRoot } from '@/utils/apiBaseUrl'
import { resolveEffectiveApiBaseUrl, resolveSiteDisplayName } from '@/utils/siteBrand'
import { FeatureFlags, isFeatureFlagEnabled } from '@/utils/featureFlags'
import { formatCurrency, formatNumber } from '@/utils/format'
import { getModelPlaza, type ModelPlazaResponse } from '@/api/modelPlaza'
import { getHomeAgentHighlights } from '@/data/homeAgentHighlights'
import type { GroupPlatform } from '@/types'

const i18nContext = useI18n()
const t = i18nContext.t
const activeLocale = computed(() => i18nContext.locale?.value || 'zh')

const authStore = useAuthStore()
const appStore = useAppStore()

// Site settings - directly from appStore (already initialized from injected config)
const isHostSubsite = computed(() => appStore.isSubsite)
const isSubsite = computed(() => isHostSubsite.value || authStore.isSubsiteUser)
const siteName = computed(() => {
  if (!isHostSubsite.value && authStore.isSubsiteUser) {
    return resolveSiteDisplayName(
      authStore.user?.tenant_profile?.site_name || appStore.effectiveSiteName || '',
      { isSubsite: true },
    )
  }
  return resolveSiteDisplayName(
    appStore.effectiveSiteName || appStore.cachedPublicSettings?.site_name || appStore.siteName,
    {
      isSubsite: isHostSubsite.value,
      subsiteDomain: appStore.subsiteDomain,
    },
  )
})
const siteLogo = computed(() => {
  const rawLogo =
    !isHostSubsite.value && authStore.isSubsiteUser
      ? (authStore.user?.tenant_profile?.site_logo ?? appStore.effectiveSiteLogo ?? '')
      : (appStore.effectiveSiteLogo ?? appStore.cachedPublicSettings?.site_logo ?? appStore.siteLogo ?? '')
  return sanitizeUrl(rawLogo, { allowRelative: true, allowDataUrl: true, forbidSvg: true })
})
const siteSubtitle = computed(() => {
  const subtitle =
    !isHostSubsite.value && authStore.isSubsiteUser
      ? (authStore.user?.tenant_profile?.site_subtitle ?? appStore.effectiveSiteSubtitle ?? '')
      : (appStore.effectiveSiteSubtitle ?? appStore.cachedPublicSettings?.site_subtitle ?? '')
  return subtitle || t('auth.defaultSubtitle')
})
const docUrl = computed(() =>
  isSubsite.value
    ? INTERNAL_DOCS_URL
    : resolveDocsUrl(appStore.effectiveDocUrl || appStore.cachedPublicSettings?.doc_url || appStore.docUrl),
)
const subsiteFooterText = computed(() => {
  if (!isHostSubsite.value && authStore.isSubsiteUser) {
    return (authStore.user?.tenant_profile?.footer_text ?? appStore.effectiveFooterText ?? '').trim()
  }
  return (appStore.effectiveFooterText ?? appStore.subsiteFooterText ?? '').trim()
})
const subsiteContactUrl = computed(() => {
  if (!isHostSubsite.value && authStore.isSubsiteUser) {
    return sanitizeHttpsUrl(authStore.user?.tenant_profile?.contact_url ?? appStore.effectiveContactUrl ?? '')
  }
  return sanitizeHttpsUrl(appStore.effectiveContactUrl ?? appStore.subsiteContactUrl ?? '')
})
const subsiteContactText = computed(() => {
  if (subsiteContactUrl.value) return ''
  if (!isHostSubsite.value && authStore.isSubsiteUser) {
    return sanitizeSupportContactText(authStore.user?.tenant_profile?.contact_url ?? appStore.effectiveContactText ?? '')
  }
  return sanitizeSupportContactText(appStore.effectiveContactText ?? appStore.subsiteContactUrl ?? '')
})
const homeContent = computed(() => (isSubsite.value ? '' : appStore.cachedPublicSettings?.home_content || ''))
const hasHomeContent = computed(() => homeContent.value.trim().length > 0)
const compactHomeEnabled = computed(() => appStore.cachedPublicSettings?.compact_home_enabled === true)
const hideCcsImport = computed(() => appStore.cachedPublicSettings?.hide_ccs_import_button === true)
const modelPlazaEnabled = computed(() => isFeatureFlagEnabled(FeatureFlags.modelPlaza))

// Check if homeContent is a URL (for iframe display)
const safeHomeContent = computed(() => sanitizeHtml(homeContent.value))
const safeHomeUrl = computed(() => sanitizeUrl(homeContent.value.trim(), { allowRelative: false, allowDataUrl: false }))

const isHomeContentUrl = computed(() => {
  const content = homeContent.value.trim()
  return /^https?:\/\//i.test(content) && Boolean(safeHomeUrl.value)
})

// Theme
const isDark = ref(typeof document !== 'undefined' && document.documentElement.classList.contains('dark'))

// GitHub URL (loaded lazily on main site only after public settings confirm !isSubsite)
const githubUrl = ref('')
watch(
  () => appStore.publicSettingsLoaded && !isSubsite.value,
  (showMainSiteGithub) => {
    if (!showMainSiteGithub) {
      githubUrl.value = ''
      return
    }
    if (githubUrl.value) return
    void import('@/constants/project').then(({ PROJECT_GITHUB_URL }) => {
      if (appStore.publicSettingsLoaded && !isSubsite.value) {
        githubUrl.value = PROJECT_GITHUB_URL
      }
    })
  },
  { immediate: true },
)

// Auth state
const isAuthenticated = computed(() => authStore.isAuthenticated)
const modelPlazaRequiresAuth = computed(
  () => appStore.cachedPublicSettings?.model_plaza_require_auth === true,
)
const showModelPlazaEntry = computed(
  () => modelPlazaEnabled.value && (isAuthenticated.value || !modelPlazaRequiresAuth.value),
)
const isAdmin = computed(() => authStore.isAdmin)
const dashboardPath = computed(() => isAdmin.value ? '/admin/dashboard' : '/dashboard')
const registrationEnabled = computed(() => appStore.cachedPublicSettings?.registration_enabled === true)

// Current year for footer
const currentYear = computed(() => new Date().getFullYear())

// Hero copy: the product promise is the heading, and the admin-configured subtitle carries the
// detail. When the subtitle repeats the promise verbatim (a copy/paste in site settings), fall
// back to the generic one-liner instead of printing the same sentence twice.
const heroDescription = computed(() => {
  const subtitle = siteSubtitle.value.trim()
  if (subtitle && subtitle !== t('home.heroSubtitle')) return subtitle
  return t('home.heroDescription')
})

// One primary action per state: visitors start an account, signed-in users return to the console.
const primaryCta = computed(() => {
  if (isAuthenticated.value) return { to: dashboardPath.value, label: t('home.goToDashboard') }
  return registrationEnabled.value
    ? { to: '/register', label: t('home.getStarted') }
    : { to: '/login', label: t('home.login') }
})
const headerCta = computed(() => isAuthenticated.value
  ? { to: dashboardPath.value, label: t('home.goToDashboard') }
  : { to: '/login', label: t('home.login') })
const keyAction = computed(() => isAuthenticated.value
  ? { to: '/keys', label: t('home.quickStart.createKey.openKeys') }
  : primaryCta.value)
// Docs target: resolveDocsUrl already falls back to the built-in docs page.
const docsLink = computed(() => {
  const to = docUrl.value
  return { to, external: /^https?:\/\//i.test(to) }
})

// API examples follow this site: the admin-configured endpoint when set, otherwise the current origin.
// The configured address is usually written with its /v1 suffix (OpenAI SDK style), so it is reduced to the
// site root first and /v1 is appended exactly once below; building from it as-is produced .../v1/v1/chat/completions.
const UNSAFE_ENDPOINT_CHARS_RE = /[\s"'`<>\\$();|&{}!]/

function normalizeEndpointBase(raw: string | null | undefined): string {
  const candidate = (raw ?? '').trim()
  if (!candidate || hasUnsafeControlOrBackslash(candidate) || UNSAFE_ENDPOINT_CHARS_RE.test(candidate)) {
    return ''
  }
  try {
    const parsed = new URL(candidate)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
      return ''
    }
    parsed.username = ''
    parsed.password = ''
    parsed.search = ''
    parsed.hash = ''
    const pathname = parsed.pathname === '/' ? '' : parsed.pathname
    const normalized = apiSiteRoot(`${parsed.origin}${pathname}`)
    if (!normalized || hasUnsafeControlOrBackslash(normalized) || UNSAFE_ENDPOINT_CHARS_RE.test(normalized)) {
      return ''
    }
    return normalized
  } catch {
    return ''
  }
}

function browserEndpointOrigin(): string {
  if (typeof window === 'undefined' || !window.location?.origin) return ''
  return normalizeEndpointBase(window.location.origin)
}

const endpointBase = computed(() => {
  const effective = resolveEffectiveApiBaseUrl(
    appStore.apiBaseUrl || appStore.cachedPublicSettings?.api_base_url,
    {
      isHostSubsite: isHostSubsite.value,
      subsiteDomain: appStore.subsiteDomain,
    },
  )
  return normalizeEndpointBase(effective) || browserEndpointOrigin()
})
const sdkBaseUrl = computed(() => (endpointBase.value ? `${endpointBase.value}/v1` : ''))
const homeAgentHighlights = computed(() => getHomeAgentHighlights(activeLocale.value, endpointBase.value || 'http://localhost'))

// Model plaza doubles as the public source for model/platform counts. It is only fetched when
// the feature is on and anonymous visitors are allowed to read it; any failure simply hides the
// figures instead of inventing them.
const plaza = ref<ModelPlazaResponse | null>(null)
let plazaRequested = false

async function loadPlazaStats() {
  if (plazaRequested || !modelPlazaEnabled.value) return
  if (!isAuthenticated.value && modelPlazaRequiresAuth.value) return
  plazaRequested = true
  try {
    plaza.value = await getModelPlaza()
  } catch {
    plaza.value = null
  }
}

const plazaTotals = computed(() => {
  const models = new Set<string>()
  const platforms = new Set<string>()
  const groups = plaza.value?.groups ?? []
  for (const group of groups) {
    if (group.platform) platforms.add(group.platform)
    for (const model of group.models ?? []) {
      if (model.name) models.add(model.name)
    }
  }
  return { models: models.size, platforms: platforms.size, groups: groups.length }
})

const exampleModelId = computed(() => {
  for (const group of plaza.value?.groups ?? []) {
    const model = group.models?.[0]?.name
    if (model) return model
  }
  return 'YOUR_MODEL_ID'
})

interface HomeStat {
  key: 'models' | 'platforms' | 'groups' | 'balance'
  label: string
  value: string
}

/** Only figures backed by a real API response; an unavailable source contributes no card. */
const stats = computed<HomeStat[]>(() => {
  const items: HomeStat[] = []
  if (plaza.value) {
    items.push(
      { key: 'models', label: t('home.stats.models'), value: formatNumber(plazaTotals.value.models) },
      { key: 'platforms', label: t('home.stats.platforms'), value: formatNumber(plazaTotals.value.platforms) },
    )
    if (isAuthenticated.value) {
      items.push({ key: 'groups', label: t('home.stats.groups'), value: formatNumber(plazaTotals.value.groups) })
    }
  }
  const balance = authStore.user?.balance
  if (isAuthenticated.value && typeof balance === 'number') {
    items.push({ key: 'balance', label: t('home.stats.balance'), value: formatCurrency(balance) })
  }
  return items
})

const providers = computed<Array<{ key: string; platform: GroupPlatform | null; name: string }>>(() => [
  { key: 'claude', platform: 'anthropic', name: t('home.providers.claude') },
  { key: 'gpt', platform: 'openai', name: 'GPT' },
  { key: 'gemini', platform: 'gemini', name: t('home.providers.gemini') },
  { key: 'deepseek', platform: 'deepseek', name: t('home.providers.deepseek') },
  { key: 'jev', platform: 'typesafe', name: t('home.providers.jev') },
  { key: 'grok', platform: 'grok', name: t('home.providers.grok') },
  { key: 'antigravity', platform: 'antigravity', name: t('home.providers.antigravity') },
  { key: 'more', platform: null, name: t('home.providers.more') },
])

interface EcosystemPill {
  name: string
  iconKey: string
  platform?: GroupPlatform
}

const ecosystemRowOne: EcosystemPill[] = [
  { name: 'Claude Code', iconKey: 'anthropic', platform: 'anthropic' },
  { name: 'Codex', iconKey: 'openai', platform: 'openai' },
  { name: 'DeepSeek Harness', iconKey: 'deepseek-harness' },
  { name: 'pi', iconKey: 'pi' },
  { name: 'Gemini CLI', iconKey: 'gemini', platform: 'gemini' },
  { name: 'OpenCode', iconKey: 'opencode' },
  { name: 'Claude Desktop', iconKey: 'anthropic', platform: 'anthropic' },
]

const ecosystemRowTwo: EcosystemPill[] = [
  { name: 'Cursor', iconKey: 'cursor' },
  { name: 'VS Code', iconKey: 'vscode' },
  { name: 'OpenClaw', iconKey: 'openclaw' },
  { name: 'Chatbox', iconKey: 'chatbox' },
  { name: 'Kelivo', iconKey: 'kelivo' },
  { name: 'RikkaHub', iconKey: 'rikkahub' },
  { name: 'Cherry Studio', iconKey: 'cherry-studio' },
]

const ecosystemRowOneRepeated = [...ecosystemRowOne, ...ecosystemRowOne]
const ecosystemRowTwoRepeated = [...ecosystemRowTwo, ...ecosystemRowTwo]

interface HomePricingRow {
  name: string
  platform: GroupPlatform
  platformLabel: string
  inputRaw: number
  inputPerMillion: string
  cacheReadPerMillion: string
  outputPerMillion: string
}

function formatMillionPrice(
  perToken: number | null | undefined,
  multiplier: number,
  currency?: 'USD' | 'CNY',
): string {
  if (perToken == null || !Number.isFinite(perToken) || perToken < 0) return '—'
  const sym = currency === 'CNY' ? '¥' : '$'
  const perMillion = perToken * 1_000_000 * multiplier
  if (perMillion === 0) return `${sym}0.00`
  if (perMillion >= 0.1) return `${sym}${perMillion.toFixed(2)}`
  if (perMillion >= 0.01) return `${sym}${perMillion.toFixed(3).replace(/0$/, '')}`
  return `${sym}${perMillion.toFixed(4).replace(/0+$/, '').replace(/\.$/, '.00')}`
}

function resolvePlatformLabel(platform: string): string {
  switch (platform) {
    case 'anthropic':
      return 'Anthropic'
    case 'openai':
      return 'OpenAI'
    case 'gemini':
      return 'Gemini'
    case 'deepseek':
      return 'DeepSeek'
    case 'typesafe':
      return 'Jev'
    case 'grok':
      return 'xAI'
    case 'antigravity':
      return 'Antigravity'
    case 'kimi':
      return 'Kimi'
    case 'zhipu':
      return 'Zhipu AI'
    case 'minimax':
      return 'MiniMax'
    default:
      return platform
  }
}

const plazaPricingRows = computed<HomePricingRow[]>(() => {
  const groups = plaza.value?.groups ?? []
  if (!groups.length) return []
  const bestByModel = new Map<string, HomePricingRow>()
  for (const group of groups) {
    const mult = Number(group.user_rate_multiplier ?? group.rate_multiplier ?? 1)
    if (!Number.isFinite(mult) || mult <= 0) continue
    for (const model of group.models ?? []) {
      const inputToken = model.pricing?.input_price ?? model.official_pricing?.input_price ?? null
      const outputToken = model.pricing?.output_price ?? model.official_pricing?.output_price ?? null
      const cacheToken = model.pricing?.cache_read_price ?? model.official_pricing?.cache_read_price ?? null
      if (inputToken == null || outputToken == null || !Number.isFinite(inputToken) || !Number.isFinite(outputToken)) {
        continue
      }
      const effectiveInput = inputToken * mult
      const prev = bestByModel.get(model.name)
      if (!prev || effectiveInput < prev.inputRaw) {
        const plat = (model.platform || group.platform || 'openai') as GroupPlatform
        const currency: 'USD' | 'CNY' =
          (model.pricing_currency ?? model.pricing?.pricing_currency) === 'CNY' ? 'CNY' : 'USD'
        bestByModel.set(model.name, {
          name: model.name,
          platform: plat,
          platformLabel: resolvePlatformLabel(plat),
          inputRaw: effectiveInput,
          inputPerMillion: formatMillionPrice(inputToken, mult, currency),
          cacheReadPerMillion: formatMillionPrice(cacheToken, mult, currency),
          outputPerMillion: formatMillionPrice(outputToken, mult, currency),
        })
      }
    }
  }
  return Array.from(bestByModel.values()).slice(0, 8)
})

type CodeProtocol = 'openai' | 'anthropic' | 'gemini'
type CodeLanguage = 'curl' | 'python' | 'javascript'

const codeProtocols: Array<{ id: CodeProtocol; label: string }> = [
  { id: 'openai', label: 'OpenAI' },
  { id: 'anthropic', label: 'Anthropic' },
  { id: 'gemini', label: 'Gemini' },
]

const codeLanguages: Array<{ id: CodeLanguage; label: string }> = [
  { id: 'curl', label: 'cURL' },
  { id: 'python', label: 'Python' },
  { id: 'javascript', label: 'JavaScript' },
]

const activeCodeProtocol = ref<CodeProtocol>('openai')
const activeCodeLang = ref<CodeLanguage>('curl')

const activeProtocolModelId = computed(() => {
  const groups = plaza.value?.groups ?? []
  if (activeCodeProtocol.value === 'gemini') {
    for (const group of groups) {
      for (const model of group.models ?? []) {
        const plat = (model.platform || group.platform || '').toLowerCase()
        if (plat === 'gemini' && model.name) return model.name
      }
    }
    return 'YOUR_MODEL_ID'
  }
  if (activeCodeProtocol.value === 'anthropic') {
    for (const group of groups) {
      for (const model of group.models ?? []) {
        const plat = (model.platform || group.platform || '').toLowerCase()
        if (plat === 'anthropic' && model.name) return model.name
      }
    }
    return 'YOUR_MODEL_ID'
  }
  return exampleModelId.value
})

const activeProtocolEndpointPath = computed(() => {
  if (activeCodeProtocol.value === 'anthropic') return 'POST /v1/messages'
  if (activeCodeProtocol.value === 'gemini') {
    return `POST /v1beta/models/${activeProtocolModelId.value}:generateContent`
  }
  return 'POST /v1/chat/completions'
})

const activeProtocolEndpointUrl = computed(() => {
  const base = endpointBase.value
  if (!base) return ''
  if (activeCodeProtocol.value === 'anthropic') return `${base}/v1/messages`
  if (activeCodeProtocol.value === 'gemini') {
    return `${base}/v1beta/models/${activeProtocolModelId.value}:generateContent`
  }
  return `${base}/v1/chat/completions`
})

// First request example: real field names, the site's real endpoint, and a model ID that this
// site actually lists when the plaza is available. Default (OpenAI + cURL) preserves existing contract.
const requestExample = computed(() => {
  const base = endpointBase.value
  if (!base) return ''
  const model = activeProtocolModelId.value

  if (activeCodeProtocol.value === 'openai') {
    if (activeCodeLang.value === 'python') {
      return [
        'from openai import OpenAI',
        '',
        `client = OpenAI(base_url="${base}/v1", api_key="YOUR_API_KEY")`,
        'resp = client.chat.completions.create(',
        `    model="${model}",`,
        '    messages=[{"role": "user", "content": "Hello!"}],',
        ')',
        'print(resp.choices[0].message.content)',
      ].join('\n')
    }
    if (activeCodeLang.value === 'javascript') {
      return [
        'import OpenAI from "openai";',
        '',
        `const client = new OpenAI({ baseURL: "${base}/v1", apiKey: process.env.API_KEY });`,
        'const resp = await client.chat.completions.create({',
        `  model: "${model}",`,
        '  messages: [{ role: "user", content: "Hello!" }],',
        '});',
        'console.log(resp.choices[0].message.content);',
      ].join('\n')
    }
    const body = JSON.stringify({
      model,
      messages: [{ role: 'user', content: 'Hello!' }],
    })
    return [
      `curl ${base}/v1/chat/completions \\`,
      '  -H "Authorization: Bearer $API_KEY" \\',
      '  -H "Content-Type: application/json" \\',
      `  -d '${body}'`,
    ].join('\n')
  }

  if (activeCodeProtocol.value === 'anthropic') {
    if (activeCodeLang.value === 'python') {
      return [
        'import anthropic',
        '',
        `client = anthropic.Anthropic(base_url="${base}", api_key="YOUR_API_KEY")`,
        'msg = client.messages.create(',
        `    model="${model}",`,
        '    max_tokens=1024,',
        '    messages=[{"role": "user", "content": "Hello!"}],',
        ')',
        'print(msg.content[0].text)',
      ].join('\n')
    }
    if (activeCodeLang.value === 'javascript') {
      return [
        'import Anthropic from "@anthropic-ai/sdk";',
        '',
        `const client = new Anthropic({ baseURL: "${base}", apiKey: process.env.API_KEY });`,
        'const msg = await client.messages.create({',
        `  model: "${model}",`,
        '  max_tokens: 1024,',
        '  messages: [{ role: "user", content: "Hello!" }],',
        '});',
        'console.log(msg.content[0]);',
      ].join('\n')
    }
    const body = JSON.stringify({
      model,
      max_tokens: 1024,
      messages: [{ role: 'user', content: 'Hello!' }],
    })
    return [
      `curl ${base}/v1/messages \\`,
      '  -H "x-api-key: $API_KEY" \\',
      '  -H "anthropic-version: 2023-06-01" \\',
      '  -H "Content-Type: application/json" \\',
      `  -d '${body}'`,
    ].join('\n')
  }

  // Gemini native
  if (activeCodeLang.value === 'python') {
    return [
      'from google import genai',
      '',
      'client = genai.Client(',
      '    api_key="YOUR_API_KEY",',
      `    http_options={"base_url": "${base}"},`,
      ')',
      `resp = client.models.generate_content(model="${model}", contents="Hello!")`,
      'print(resp.text)',
    ].join('\n')
  }
  if (activeCodeLang.value === 'javascript') {
    return [
      'import { GoogleGenAI } from "@google/genai";',
      '',
      'const ai = new GoogleGenAI({',
      '  apiKey: process.env.API_KEY,',
      `  httpOptions: { baseUrl: "${base}" },`,
      '});',
      `const resp = await ai.models.generateContent({ model: "${model}", contents: "Hello!" });`,
      'console.log(resp.text);',
    ].join('\n')
  }
  const body = JSON.stringify({
    contents: [{ parts: [{ text: 'Hello!' }] }],
  })
  return [
    `curl "${base}/v1beta/models/${model}:generateContent" \\`,
    '  -H "x-goog-api-key: $API_KEY" \\',
    '  -H "Content-Type: application/json" \\',
    `  -d '${body}'`,
  ].join('\n')
})

// Copy feedback lives on the button itself (icon + label) so it is visible without a toast in
// the corner; useClipboard also surfaces the site's standard success toast.
const { copyToClipboard } = useClipboard()
const copiedField = ref<'' | 'baseUrl' | 'request' | 'endpoint'>('')
let copiedTimer: ReturnType<typeof setTimeout> | null = null

async function copyExample(field: 'baseUrl' | 'request' | 'endpoint', text: string) {
  if (!text) return
  const ok = await copyToClipboard(text)
  if (!ok) return
  copiedField.value = field
  if (copiedTimer) clearTimeout(copiedTimer)
  copiedTimer = setTimeout(() => {
    copiedField.value = ''
    copiedTimer = null
  }, 2000)
}

const headerScrolled = ref(false)
function onWindowScroll() {
  headerScrolled.value = window.scrollY > 12
}

onUnmounted(() => {
  if (copiedTimer) clearTimeout(copiedTimer)
  if (typeof window !== 'undefined') {
    window.removeEventListener('scroll', onWindowScroll)
  }
})

// Toggle theme: the shared switch cross-fades the page and flips the class inside that transition, so follow it.
const colorMode = useSiteColorMode()
watch(colorMode.isDark, (dark) => { isDark.value = dark })

function toggleTheme() {
  toggleColorMode()
}

// Initialize theme
function initTheme() {
  const savedTheme = localStorage.getItem('theme')
  if (
    savedTheme === 'dark' ||
    (!savedTheme && window.matchMedia('(prefers-color-scheme: dark)').matches)
  ) {
    isDark.value = true
    document.documentElement.classList.add('dark')
  }
}

onMounted(() => {
  initTheme()

  if (typeof window !== 'undefined') {
    onWindowScroll()
    window.addEventListener('scroll', onWindowScroll, { passive: true })
  }

  // Check auth state
  authStore.checkAuth()

  // Ensure public settings are loaded (will use cache if already loaded from injected config)
  if (!appStore.publicSettingsLoaded) {
    appStore.fetchPublicSettings()
  }

  void loadPlazaStats()
})

// Settings may arrive after mount (no injected config); fetch the figures once the flag is known.
watch(modelPlazaEnabled, (enabled) => {
  if (enabled) void loadPlazaStats()
})
</script>

<style scoped>
/*
  The only decoration on the page: a static hairline grid that fades smoothly below the hero.
  Multi-stop radial easing prevents a visible edge; dark mode dials opacity down so obsidian stays calm.
*/
.home-grid {
  background-image:
    linear-gradient(color-mix(in oklab, var(--ui-border) 58%, transparent) 1px, transparent 1px),
    linear-gradient(90deg, color-mix(in oklab, var(--ui-border) 58%, transparent) 1px, transparent 1px);
  background-size: 44px 44px;
  mask-image: radial-gradient(
    ellipse 88% 54% at 50% 0%,
    #000 0%,
    rgb(0 0 0 / 0.72) 34%,
    rgb(0 0 0 / 0.24) 62%,
    transparent 82%
  );
}

.home-agent-card {
  transition:
    transform 160ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    border-color 150ms ease,
    background-color 150ms ease;
}

.home-marquee-mask {
  -webkit-mask-image: linear-gradient(90deg, transparent, #000 10%, #000 90%, transparent);
  mask-image: linear-gradient(90deg, transparent, #000 10%, #000 90%, transparent);
}

.home-marquee-track {
  animation: home-marquee 42s linear infinite;
}

.home-marquee-track--reverse {
  animation-direction: reverse;
  animation-duration: 48s;
}

.home-marquee-mask:hover .home-marquee-track {
  animation-play-state: paused;
}

@keyframes home-marquee {
  from {
    transform: translate3d(0, 0, 0);
  }
  to {
    transform: translate3d(-50%, 0, 0);
  }
}

.home-agent-card:active {
  transform: scale(0.97);
}

@media (hover: hover) and (pointer: fine) {
  .home-agent-card:hover {
    transform: translateY(-2px);
    border-color: var(--ui-border-accented);
    box-shadow: var(--app-shadow-card);
  }
}

@media (prefers-reduced-motion: reduce) {
  .home-marquee-track {
    animation: none;
  }
  .home-agent-card {
    transition: border-color 150ms ease, background-color 150ms ease;
  }
  .home-agent-card:hover,
  .home-agent-card:active {
    transform: none;
  }
}
</style>
