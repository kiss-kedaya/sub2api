<template>
  <div class="agent-setup min-w-0" data-testid="agent-setup-guide">
    <!-- ==================== MOBILE CLIENT DETAIL VIEW ==================== -->
    <template v-if="activeMobileAgent && activeMobileProtocol">
      <div class="mb-6">
        <router-link
          :to="overviewLocation"
          data-testid="agent-back-all"
          class="inline-flex min-h-10 items-center gap-2 text-[15px] font-medium text-slate-500 transition hover:text-blue-600 dark:text-slate-400 dark:hover:text-blue-400"
        >
          <Icon name="arrowLeft" size="sm" />
          <span>{{ t('docs.agentSetup.mobileAllAppsBack') }}</span>
        </router-link>
      </div>

      <!-- Mobile Detail Hero -->
      <header class="mb-9 border-b border-slate-200 pb-9 dark:border-dark-700" data-testid="agent-detail-header">
        <div class="flex flex-wrap items-start gap-4 sm:gap-5">
          <div class="flex h-14 w-14 shrink-0 items-center justify-center rounded-2xl border border-slate-200 bg-slate-50 dark:border-dark-700 dark:bg-dark-900">
            <AgentBrandIcon :icon-key="activeMobileAgent.iconKey" size="lg" />
          </div>
          <div class="min-w-0 flex-1">
            <div class="flex flex-wrap items-center gap-2">
              <span class="inline-flex items-center gap-1 rounded-md bg-blue-50 px-2.5 py-0.5 text-xs font-medium text-blue-700 dark:bg-blue-500/15 dark:text-blue-300">
                <Icon name="devicePhoneMobile" size="xs" />
                <span>{{ activeMobileAgent.platformsLabel }}</span>
              </span>
              <span class="rounded-md bg-emerald-50 px-2.5 py-0.5 text-xs font-medium text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300">
                {{ t('docs.agentSetup.mobileNoCcsBadge') }}
              </span>
              <span
                v-if="activeMobileAgent.recommended"
                class="rounded-md bg-primary/10 px-2.5 py-0.5 text-xs font-medium text-primary"
              >
                {{ t('docs.agentSetup.mobileRecommendedBadge') }}
              </span>
              <span
                v-if="activeMobileAgent.statusBadge"
                class="rounded-md bg-amber-50 px-2.5 py-0.5 text-xs font-medium text-amber-800 dark:bg-amber-500/15 dark:text-amber-200"
              >
                {{ activeMobileAgent.statusBadge }}
              </span>
            </div>
            <h1 class="mt-3 text-balance text-[30px] font-semibold leading-[1.15] tracking-[-0.03em] text-slate-950 dark:text-slate-50 sm:text-[40px]">
              {{ activeMobileAgent.name }} + {{ siteName }}
            </h1>
            <p class="mt-3.5 max-w-2xl text-[16px] leading-[1.68] text-slate-600 dark:text-slate-300 sm:text-[17px]">
              {{ activeMobileAgent.description }}
            </p>
          </div>
        </div>

        <!-- Official Direct Downloads -->
        <div class="mt-6" data-testid="mobile-download-links">
          <p class="mb-2.5 text-xs font-semibold uppercase tracking-wide text-slate-500 dark:text-slate-400">
            {{ t('docs.agentSetup.mobileDownloadsTitle') }}
          </p>
          <div class="flex flex-wrap items-center gap-2.5">
            <a
              v-for="dl in activeMobileAgent.downloads"
              :key="dl.href"
              :href="dl.href"
              target="_blank"
              rel="noopener noreferrer"
              :data-testid="`mobile-download-${dl.platform}`"
              class="inline-flex min-h-11 items-center gap-2 rounded-xl px-4 text-[13.5px] font-medium transition sm:min-h-10"
              :class="dl.primary
                ? 'bg-primary text-inverted shadow-xs hover:bg-primary/90'
                : 'border border-slate-200 bg-white text-slate-800 hover:border-slate-300 hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-900 dark:text-slate-100 dark:hover:bg-dark-800'"
            >
              <Icon name="download" size="xs" />
              <span>{{ dl.label }}</span>
              <Icon name="externalLink" size="xs" />
            </a>
          </div>
        </div>

        <!-- Key CTA & Secondary Links -->
        <div class="mt-5 flex flex-wrap items-center gap-x-5 gap-y-2.5 text-[14px] text-slate-500 dark:text-slate-400">
          <button
            v-if="isAuthenticated"
            type="button"
            data-testid="agent-detail-keys-cta"
            class="inline-flex min-h-10 items-center gap-1.5 rounded-xl border border-slate-200 bg-white px-3.5 text-[13.5px] font-medium text-slate-800 transition hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-900 dark:text-slate-100 dark:hover:bg-dark-800"
            @click="openInPageCreateKey"
          >
            <Icon name="key" size="xs" />
            <span>{{ t('docs.agentSetup.goCreateKeyAndImport') }}</span>
          </button>
          <router-link
            v-else
            :to="keysActionPath"
            data-testid="agent-detail-keys-cta"
            class="inline-flex min-h-10 items-center gap-1.5 rounded-xl border border-slate-200 bg-white px-3.5 text-[13.5px] font-medium text-slate-800 transition hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-900 dark:text-slate-100 dark:hover:bg-dark-800"
          >
            <Icon name="key" size="xs" />
            <span>{{ t('docs.agentSetup.signInForKey') }}</span>
          </router-link>
          <router-link
            v-if="isAuthenticated"
            to="/keys"
            data-testid="agent-detail-manage-keys"
            class="inline-flex items-center gap-1.5 transition hover:text-slate-950 dark:hover:text-white"
          >
            <Icon name="key" size="xs" />
            <span>{{ t('docs.agentSetup.manageAllKeys') }}</span>
          </router-link>
          <router-link to="/model-plaza" class="inline-flex items-center gap-1.5 transition hover:text-slate-950 dark:hover:text-white">
            <Icon name="grid" size="xs" />
            <span>{{ t('docs.agentSetup.browseModelPlaza') }}</span>
          </router-link>
          <router-link :to="usageActionPath" class="inline-flex items-center gap-1.5 transition hover:text-slate-950 dark:hover:text-white">
            <Icon name="chartBar" size="xs" />
            <span>{{ t('docs.agentSetup.openUsageRecords') }}</span>
          </router-link>
        </div>
      </header>

      <!-- Mobile Quick Summary Strip (No CCS column, full break-all Base URL) -->
      <section
        class="mb-10 grid grid-cols-1 gap-4 rounded-3xl border border-slate-200 bg-slate-50/75 p-4 dark:border-dark-700 dark:bg-dark-900/70 sm:p-5 md:grid-cols-3"
        :aria-label="t('docs.agentSetup.siteSummaryLabel')"
      >
        <div class="min-w-0 rounded-2xl border border-slate-200/90 bg-white p-4 dark:border-dark-700 dark:bg-dark-950/80 sm:p-4.5">
          <span class="block text-xs font-medium text-slate-400 dark:text-slate-500">{{ t('docs.agentSetup.mobileSupportedPlatformsLabel') }}</span>
          <p class="mt-2 text-[15px] font-semibold leading-6 text-slate-900 dark:text-slate-100">{{ activeMobileAgent.platformsLabel }}</p>
          <p class="mt-1 text-xs leading-5 text-emerald-700 dark:text-emerald-400">{{ t('docs.agentSetup.mobileNoCcsBadge') }}</p>
        </div>

        <div class="min-w-0 rounded-2xl border border-slate-200/90 bg-white p-4 dark:border-dark-700 dark:bg-dark-950/80 sm:p-4.5">
          <span class="block text-xs font-medium text-slate-400 dark:text-slate-500">{{ t('docs.agentSetup.recommendedGroupLabel') }}</span>
          <p class="mt-2 text-[14.5px] font-semibold leading-6 text-slate-900 dark:text-slate-100">{{ activeMobileProtocol.siteGroupAdvice }}</p>
        </div>

        <div class="min-w-0 rounded-2xl border border-slate-200/90 bg-white p-4 dark:border-dark-700 dark:bg-dark-950/80 sm:p-4.5">
          <div class="flex items-center justify-between gap-2">
            <span class="text-xs font-medium text-slate-400 dark:text-slate-500">{{ t('docs.agentSetup.recommendedBaseUrl') }}</span>
            <button
              type="button"
              data-testid="agent-copy-baseurl"
              class="inline-flex min-h-10 shrink-0 items-center gap-1 rounded-lg border border-slate-200 bg-slate-50 px-3 text-xs font-medium text-slate-700 transition hover:border-primary/40 hover:bg-primary/10 hover:text-primary dark:border-dark-600 dark:bg-dark-800 dark:text-slate-200"
              @click="copyText('mobile-summary-baseurl', activeMobileProtocol.baseUrl)"
            >
              <Icon :name="copiedId === 'mobile-summary-baseurl' ? 'check' : 'copy'" size="xs" />
              <span>{{ copiedId === 'mobile-summary-baseurl' ? t('docs.copied') : t('docs.agentSetup.copyValue') }}</span>
            </button>
          </div>
          <code data-testid="mobile-summary-baseurl" class="mt-2 block break-all font-mono text-[14px] font-semibold text-slate-900 dark:text-slate-100">{{ activeMobileProtocol.baseUrl }}</code>
          <p class="mt-1.5 text-xs leading-5 text-slate-500 dark:text-slate-400">{{ activeMobileProtocol.ruleNote }}</p>
        </div>
      </section>

      <!-- Mobile Setup Steps (No Shell OS selector, No CC Switch) -->
      <section id="quick-start" data-testid="mobile-detail-quickstart" class="mb-14 scroll-mt-36">
        <h2 class="mb-5 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[28px]">
          {{ t('docs.agentSetup.quickStartTitle') }}
        </h2>

        <!-- Mobile-friendly API Key Bar (CC Switch completely hidden) -->
        <DocsApiKeyBar
          ref="keyBarRef"
          v-model="liveApiKey"
          v-model:masked="maskKeyDisplay"
          class="mb-6 max-w-3xl"
          :origin="catalog.origin"
          :is-authenticated="isAuthenticated"
          :agent-id="activeMobileAgent.id"
          :device="deviceQueryParam"
          :show-ccs-import="false"
          :site-name="siteName"
          :default-key-name="`${activeMobileAgent.name} Key`"
          @models-loaded="onModelsLoaded"
          @key-meta="onKeyMeta"
        />

        <!-- Interactive Protocol Switcher + Model Picker -->
        <div class="mb-7 max-w-3xl space-y-4 rounded-2xl border border-slate-200/80 bg-white p-4 shadow-(--app-shadow-card) dark:border-dark-700/80 dark:bg-dark-900 sm:p-5">
          <div>
            <span class="block text-xs font-medium text-slate-500 dark:text-slate-400">
              {{ t('docs.agentSetup.mobileProtocolSelectLabel') }}
            </span>
            <div
              data-testid="mobile-protocol-tabs"
              role="tablist"
              :aria-label="t('docs.agentSetup.mobileProtocolSelectLabel')"
              class="mt-2.5 grid grid-cols-1 gap-1.5 rounded-xl border border-slate-200 bg-slate-50 p-1 dark:border-dark-700 dark:bg-dark-950 sm:grid-cols-3"
            >
              <button
                v-for="proto in activeMobileAgent.protocols"
                :key="proto.id"
                type="button"
                role="tab"
                :data-testid="`mobile-protocol-${proto.id}`"
                :aria-selected="activeMobileProtocol.id === proto.id"
                class="flex min-h-11 items-center justify-between gap-2 rounded-lg px-3 py-2 text-left text-[13.5px] font-medium transition sm:min-h-10 sm:justify-center"
                :class="activeMobileProtocol.id === proto.id
                  ? 'bg-primary text-inverted shadow-xs'
                  : 'text-slate-700 hover:bg-white hover:text-slate-950 dark:text-slate-300 dark:hover:bg-dark-800 dark:hover:text-white'"
                @click="selectMobileProtocol(proto.id)"
              >
                <span class="truncate">{{ proto.label }}</span>
                <span
                  v-if="proto.badge"
                  class="shrink-0 rounded-md px-1.5 py-0.5 text-[10.5px] font-medium"
                  :class="activeMobileProtocol.id === proto.id
                    ? 'bg-white/20 text-inverted'
                    : 'bg-slate-200/80 text-slate-600 dark:bg-dark-800 dark:text-slate-300'"
                >
                  {{ proto.badge }}
                </span>
              </button>
            </div>
          </div>

          <!-- Protocol Pitfall Warning (e.g. Chatbox Gemini bare origin) -->
          <div
            v-if="activeMobileProtocol.pitfallNote"
            data-testid="mobile-protocol-pitfall"
            class="flex items-start gap-2.5 rounded-xl border border-amber-200/90 bg-amber-50/80 px-3.5 py-3 text-[13px] leading-6 text-amber-950 dark:border-amber-500/30 dark:bg-amber-500/12 dark:text-amber-100"
          >
            <Icon name="exclamationTriangle" size="sm" class="mt-0.5 shrink-0 text-amber-600 dark:text-amber-400" />
            <span>{{ activeMobileProtocol.pitfallNote }}</span>
          </div>

          <!-- Model Picker -->
          <div>
            <label for="mobile-model-input" class="block text-xs font-medium text-slate-500 dark:text-slate-400">
              {{ t('docs.agentSetup.modelSelector') }}
            </label>
            <div class="mt-2 space-y-2">
              <input
                id="mobile-model-input"
                v-model="customModel"
                data-testid="agent-model-input"
                type="text"
                name="mobile-model-override"
                autocomplete="off"
                autocorrect="off"
                autocapitalize="off"
                spellcheck="false"
                data-lpignore="true"
                data-1p-ignore="true"
                data-form-type="other"
                :placeholder="effectiveMobileModel"
                class="h-10 w-full rounded-xl border border-slate-200 bg-slate-50/70 px-3.5 font-mono text-[13px] text-slate-800 outline-hidden transition focus:border-primary focus:bg-white focus:ring-2 focus:ring-primary/20 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-100"
              />
              <div class="flex flex-wrap items-center gap-1.5">
                <button
                  v-for="preset in displayedMobileModelPresets"
                  :key="preset"
                  type="button"
                  class="min-h-9 rounded-lg border px-2.5 py-1 font-mono text-xs transition"
                  :class="effectiveMobileModel === preset
                    ? 'border-primary bg-primary/10 text-primary'
                    : 'border-slate-200 bg-white text-slate-600 hover:border-slate-300 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-300'"
                  @click="customModel = preset"
                >
                  {{ preset }}
                </button>
              </div>
            </div>
          </div>
        </div>

        <!-- Step-by-Step Mobile Walkthrough -->
        <ol class="ml-3.5 space-y-8 border-l border-slate-200 pl-6 dark:border-dark-700 sm:pl-7">
          <li v-for="(step, idx) in activeMobileAgent.setupSteps" :key="step.title" class="relative">
            <span class="absolute -left-[38.5px] top-0.5 flex h-7 w-7 items-center justify-center rounded-full border border-slate-300 bg-white font-mono text-xs font-semibold text-slate-700 dark:border-dark-600 dark:bg-dark-900 dark:text-slate-200 sm:-left-[42.5px]">
              {{ idx + 1 }}
            </span>
            <h3 class="text-[18px] font-semibold tracking-[-0.015em] text-slate-950 dark:text-slate-50 sm:text-[19px]">{{ step.title }}</h3>
            <p class="mt-2 max-w-2xl text-[14.5px] leading-7 text-slate-600 dark:text-slate-300 sm:text-[15px]">{{ step.description }}</p>

            <!-- Live Protocol-Aware Copyable Parameter Card -->
            <div
              v-if="step.showProtocolParams"
              data-testid="mobile-protocol-param-card"
              class="mt-4 max-w-3xl overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xs dark:border-dark-700 dark:bg-dark-900/75"
            >
              <div class="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 bg-slate-50/85 px-4 py-3 dark:border-dark-700 dark:bg-dark-900 sm:px-4.5">
                <span class="text-[14px] font-semibold text-slate-900 dark:text-slate-100">
                  {{ t('docs.agentSetup.mobileProtocolParamTitle', { app: activeMobileAgent.name, protocol: activeMobileProtocol.label }) }}
                </span>
                <span class="rounded-md bg-primary/10 px-2 py-0.5 text-xs font-medium text-primary">
                  {{ t('docs.agentSetup.mobileProtocolParamBadge') }}
                </span>
              </div>

              <div class="divide-y divide-slate-100 dark:divide-dark-800">
                <!-- Row 1: API Mode -->
                <div class="flex flex-col gap-2 px-4 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4 sm:px-4.5">
                  <span class="min-w-[140px] shrink-0 text-[13.5px] font-medium text-slate-600 dark:text-slate-300">
                    {{ t('docs.agentSetup.mobileFieldApiMode') }}
                  </span>
                  <div class="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-2">
                    <code class="break-all rounded-lg bg-slate-100 px-2.5 py-1 font-mono text-[13px] font-medium text-slate-900 dark:bg-dark-800 dark:text-slate-100">
                      {{ activeMobileProtocol.apiModeLabel }}
                    </code>
                    <span class="shrink-0 rounded-md bg-slate-100 px-2.5 py-1 text-[11px] font-medium text-slate-500 dark:bg-dark-800 dark:text-slate-400">
                      {{ t('docs.agentSetup.paramSelectHint') }}
                    </span>
                  </div>
                </div>

                <!-- Row 2: Base URL (NEVER truncated) -->
                <div class="flex flex-col gap-2 px-4 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4 sm:px-4.5">
                  <div class="min-w-[140px] shrink-0">
                    <span class="text-[13.5px] font-medium text-slate-600 dark:text-slate-300">
                      {{ t('docs.agentSetup.mobileFieldBaseUrl') }}
                    </span>
                    <p v-if="activeMobileProtocol.apiPathHint" class="mt-0.5 text-xs text-slate-400 dark:text-slate-500">
                      {{ activeMobileProtocol.apiPathHint }}
                    </p>
                  </div>
                  <div class="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-2.5">
                    <code
                      data-testid="mobile-protocol-baseurl"
                      class="min-w-0 flex-1 break-all font-mono text-[13.5px] font-semibold text-slate-900 dark:text-slate-100"
                    >{{ activeMobileProtocol.baseUrl }}</code>
                    <button
                      type="button"
                      data-testid="mobile-copy-protocol-baseurl"
                      class="inline-flex min-h-10 shrink-0 items-center gap-1.5 rounded-xl border border-slate-200 bg-slate-50 px-3.5 text-xs font-medium text-slate-700 transition hover:border-primary/40 hover:bg-primary/10 hover:text-primary dark:border-dark-600 dark:bg-dark-800 dark:text-slate-200"
                      @click="copyText('mobile-proto-baseurl', activeMobileProtocol.baseUrl)"
                    >
                      <Icon :name="copiedId === 'mobile-proto-baseurl' ? 'check' : 'copy'" size="xs" />
                      <span>{{ copiedId === 'mobile-proto-baseurl' ? t('docs.copied') : t('docs.agentSetup.copyValue') }}</span>
                    </button>
                  </div>
                </div>

                <!-- Row 3: API Key -->
                <div class="flex flex-col gap-2 px-4 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4 sm:px-4.5">
                  <span class="min-w-[140px] shrink-0 text-[13.5px] font-medium text-slate-600 dark:text-slate-300">
                    {{ t('docs.agentSetup.mobileFieldApiKey') }}
                  </span>
                  <div v-if="hasLiveKey" class="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-2.5">
                    <div class="flex min-w-0 flex-1 items-center gap-2">
                      <span class="h-2 w-2 shrink-0 rounded-full bg-emerald-500" aria-hidden="true" />
                      <code
                        data-testid="mobile-protocol-apikey-value"
                        class="min-w-0 break-all font-mono text-[13.5px] font-medium text-slate-900 dark:text-slate-100"
                      >{{ displayApiKey }}</code>
                    </div>
                    <button
                      type="button"
                      data-testid="mobile-copy-protocol-apikey"
                      class="inline-flex min-h-10 shrink-0 items-center gap-1.5 rounded-xl border border-slate-200 bg-slate-50 px-3.5 text-xs font-medium text-slate-700 transition hover:border-primary/40 hover:bg-primary/10 hover:text-primary dark:border-dark-600 dark:bg-dark-800 dark:text-slate-200"
                      @click="copyText('mobile-proto-apikey', liveApiKey.trim())"
                    >
                      <Icon :name="copiedId === 'mobile-proto-apikey' ? 'check' : 'copy'" size="xs" />
                      <span>{{ copiedId === 'mobile-proto-apikey' ? t('docs.copied') : t('docs.agentSetup.copyValue') }}</span>
                    </button>
                  </div>
                  <div v-else class="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-2.5">
                    <span class="text-xs text-slate-500 dark:text-slate-400">
                      {{ t('docs.agentSetup.paramKeyMissingHint') }}
                    </span>
                    <button
                      type="button"
                      data-testid="mobile-fill-key-btn"
                      class="inline-flex min-h-10 shrink-0 items-center gap-1.5 rounded-xl bg-primary/10 px-3.5 text-xs font-medium text-primary transition hover:bg-primary/15"
                      @click="requestFillKey"
                    >
                      <Icon name="key" size="xs" />
                      <span>{{ t('docs.agentSetup.paramKeyMissingBtn') }}</span>
                    </button>
                  </div>
                </div>

                <!-- Row 4: Recommended Model -->
                <div class="flex flex-col gap-2 px-4 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4 sm:px-4.5">
                  <span class="min-w-[140px] shrink-0 text-[13.5px] font-medium text-slate-600 dark:text-slate-300">
                    {{ t('docs.agentSetup.mobileFieldModel') }}
                  </span>
                  <div class="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-2.5">
                    <code class="min-w-0 flex-1 break-all font-mono text-[13.5px] font-medium text-slate-900 dark:text-slate-100">
                      {{ effectiveMobileModel }}
                    </code>
                    <button
                      type="button"
                      data-testid="mobile-copy-protocol-model"
                      class="inline-flex min-h-10 shrink-0 items-center gap-1.5 rounded-xl border border-slate-200 bg-slate-50 px-3.5 text-xs font-medium text-slate-700 transition hover:border-primary/40 hover:bg-primary/10 hover:text-primary dark:border-dark-600 dark:bg-dark-800 dark:text-slate-200"
                      @click="copyText('mobile-proto-model', effectiveMobileModel)"
                    >
                      <Icon :name="copiedId === 'mobile-proto-model' ? 'check' : 'copy'" size="xs" />
                      <span>{{ copiedId === 'mobile-proto-model' ? t('docs.copied') : t('docs.agentSetup.copyValue') }}</span>
                    </button>
                  </div>
                </div>

                <!-- Extra app-specific switches (e.g. Chatbox Improve Network Compatibility) -->
                <div
                  v-for="(extraRow, eIdx) in activeMobileProtocol.extraRows ?? []"
                  :key="`extra-${eIdx}-${extraRow.label}`"
                  class="flex flex-col gap-2 px-4 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4 sm:px-4.5"
                >
                  <span class="min-w-[140px] shrink-0 text-[13.5px] font-medium text-slate-600 dark:text-slate-300">
                    {{ extraRow.label }}
                  </span>
                  <span class="inline-flex min-w-0 items-center rounded-lg bg-blue-50/90 px-3 py-1.5 text-[13px] font-medium text-blue-800 dark:bg-blue-500/15 dark:text-blue-200">
                    {{ extraRow.value }}
                  </span>
                </div>
              </div>

              <p class="border-t border-slate-200 bg-slate-50/60 px-4 py-3 text-[13px] leading-6 text-slate-500 dark:border-dark-700 dark:bg-dark-900/60 dark:text-slate-400 sm:px-4.5">
                {{ activeMobileProtocol.ruleNote }}
              </p>
            </div>

            <!-- Optional Step Callout -->
            <div
              v-if="step.calloutText"
              class="mt-4 max-w-3xl rounded-2xl border p-4 text-[13.5px] leading-6"
              :class="step.calloutTone === 'warning'
                ? 'border-amber-200/90 bg-amber-50/75 text-amber-950 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-100'
                : 'border-blue-200/80 bg-blue-50/60 text-blue-950 dark:border-blue-500/30 dark:bg-blue-500/10 dark:text-blue-100'"
            >
              <p v-if="step.calloutTitle" class="font-semibold">{{ step.calloutTitle }}</p>
              <p class="mt-1 opacity-90">{{ step.calloutText }}</p>
            </div>
          </li>
        </ol>
      </section>

      <!-- Mobile In-Browser Connectivity Verification (No terminal fallback clutter) -->
      <section id="verify-connection" class="mb-14 scroll-mt-36">
        <h2 class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[28px]">
          {{ t('docs.agentSetup.verifyTitle') }}
        </h2>
        <p class="mt-2.5 max-w-2xl text-[15px] leading-7 text-slate-600 dark:text-slate-300">
          {{ t('docs.agentSetup.verifyDesc') }}
        </p>

        <div
          data-testid="agent-browser-verify"
          class="mt-5 mb-7 max-w-3xl rounded-2xl border border-slate-200/80 bg-white p-4 shadow-(--app-shadow-card) dark:border-dark-700/80 dark:bg-dark-900 sm:p-5"
        >
          <div class="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
            <div class="min-w-0 flex-1">
              <h3 class="text-[15px] font-semibold text-slate-950 dark:text-slate-50">
                {{ t('docs.agentSetup.verifyBrowserTestTitle') }}
              </h3>
              <p class="mt-1 text-[13.5px] leading-6 text-slate-600 dark:text-slate-300">
                {{ t('docs.agentSetup.verifyBrowserTestDesc') }}
              </p>
              <div class="mt-2 text-xs text-slate-500 dark:text-slate-400">
                <span class="block">{{ t('docs.agentSetup.mobileVerifyEndpointLabel') }}</span>
                <code data-testid="mobile-verify-endpoint" class="mt-1 inline-block max-w-full overflow-x-auto whitespace-nowrap rounded-md bg-slate-100 px-2 py-1 font-mono text-[12px] text-slate-800 dark:bg-dark-800 dark:text-slate-200">
                  GET {{ mobileVerifyEndpointUrl }}
                </code>
              </div>
            </div>
            <button
              type="button"
              data-testid="agent-browser-verify-btn"
              :disabled="verifyRunning"
              class="inline-flex min-h-10 w-full shrink-0 items-center justify-center gap-2 rounded-xl px-4 text-[13.5px] font-medium transition disabled:opacity-60 sm:w-auto"
              :class="hasLiveKey
                ? 'bg-primary text-inverted shadow-xs hover:bg-primary/90'
                : 'border border-slate-200 bg-slate-50 text-slate-800 hover:bg-slate-100 dark:border-dark-700 dark:bg-dark-800 dark:text-slate-100 dark:hover:bg-dark-700'"
              @click="hasLiveKey ? runBrowserConnectivityTest() : requestFillKey()"
            >
              <Icon :name="verifyRunning ? 'refresh' : hasLiveKey ? 'play' : 'key'" size="xs" :class="{ 'animate-spin': verifyRunning }" />
              <span>
                {{ verifyRunning ? t('docs.agentSetup.verifyBrowserTesting') : hasLiveKey ? t('docs.agentSetup.verifyBrowserTestBtn') : t('docs.agentSetup.verifyBrowserTestNeedKey') }}
              </span>
            </button>
          </div>

          <div
            v-if="verifyResult"
            data-testid="agent-browser-verify-result"
            class="mt-4 rounded-xl border px-4 py-3 text-[13.5px] leading-6"
            :class="verifyResult.ok
              ? 'border-emerald-200 bg-emerald-50/75 text-emerald-900 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-200'
              : 'border-rose-200 bg-rose-50/75 text-rose-900 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-200'"
            role="status"
          >
            {{ verifyResult.message }}
          </div>
        </div>

        <h3 class="mb-3.5 text-[18px] font-semibold text-slate-950 dark:text-slate-50">
          {{ t('docs.agentSetup.examplePromptsTitle') }}
        </h3>
        <div class="max-w-3xl space-y-3">
          <div
            v-for="(prompt, pIdx) in activeMobileAgent.examplePrompts"
            :key="pIdx"
            class="flex items-start justify-between gap-3 rounded-2xl border border-slate-200 bg-white px-4 py-3.5 dark:border-dark-700 dark:bg-dark-900/60 sm:px-5 sm:py-4"
          >
            <p class="text-[14.5px] leading-7 text-slate-700 dark:text-slate-200 sm:text-[15px]">{{ prompt }}</p>
            <button
              type="button"
              class="inline-flex min-h-10 min-w-10 shrink-0 items-center justify-center rounded-lg text-slate-500 hover:bg-slate-100 hover:text-slate-950 dark:text-slate-400 dark:hover:bg-dark-800 dark:hover:text-white"
              :aria-label="t('docs.agentSetup.copyValue')"
              @click="copyText(`mobile-prompt-${pIdx}`, prompt)"
            >
              <Icon :name="copiedId === `mobile-prompt-${pIdx}` ? 'check' : 'copy'" size="xs" />
            </button>
          </div>
        </div>

        <div v-if="activeMobileAgent.tips.length" class="mt-6 max-w-3xl rounded-2xl border border-blue-200/80 bg-blue-50/50 p-4.5 dark:border-blue-800/70 dark:bg-blue-500/10 sm:p-5">
          <h3 class="text-[15px] font-semibold text-blue-900 dark:text-blue-200">{{ t('docs.agentSetup.tipsTitle') }}</h3>
          <ul class="mt-2.5 list-disc space-y-2 pl-5 text-[14.5px] leading-7 text-blue-800 dark:text-blue-200/90 sm:text-[15px]">
            <li v-for="tip in activeMobileAgent.tips" :key="tip">{{ tip }}</li>
          </ul>
        </div>
      </section>

      <!-- Mobile Client FAQ -->
      <section v-if="activeMobileAgent.faq.length" id="agent-faq" class="mb-12 scroll-mt-36">
        <h2 class="mb-5 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[28px]">
          {{ t('docs.agentSetup.faqTitle') }}
        </h2>
        <div class="max-w-3xl space-y-3">
          <details
            v-for="item in activeMobileAgent.faq"
            :key="item.question"
            class="agent-details group rounded-2xl border border-slate-200 bg-white dark:border-dark-700 dark:bg-dark-900/50"
          >
            <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-4.5 py-4 text-[15.5px] font-medium text-slate-900 dark:text-slate-100 sm:px-5 sm:text-[16px]">
              <span>{{ item.question }}</span>
              <Icon name="chevronDown" size="sm" class="shrink-0 text-slate-400 transition-transform group-open:rotate-180" />
            </summary>
            <div class="border-t border-slate-100 px-4.5 py-4 text-[14.5px] leading-7 text-slate-600 dark:border-dark-800 dark:text-slate-300 sm:px-5 sm:text-[15px]">
              {{ item.answer }}
            </div>
          </details>
        </div>
      </section>

      <!-- Mobile Client Troubleshooting -->
      <section v-if="activeMobileAgent.troubleshooting.length" id="agent-troubleshooting" class="mb-12 scroll-mt-36">
        <h2 class="mb-5 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[28px]">
          {{ t('docs.agentSetup.detailTroubleshootingTitle') }}
        </h2>
        <div class="max-w-3xl space-y-3">
          <details
            v-for="item in activeMobileAgent.troubleshooting"
            :key="item.question"
            class="agent-details group rounded-2xl border border-slate-200 bg-white dark:border-dark-700 dark:bg-dark-900/50"
          >
            <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-4.5 py-4 text-[15.5px] font-medium text-slate-900 dark:text-slate-100 sm:px-5 sm:text-[16px]">
              <span>{{ item.question }}</span>
              <Icon name="chevronDown" size="sm" class="shrink-0 text-slate-400 transition-transform group-open:rotate-180" />
            </summary>
            <div class="border-t border-slate-100 px-4.5 py-4 text-[14.5px] leading-7 text-slate-600 dark:border-dark-800 dark:text-slate-300 sm:px-5 sm:text-[15px]">
              {{ item.answer }}
            </div>
          </details>
        </div>
      </section>

      <!-- Other Mobile Clients (strictly isolated from Desktop Agents) -->
      <section id="other-agents" class="mb-4 scroll-mt-36 border-t border-slate-200 pt-10 dark:border-dark-700">
        <h2 class="mb-6 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[28px]">
          {{ t('docs.agentSetup.mobileOtherAppsTitle') }}
        </h2>
        <div class="grid grid-cols-1 gap-4 sm:grid-cols-3" data-testid="mobile-other-agents-grid">
          <router-link
            v-for="other in otherMobileAgents"
            :key="other.id"
            :to="agentLocation(other.id)"
            class="agent-card-interactive group flex min-w-0 flex-col justify-between rounded-2xl border border-slate-200 bg-white p-5 dark:border-dark-700 dark:bg-dark-900/50"
          >
            <div class="min-w-0">
              <div class="flex min-w-0 items-center gap-3">
                <span class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-slate-200 bg-slate-50 dark:border-dark-700 dark:bg-dark-950">
                  <AgentBrandIcon :icon-key="other.iconKey" size="md" />
                </span>
                <div class="min-w-0">
                  <p class="truncate text-[16px] font-semibold text-slate-900 dark:text-slate-100">{{ other.name }}</p>
                  <p class="truncate text-xs text-slate-500 dark:text-slate-400">{{ other.platformsLabel }}</p>
                </div>
              </div>
              <p class="mt-3 line-clamp-2 text-[14px] leading-6 text-slate-500 dark:text-slate-400">{{ other.summary }}</p>
            </div>
            <span class="mt-4 inline-flex items-center gap-1.5 text-[14px] font-medium text-blue-600 dark:text-blue-400">
              <span>{{ t('docs.agentSetup.viewGuide') }}</span>
              <Icon name="arrowRight" size="xs" class="transition-transform group-hover:translate-x-0.5" />
            </span>
          </router-link>
        </div>

        <div class="mt-6 flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-slate-200/80 bg-slate-50/70 px-4.5 py-3.5 text-[13.5px] dark:border-dark-700 dark:bg-dark-900/60">
          <span class="text-slate-600 dark:text-slate-300">{{ t('docs.agentSetup.mobileSwitchToDesktopHint') }}</span>
          <router-link
            :to="{ path: '/docs', query: { page: 'agent-setup', device: 'desktop' } }"
            class="inline-flex items-center gap-1.5 font-medium text-blue-600 hover:underline dark:text-blue-400"
          >
            <span>{{ t('docs.agentSetup.mobileSwitchToDesktopLink') }}</span>
            <Icon name="arrowRight" size="xs" />
          </router-link>
        </div>
      </section>
    </template>

    <!-- ==================== DESKTOP AGENT DETAIL VIEW ==================== -->
    <template v-else-if="activeAgent">
      <div class="mb-7">
        <router-link
          :to="overviewLocation"
          data-testid="agent-back-all"
          class="inline-flex items-center gap-2 text-[15px] font-medium text-slate-500 transition hover:text-blue-600 dark:text-slate-400 dark:hover:text-blue-400"
        >
          <Icon name="arrowLeft" size="sm" />
          <span>{{ t('docs.agentSetup.allAgents') }}</span>
        </router-link>
      </div>

      <!-- Detail hero -->
      <header class="mb-10 border-b border-slate-200 pb-10 dark:border-dark-700" data-testid="agent-detail-header">
        <div class="flex flex-wrap items-start gap-5">
          <div class="flex h-14 w-14 shrink-0 items-center justify-center rounded-2xl border border-slate-200 bg-slate-50 dark:border-dark-700 dark:bg-dark-900">
            <AgentBrandIcon :icon-key="activeAgent.iconKey" :platform="activeAgent.platform" size="lg" />
          </div>
          <div class="min-w-0 flex-1">
            <h1 class="text-balance text-[34px] font-semibold leading-[1.14] tracking-[-0.03em] text-slate-950 dark:text-slate-50 sm:text-[42px]">
              {{ activeAgent.name }} + {{ siteName }}
            </h1>
            <p class="mt-4 max-w-2xl text-[17px] leading-[1.68] text-slate-600 dark:text-slate-300">
              {{ activeAgent.description }}
            </p>
          </div>
        </div>

        <!-- Primary Actions -->
        <div class="mt-7 flex flex-wrap items-center gap-3">
          <button
            v-if="isAuthenticated"
            type="button"
            data-testid="agent-detail-keys-cta"
            class="inline-flex h-10 items-center gap-2 rounded-xl bg-primary px-5 text-[14px] font-medium text-inverted shadow-xs transition hover:bg-primary/90"
            @click="openInPageCreateKey"
          >
            <Icon name="key" size="sm" />
            <span>{{ t('docs.agentSetup.goCreateKeyAndImport') }}</span>
          </button>
          <router-link
            v-else
            :to="keysActionPath"
            data-testid="agent-detail-keys-cta"
            class="inline-flex h-10 items-center gap-2 rounded-xl bg-primary px-5 text-[14px] font-medium text-inverted shadow-xs transition hover:bg-primary/90"
          >
            <Icon name="key" size="sm" />
            <span>{{ t('docs.agentSetup.signInForKey') }}</span>
          </router-link>
          <a
            v-if="activeAgent.ccSwitch.supported"
            :href="catalog.ccSwitchUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="inline-flex h-10 items-center gap-2 rounded-xl border border-slate-200 bg-white px-4 text-[14px] font-medium text-slate-800 transition hover:border-slate-300 hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-900 dark:text-slate-100 dark:hover:bg-dark-800"
          >
            <AgentBrandIcon icon-key="ccswitch" size="sm" />
            <span>{{ t('docs.agentSetup.downloadCcSwitch') }}</span>
            <Icon name="externalLink" size="xs" />
          </a>
          <a
            :href="MAGPIE_DOWNLOAD_URL"
            target="_blank"
            rel="noopener noreferrer"
            data-testid="agent-detail-download-magpie"
            class="inline-flex h-10 items-center gap-2 rounded-xl border border-slate-200 bg-white px-4 text-[14px] font-medium text-slate-800 transition hover:border-slate-300 hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-900 dark:text-slate-100 dark:hover:bg-dark-800"
          >
            <AgentBrandIcon icon-key="magpie" size="sm" />
            <span>{{ t('docs.agentSetup.downloadMagpie') }}</span>
            <Icon name="externalLink" size="xs" />
          </a>
          <a
            :href="activeAgent.officialDocsUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="inline-flex h-10 items-center gap-1.5 rounded-xl px-4 text-[14px] font-medium text-slate-600 transition hover:bg-slate-100 hover:text-slate-950 dark:text-slate-300 dark:hover:bg-dark-800 dark:hover:text-white"
          >
            <span>{{ t('docs.agentSetup.officialDocs') }}</span>
            <Icon name="externalLink" size="xs" />
          </a>
        </div>

        <div class="mt-4 flex flex-wrap items-center gap-x-6 gap-y-2 text-[14px] text-slate-500 dark:text-slate-400">
          <router-link
            v-if="isAuthenticated"
            to="/keys"
            data-testid="agent-detail-manage-keys"
            class="inline-flex items-center gap-1.5 transition hover:text-slate-950 dark:hover:text-white"
          >
            <Icon name="key" size="xs" />
            <span>{{ t('docs.agentSetup.manageAllKeys') }}</span>
          </router-link>
          <router-link to="/model-plaza" class="inline-flex items-center gap-1.5 transition hover:text-slate-950 dark:hover:text-white">
            <Icon name="grid" size="xs" />
            <span>{{ t('docs.agentSetup.browseModelPlaza') }}</span>
          </router-link>
          <router-link :to="usageActionPath" class="inline-flex items-center gap-1.5 transition hover:text-slate-950 dark:hover:text-white">
            <Icon name="chartBar" size="xs" />
            <span>{{ t('docs.agentSetup.openUsageRecords') }}</span>
          </router-link>
          <span class="font-mono text-xs text-slate-400 dark:text-slate-500">{{ activeAgent.protocolLabel }}</span>
        </div>
      </header>

      <!-- Site Quick Summary Strip -->
      <section
        class="mb-10 grid grid-cols-1 gap-4 rounded-3xl border border-slate-200 bg-slate-50/75 p-5 dark:border-dark-700 dark:bg-dark-900/70 md:grid-cols-3"
        :aria-label="t('docs.agentSetup.siteSummaryLabel')"
      >
        <div class="min-w-0 rounded-2xl border border-slate-200/90 bg-white p-4.5 dark:border-dark-700 dark:bg-dark-950/80">
          <span class="block text-xs font-medium text-slate-400 dark:text-slate-500">{{ t('docs.agentSetup.recommendedGroupLabel') }}</span>
          <p class="mt-2 text-[15px] font-semibold leading-6 text-slate-900 dark:text-slate-100">{{ activeAgent.siteGroupAdvice }}</p>
        </div>

        <div class="min-w-0 rounded-2xl border border-slate-200/90 bg-white p-4.5 dark:border-dark-700 dark:bg-dark-950/80">
          <span class="block text-xs font-medium text-slate-400 dark:text-slate-500">{{ t('docs.agentSetup.ccsAppSelectionLabel') }}</span>
          <p class="mt-2 font-mono text-[15px] font-semibold leading-6 text-slate-900 dark:text-slate-100">{{ activeAgent.ccSwitch.appLabel }}</p>
        </div>

        <div class="min-w-0 rounded-2xl border border-slate-200/90 bg-white p-4.5 dark:border-dark-700 dark:bg-dark-950/80">
          <div class="flex items-center justify-between gap-2">
            <span class="text-xs font-medium text-slate-400 dark:text-slate-500">{{ t('docs.agentSetup.recommendedBaseUrl') }}</span>
            <button
              type="button"
              data-testid="agent-copy-baseurl"
              class="inline-flex items-center gap-1 rounded-lg px-2.5 py-1 text-xs font-medium text-slate-600 transition hover:bg-slate-100 hover:text-slate-950 dark:text-slate-300 dark:hover:bg-dark-800 dark:hover:text-white"
              @click="copyText('agent-base-url', activeAgent.baseUrl)"
            >
              <Icon :name="copiedId === 'agent-base-url' ? 'check' : 'copy'" size="xs" />
              <span>{{ copiedId === 'agent-base-url' ? t('docs.copied') : t('docs.agentSetup.copyValue') }}</span>
            </button>
          </div>
          <code class="mt-2 block break-all font-mono text-[14px] font-semibold text-slate-900 dark:text-slate-100 sm:truncate">{{ activeAgent.baseUrl }}</code>
          <p class="mt-1.5 text-xs leading-5 text-slate-500 dark:text-slate-400">{{ activeAgent.baseUrlRule }}</p>
        </div>
      </section>

      <!-- Main Setup Section: Manual First (Default) + Compact CC Switch 1-Click Tab -->
      <section id="quick-start" class="mb-16 scroll-mt-36">
        <div class="mb-6 flex flex-wrap items-center justify-between gap-4">
          <h2 class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[28px]">
            {{ t('docs.agentSetup.quickStartTitle') }}
          </h2>

          <div
            class="inline-flex flex-wrap rounded-xl border border-slate-200 bg-slate-100/80 p-1 dark:border-dark-700 dark:bg-dark-900"
            role="tablist"
            :aria-label="t('docs.agentSetup.setupMethodLabel')"
          >
            <button
              type="button"
              role="tab"
              data-testid="setup-mode-manual"
              :aria-selected="setupMode === 'manual'"
              class="inline-flex h-9 items-center gap-1.5 rounded-lg px-3.5 text-[13.5px] font-medium transition"
              :class="setupMode === 'manual'
                ? 'bg-white text-slate-950 shadow-xs dark:bg-dark-800 dark:text-white'
                : 'text-slate-600 hover:text-slate-950 dark:text-slate-300 dark:hover:text-white'"
              @click="setupMode = 'manual'"
            >
              <Icon name="terminal" size="xs" />
              <span>{{ t('docs.agentSetup.modeManual') }}</span>
            </button>
            <button
              v-if="activeAgent.ccSwitch.supported"
              type="button"
              role="tab"
              data-testid="setup-mode-ccswitch"
              :aria-selected="setupMode === 'ccswitch'"
              class="inline-flex h-9 items-center gap-1.5 rounded-lg px-3.5 text-[13.5px] font-medium transition"
              :class="setupMode === 'ccswitch'
                ? 'bg-white text-slate-950 shadow-xs dark:bg-dark-800 dark:text-white'
                : 'text-slate-600 hover:text-slate-950 dark:text-slate-300 dark:hover:text-white'"
              @click="setupMode = 'ccswitch'"
            >
              <AgentBrandIcon icon-key="ccswitch" size="sm" inherit-color />
              <span>{{ t('docs.agentSetup.modeCcSwitchShort') }}</span>
            </button>
            <button
              type="button"
              role="tab"
              data-testid="setup-mode-magpie"
              :aria-selected="setupMode === 'magpie'"
              class="inline-flex h-9 items-center gap-1.5 rounded-lg px-3.5 text-[13.5px] font-medium transition"
              :class="setupMode === 'magpie'
                ? 'bg-white text-slate-950 shadow-xs dark:bg-dark-800 dark:text-white'
                : 'text-slate-600 hover:text-slate-950 dark:text-slate-300 dark:hover:text-white'"
              @click="setupMode = 'magpie'"
            >
              <AgentBrandIcon icon-key="magpie" size="sm" inherit-color />
              <span>{{ t('docs.agentSetup.modeMagpieShort') }}</span>
            </button>
          </div>
        </div>

        <!-- Global Beginner-Proof API Key Bar: auto-fills every field, snippet, verify command & CCS import -->
        <DocsApiKeyBar
          ref="keyBarRef"
          v-model="liveApiKey"
          v-model:masked="maskKeyDisplay"
          class="mb-7 max-w-3xl"
          :origin="catalog.origin"
          :is-authenticated="isAuthenticated"
          :agent-id="activeAgent.id"
          :device="deviceQueryParam"
          :site-name="siteName"
          :preferred-platform="activeAgent.platform"
          :default-key-name="`${activeAgent.name} Key`"
          :default-ccs-app="activeAgent.ccSwitch.appIds[0]"
          :allowed-ccs-apps="activeAgent.ccSwitch.appIds"
          @models-loaded="onModelsLoaded"
          @key-meta="onKeyMeta"
          @ccs-import-opened="clearPendingCcsImport"
          @ccs-import-cancelled="clearPendingCcsImport"
          @ccs-imported="onCcsImported"
          @key-flow-settled="flushPendingCcsImport"
        />

        <!-- Mode A (DEFAULT): Manual / In-App Setup with Per-Field Copyable Param Cards & Auto-Filled Snippets -->
        <div v-if="setupMode === 'manual' || (setupMode === 'ccswitch' && !activeAgent.ccSwitch.supported)" data-testid="agent-manual-panel" class="space-y-7">
          <!-- OS + Model controls -->
          <div class="flex max-w-3xl flex-wrap items-start justify-between gap-5 rounded-xl border border-slate-200/80 bg-white p-5 shadow-(--app-shadow-card) dark:border-dark-700/80 dark:bg-dark-900">
            <div>
              <div class="flex items-center gap-2">
                <span class="text-xs font-medium text-slate-500 dark:text-slate-400">{{ t('docs.agentSetup.shellSelector') }}</span>
                <span v-if="osAutoDetected" class="rounded-md bg-slate-100 px-2 py-0.5 text-[10.5px] text-slate-600 dark:bg-dark-800 dark:text-slate-400">
                  {{ t('docs.agentSetup.beginnerOsAutoHint') }}
                </span>
              </div>
              <div class="mt-2 inline-flex flex-wrap gap-1 rounded-xl border border-slate-200 bg-slate-50 p-1 dark:border-dark-700 dark:bg-dark-950" role="group" :aria-label="t('docs.agentSetup.shellSelector')">
                <button
                  v-for="os in shellOptions"
                  :key="os.id"
                  type="button"
                  :data-testid="`agent-os-${os.id}`"
                  :aria-pressed="selectedOs === os.id"
                  class="rounded-lg px-3 py-1.5 text-[13px] font-medium transition"
                  :class="selectedOs === os.id
                    ? 'bg-primary text-inverted shadow-xs'
                    : 'text-slate-600 hover:text-slate-900 dark:text-slate-300 dark:hover:text-white'"
                  @click="selectOs(os.id)"
                >
                  {{ os.label }}
                </button>
              </div>
            </div>

            <div class="min-w-[260px] flex-1">
              <label for="agent-model-input" class="block text-xs font-medium text-slate-500 dark:text-slate-400">
                {{ t('docs.agentSetup.modelSelector') }}
              </label>
              <div class="mt-2 space-y-2">
                <input
                  id="agent-model-input"
                  v-model="customModel"
                  data-testid="agent-model-input"
                  type="text"
                  name="agent-model-override"
                  autocomplete="off"
                  autocorrect="off"
                  autocapitalize="off"
                  spellcheck="false"
                  data-lpignore="true"
                  data-1p-ignore="true"
                  data-form-type="other"
                  :placeholder="activeAgent.defaultModel"
                  class="h-10 w-full rounded-xl border border-slate-200 bg-slate-50/70 px-3.5 font-mono text-[13px] text-slate-800 outline-hidden transition focus:border-primary focus:bg-white focus:ring-2 focus:ring-primary/20 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-100"
                />
                <div class="flex flex-wrap items-center gap-1.5">
                  <button
                    v-for="preset in displayedModelPresets"
                    :key="preset"
                    type="button"
                    class="rounded-lg border px-2.5 py-1.5 font-mono text-xs transition"
                    :class="effectiveModel === preset
                      ? 'border-primary bg-primary/10 text-primary'
                      : 'border-slate-200 bg-white text-slate-600 hover:border-slate-300 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-300'"
                    @click="customModel = preset"
                  >
                    {{ preset }}
                  </button>
                </div>
              </div>
              <p class="mt-2 text-xs text-slate-500 dark:text-slate-400">
                {{ t('docs.agentSetup.beginnerModelHint') }}
              </p>
            </div>
          </div>

          <ol class="ml-3.5 space-y-9 border-l border-slate-200 pl-7 dark:border-dark-700">
            <li v-for="(step, idx) in activeAgent.manualSteps" :key="step.title" class="relative">
              <span class="absolute -left-[42.5px] top-0.5 flex h-7 w-7 items-center justify-center rounded-full border border-slate-300 bg-white font-mono text-xs font-semibold text-slate-700 dark:border-dark-600 dark:bg-dark-900 dark:text-slate-200">
                {{ idx + 1 }}
              </span>
              <h3 class="text-[19px] font-semibold tracking-[-0.015em] text-slate-950 dark:text-slate-50">{{ step.title }}</h3>
              <p class="mt-2 max-w-2xl text-[15px] leading-7 text-slate-600 dark:text-slate-300">{{ step.description }}</p>

              <!-- Structured GUI Form Parameter Cards (Per-Row Copy, Zero Useless Whole-Block "Copy Code") -->
              <div
                v-for="(card, cIdx) in step.paramCards ?? []"
                :key="`${idx}-card-${cIdx}-${card.title}`"
                :data-testid="`agent-param-card-${idx}-${cIdx}`"
                class="mt-4 max-w-3xl overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xs dark:border-dark-700 dark:bg-dark-900/75"
              >
                <div class="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 bg-slate-50/85 px-4.5 py-3 dark:border-dark-700 dark:bg-dark-900">
                  <span class="text-[14px] font-semibold text-slate-900 dark:text-slate-100">{{ card.title }}</span>
                  <span
                    v-if="card.badge"
                    class="rounded-md bg-primary/10 px-2 py-0.5 text-xs font-medium text-primary"
                  >
                    {{ card.badge }}
                  </span>
                </div>

                <div class="divide-y divide-slate-100 dark:divide-dark-800">
                  <div
                    v-for="(row, rIdx) in card.rows"
                    :key="`${cIdx}-row-${rIdx}-${row.label}`"
                    class="flex flex-col gap-2 px-4.5 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4"
                  >
                    <div class="min-w-[165px] shrink-0">
                      <span class="text-[13.5px] font-medium text-slate-600 dark:text-slate-300">{{ row.label }}</span>
                      <p v-if="row.hint" class="mt-0.5 text-xs text-slate-400 dark:text-slate-500">{{ row.hint }}</p>
                    </div>

                    <!-- Special API Key row: never ask beginners to manually edit YOUR_API_KEY -->
                    <template v-if="row.kind === 'apiKey'">
                      <div v-if="hasLiveKey" class="flex min-w-0 flex-1 items-center justify-between gap-3">
                        <div class="flex min-w-0 items-center gap-2">
                          <span class="h-2 w-2 shrink-0 rounded-full bg-emerald-500" aria-hidden="true" />
                          <code
                            :data-testid="`param-apikey-value-${idx}-${cIdx}-${rIdx}`"
                            class="min-w-0 truncate font-mono text-[13.5px] font-medium text-slate-900 dark:text-slate-100"
                          >{{ displayApiKey }}</code>
                          <span class="hidden shrink-0 rounded-md bg-emerald-50 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300 sm:inline">
                            {{ t('docs.agentSetup.paramKeyAutoFilled') }}
                          </span>
                        </div>
                        <button
                          type="button"
                          :data-testid="`agent-copy-param-${idx}-${cIdx}-${rIdx}`"
                          class="inline-flex shrink-0 items-center gap-1.5 rounded-lg border border-slate-200 bg-slate-50 px-3 py-1.5 text-xs font-medium text-slate-700 transition hover:border-primary/40 hover:bg-primary/10 hover:text-primary dark:border-dark-600 dark:bg-dark-800 dark:text-slate-200"
                          @click="copyText(`param-${idx}-${cIdx}-${rIdx}`, liveApiKey.trim())"
                        >
                          <Icon :name="copiedId === `param-${idx}-${cIdx}-${rIdx}` ? 'check' : 'copy'" size="xs" />
                          <span>{{ copiedId === `param-${idx}-${cIdx}-${rIdx}` ? t('docs.copied') : t('docs.agentSetup.copyValue') }}</span>
                        </button>
                      </div>

                      <div v-else class="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-2.5">
                        <span class="text-xs text-slate-500 dark:text-slate-400">
                          {{ t('docs.agentSetup.paramKeyMissingHint') }}
                        </span>
                        <button
                          type="button"
                          :data-testid="`param-fill-key-btn-${idx}-${cIdx}-${rIdx}`"
                          class="inline-flex shrink-0 items-center gap-1.5 rounded-lg bg-primary/10 px-3 py-1.5 text-xs font-medium text-primary transition hover:bg-primary/15"
                          @click="requestFillKey"
                        >
                          <Icon name="key" size="xs" />
                          <span>{{ t('docs.agentSetup.paramKeyMissingBtn') }}</span>
                        </button>
                      </div>
                    </template>

                    <!-- Dropdown / non-copyable selection row -->
                    <template v-else-if="row.kind === 'select' || !row.copyable">
                      <div class="flex min-w-0 flex-1 items-center justify-between gap-3">
                        <code class="min-w-0 truncate rounded-lg bg-slate-100 px-2.5 py-1 font-mono text-[13px] font-medium text-slate-900 dark:bg-dark-800 dark:text-slate-100">
                          {{ row.value }}
                        </code>
                        <span class="shrink-0 rounded-md bg-slate-100 px-2.5 py-1 text-[11px] font-medium text-slate-500 dark:bg-dark-800 dark:text-slate-400">
                          {{ t('docs.agentSetup.paramSelectHint') }}
                        </span>
                      </div>
                    </template>

                    <!-- Individual copyable parameter row (URL / Model ID / etc.) -->
                    <template v-else>
                      <div class="flex min-w-0 flex-1 items-center justify-between gap-3">
                        <code class="min-w-0 truncate font-mono text-[13.5px] font-medium text-slate-900 dark:text-slate-100">
                          {{ row.value }}
                        </code>
                        <button
                          type="button"
                          :data-testid="`agent-copy-param-${idx}-${cIdx}-${rIdx}`"
                          class="inline-flex shrink-0 items-center gap-1.5 rounded-lg border border-slate-200 bg-slate-50 px-3 py-1.5 text-xs font-medium text-slate-700 transition hover:border-primary/40 hover:bg-primary/10 hover:text-primary dark:border-dark-600 dark:bg-dark-800 dark:text-slate-200"
                          @click="copyText(`param-${idx}-${cIdx}-${rIdx}`, row.value)"
                        >
                          <Icon :name="copiedId === `param-${idx}-${cIdx}-${rIdx}` ? 'check' : 'copy'" size="xs" />
                          <span>{{ copiedId === `param-${idx}-${cIdx}-${rIdx}` ? t('docs.copied') : t('docs.agentSetup.copyValue') }}</span>
                        </button>
                      </div>
                    </template>
                  </div>
                </div>

                <p v-if="card.note" class="border-t border-slate-200 bg-slate-50/60 px-4.5 py-3 text-[13px] leading-6 text-slate-500 dark:border-dark-700 dark:bg-dark-900/60 dark:text-slate-400">
                  {{ card.note }}
                </p>
              </div>

              <!-- Real Pasteable Code / Config Snippets (JSON, TOML, Shell commands) -->
              <div
                v-for="(snippet, sIdx) in stepSnippets(step)"
                :key="`${idx}-${sIdx}-${snippet.label}`"
                class="mt-4 max-w-3xl overflow-hidden rounded-2xl border border-slate-200 bg-[#f8f9fb] dark:border-dark-700 dark:bg-dark-900"
              >
                <div class="flex items-center justify-between gap-2 border-b border-slate-200 px-4 py-2.5 dark:border-dark-700">
                  <span class="min-w-0 truncate font-mono text-xs text-slate-600 dark:text-slate-300">{{ snippet.path || snippet.label }}</span>
                  <button
                    type="button"
                    :data-testid="`agent-copy-step-${idx}-${sIdx}`"
                    class="inline-flex shrink-0 items-center gap-1.5 rounded-lg px-3 py-1 text-xs font-medium text-slate-600 hover:bg-white hover:text-slate-950 dark:text-slate-300 dark:hover:bg-dark-800 dark:hover:text-white"
                    @click="copyText(`manual-${idx}-${sIdx}`, rawSnippetCode(idx, sIdx, snippet.code))"
                  >
                    <Icon :name="copiedId === `manual-${idx}-${sIdx}` ? 'check' : 'copy'" size="xs" />
                    <span>{{ copiedId === `manual-${idx}-${sIdx}` ? t('docs.copied') : snippetCopyLabel(snippet) }}</span>
                  </button>
                </div>

                <!-- Gentle inline reminder if snippet still has unfilled API key placeholder -->
                <div
                  v-if="!hasLiveKey && snippet.code.includes('YOUR_API_KEY')"
                  class="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200/80 bg-slate-100/80 px-4 py-2 text-xs text-slate-700 dark:border-dark-700 dark:bg-dark-800/70 dark:text-slate-200"
                >
                  <span>{{ t('docs.agentSetup.snippetKeyWarning') }}</span>
                  <button
                    type="button"
                    class="inline-flex shrink-0 items-center gap-1 rounded-lg bg-primary px-3 py-1 text-[11.5px] font-medium text-inverted transition hover:bg-primary/90"
                    @click="requestFillKey"
                  >
                    <Icon name="key" size="xs" />
                    <span>{{ t('docs.agentSetup.snippetFillKeyBtn') }}</span>
                  </button>
                </div>

                <pre class="overflow-x-auto p-5 font-mono text-[13.5px] leading-7 text-slate-800 dark:text-slate-200"><code><template v-for="(seg, segIdx) in splitCodeForHighlight(snippet.code)" :key="segIdx"><button v-if="seg.isPlaceholder" type="button" class="mx-0.5 inline rounded bg-primary/12 px-1.5 py-0.5 font-mono text-[12.5px] font-semibold text-primary underline decoration-primary/50 underline-offset-2 transition hover:bg-primary/20" @click="requestFillKey">{{ seg.text }}</button><template v-else>{{ seg.text }}</template></template></code></pre>
                <p v-if="snippet.note" class="border-t border-slate-200 px-5 py-3 text-[13px] leading-6 text-slate-500 dark:border-dark-700 dark:text-slate-400">
                  {{ snippet.note }}
                </p>
              </div>
            </li>
          </ol>
        </div>

        <!-- Mode C: Magpie 1-Click Panel for this Agent -->
        <div v-else-if="setupMode === 'magpie'" data-testid="agent-magpie-panel" class="max-w-3xl space-y-6">
          <div class="rounded-2xl border border-slate-200 bg-white p-5 shadow-2xs dark:border-dark-700 dark:bg-dark-900/75">
            <div class="flex flex-wrap items-start justify-between gap-4">
              <div class="min-w-0 flex-1">
                <div class="flex items-center gap-2.5">
                  <AgentBrandIcon icon-key="magpie" size="sm" />
                  <h3 class="text-[18px] font-semibold text-slate-950 dark:text-slate-50">
                    {{ t('docs.agentSetup.magpieDetailTitle', { agent: activeAgent.name }) }}
                  </h3>
                </div>
                <p class="mt-1.5 text-[14.5px] leading-6 text-slate-600 dark:text-slate-300">
                  {{ t('docs.agentSetup.magpieDetailDesc', { siteName, agent: activeAgent.name }) }}
                </p>
              </div>
            </div>

            <div class="mt-5 flex flex-wrap items-center gap-3">
              <a
                v-if="hasLiveKey && magpieLinks.appUrl"
                :href="magpieLinks.appUrl"
                data-testid="agent-direct-magpie-import"
                class="inline-flex h-10 items-center gap-2 rounded-full bg-inverted px-5 text-[14px] font-medium text-inverted shadow-xs transition hover:opacity-90"
                @click="onMagpieDeeplinkClick(magpieLinks.appUrl, magpieLinks.webUrl)"
              >
                <AgentBrandIcon icon-key="magpie" size="sm" />
                <span>{{ t('connectHub.magpie.importBtn') }}</span>
              </a>
              <template v-else>
                <button
                  type="button"
                  data-testid="agent-direct-magpie-fill-key"
                  class="inline-flex h-10 items-center gap-2 rounded-full bg-inverted px-5 text-[14px] font-medium text-inverted shadow-xs transition hover:opacity-90"
                  @click="requestFillKey"
                >
                  <Icon name="key" size="xs" />
                  <span>{{ t('docs.agentSetup.magpieNeedKeyBtn') }}</span>
                </button>
                <a
                  v-if="magpieLinksNoKey.appUrl"
                  :href="magpieLinksNoKey.appUrl"
                  data-testid="agent-direct-magpie-nokey"
                  class="inline-flex h-10 items-center gap-1.5 rounded-xl border border-slate-200 bg-white px-4 text-[13.5px] font-medium text-slate-700 transition hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-200 dark:hover:bg-dark-800"
                  @click="onMagpieDeeplinkClick(magpieLinksNoKey.appUrl, magpieLinksNoKey.webUrl)"
                >
                  <span>{{ t('connectHub.magpie.importWithoutKeyBtn') }}</span>
                </a>
              </template>
              <a
                :href="MAGPIE_DOWNLOAD_URL"
                target="_blank"
                rel="noopener noreferrer"
                class="inline-flex h-10 items-center gap-1.5 rounded-xl border border-slate-200 bg-white px-4 text-[13.5px] font-medium text-slate-700 transition hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-200 dark:hover:bg-dark-800"
              >
                <span>{{ t('docs.agentSetup.downloadMagpie') }}</span>
                <Icon name="externalLink" size="xs" />
              </a>
            </div>

            <div
              v-if="magpieFallback"
              data-testid="docs-magpie-fallback"
              class="mt-4 space-y-2.5 rounded-xl border border-primary/25 bg-primary/8 p-3.5 text-xs text-slate-700 dark:text-slate-200"
            >
              <p class="leading-5">{{ t('connectHub.magpie.fallbackHint') }}</p>
              <div class="flex flex-wrap items-center gap-2">
                <a
                  :href="magpieFallback.appUrl"
                  class="inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 text-xs font-medium text-slate-900 transition hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-100 dark:hover:bg-dark-800"
                  @click="onMagpieDeeplinkClick(magpieFallback.appUrl, magpieFallback.webUrl)"
                >
                  <span>{{ t('connectHub.magpie.retryOpen') }}</span>
                </a>
                <button
                  type="button"
                  class="inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 text-xs font-medium text-slate-700 transition hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-200 dark:hover:bg-dark-800"
                  @click="copyText('docs-magpie-deeplink', magpieFallback.appUrl)"
                >
                  <Icon :name="copiedId === 'docs-magpie-deeplink' ? 'check' : 'copy'" size="xs" />
                  <span>{{ copiedId === 'docs-magpie-deeplink' ? t('connectHub.magpie.deeplinkCopied') : t('connectHub.magpie.copyDeeplink') }}</span>
                </button>
                <a
                  v-if="magpieFallback.webUrl"
                  :href="magpieFallback.webUrl"
                  target="_blank"
                  rel="noopener noreferrer"
                  class="inline-flex min-h-8 items-center gap-1 rounded-lg border border-slate-200 bg-white px-3 text-xs font-medium text-slate-700 transition hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-200 dark:hover:bg-dark-800"
                >
                  <span>{{ t('connectHub.magpie.openWebImport') }}</span>
                  <Icon name="externalLink" size="xs" />
                </a>
              </div>
            </div>
          </div>

          <!-- Launch Command -->
          <div class="overflow-hidden rounded-2xl border border-slate-200 bg-[#f8f9fb] dark:border-dark-700 dark:bg-dark-900">
            <div class="flex items-center justify-between border-b border-slate-200 px-4 py-2.5 dark:border-dark-700">
              <span class="font-mono text-xs text-slate-500">{{ t('docs.agentSetup.launchCommandLabel') }}</span>
              <button
                type="button"
                class="inline-flex items-center gap-1.5 rounded-lg px-3 py-1 text-xs font-medium text-slate-600 hover:bg-white hover:text-slate-950 dark:text-slate-300 dark:hover:bg-dark-800 dark:hover:text-white"
                @click="copyText('magpie-launch', activeAgent.launchCommand)"
              >
                <Icon :name="copiedId === 'magpie-launch' ? 'check' : 'copy'" size="xs" />
                <span>{{ copiedId === 'magpie-launch' ? t('docs.copied') : t('docs.agentSetup.copyCommand') }}</span>
              </button>
            </div>
            <pre class="overflow-x-auto p-4.5 font-mono text-[13.5px] leading-7 text-slate-800 dark:text-slate-200"><code>{{ activeAgent.launchCommand }}</code></pre>
          </div>
        </div>

        <!-- Mode B (SECONDARY): Compact Agent-Specific CC Switch 1-Click Panel (No Duplication with Overview) -->
        <div v-else data-testid="agent-ccswitch-panel" class="max-w-3xl space-y-6">
          <div class="rounded-2xl border border-slate-200 bg-white p-5 shadow-2xs dark:border-dark-700 dark:bg-dark-900/75">
            <div class="flex flex-wrap items-start justify-between gap-4">
              <div class="min-w-0 flex-1">
                <h3 class="text-[18px] font-semibold text-slate-950 dark:text-slate-50">
                  {{ t('docs.agentSetup.ccsCompactTitle', { agent: activeAgent.name }) }}
                </h3>
                <p class="mt-1.5 text-[14.5px] leading-6 text-slate-600 dark:text-slate-300">
                  {{ activeAgent.ccSwitch.installNote }}
                </p>
                <p class="mt-1.5 text-[13.5px] leading-6 text-slate-500 dark:text-slate-400">
                  {{ t('docs.agentSetup.ccsCompactDesc') }}
                </p>
              </div>
            </div>

            <div class="mt-5 flex flex-wrap items-center gap-3">
              <button
                type="button"
                data-testid="agent-direct-ccs-import"
                class="inline-flex h-10 items-center gap-2 rounded-xl bg-primary px-5 text-[14px] font-medium text-inverted shadow-xs transition hover:bg-primary/90"
                @click="triggerDirectCcsImport"
              >
                <Icon name="bolt" size="xs" />
                <span>{{ hasLiveKey ? t('docs.agentSetup.ccsDirectImportBtn') : t('docs.agentSetup.ccsDirectImportNeedKeyBtn') }}</span>
              </button>
              <router-link
                :to="{
                  path: '/docs',
                  query: deviceQueryParam ? { page: 'agent-setup', device: deviceQueryParam } : { page: 'agent-setup' },
                  hash: '#site-ccswitch-workflow',
                }"
                class="inline-flex h-10 items-center gap-1.5 rounded-xl border border-slate-200 bg-white px-4 text-[13.5px] font-medium text-slate-700 transition hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-200 dark:hover:bg-dark-800"
              >
                <span>{{ t('docs.agentSetup.ccsViewFullWalkthrough') }}</span>
                <Icon name="arrowRight" size="xs" />
              </router-link>
            </div>

            <p v-if="ccsImportFeedback" class="mt-3 text-xs font-medium text-emerald-700 dark:text-emerald-400" role="status">
              {{ ccsImportFeedback }}
            </p>
          </div>

          <!-- Interactive CC Switch Preview focused on this specific agent -->
          <CcSwitchInteractiveDemo
            :origin="catalog.origin"
            :site-name="siteName"
            :active-step="hasLiveKey ? (importedToCcs ? 3 : 2) : 1"
            :focus-agent-id="activeAgent.id"
            :masked-key-preview="maskedKeyForDemo"
            :has-live-key="hasLiveKey"
            :imported-to-ccs="importedToCcs"
            :guided-mode="false"
            @request-create-key="handleDemoCreateKey"
            @request-import-ccs="handleDemoImportCcs"
            @provider-activated="onProviderActivated"
          />

          <!-- Launch Command -->
          <div class="overflow-hidden rounded-2xl border border-slate-200 bg-[#f8f9fb] dark:border-dark-700 dark:bg-dark-900">
            <div class="flex items-center justify-between border-b border-slate-200 px-4 py-2.5 dark:border-dark-700">
              <span class="font-mono text-xs text-slate-500">{{ t('docs.agentSetup.launchCommandLabel') }}</span>
              <button
                type="button"
                class="inline-flex items-center gap-1.5 rounded-lg px-3 py-1 text-xs font-medium text-slate-600 hover:bg-white hover:text-slate-950 dark:text-slate-300 dark:hover:bg-dark-800 dark:hover:text-white"
                @click="copyText('ccs-launch', activeAgent.launchCommand)"
              >
                <Icon :name="copiedId === 'ccs-launch' ? 'check' : 'copy'" size="xs" />
                <span>{{ copiedId === 'ccs-launch' ? t('docs.copied') : t('docs.agentSetup.copyCommand') }}</span>
              </button>
            </div>
            <pre class="overflow-x-auto p-4.5 font-mono text-[13.5px] leading-7 text-slate-800 dark:text-slate-200"><code>{{ activeAgent.launchCommand }}</code></pre>
          </div>

          <!-- Collapsible fallback if user needs manual fields in CC Switch -->
          <details class="agent-details group rounded-2xl border border-slate-200 bg-white dark:border-dark-700 dark:bg-dark-900/50">
            <summary class="flex cursor-pointer list-none items-center justify-between gap-3 px-5 py-3.5 text-[14px] font-medium text-slate-700 dark:text-slate-200">
              <span>{{ t('docs.agentSetup.ccsManualFieldsToggle') }}</span>
              <Icon name="chevronDown" size="sm" class="shrink-0 text-slate-400 transition-transform group-open:rotate-180" />
            </summary>
            <div class="divide-y divide-slate-200 border-t border-slate-200 dark:divide-dark-700 dark:border-dark-700">
              <div
                v-for="row in ccSwitchFieldRows"
                :key="row.key"
                class="flex flex-wrap items-center justify-between gap-3 px-4.5 py-3 text-[13.5px]"
              >
                <span class="w-32 shrink-0 font-medium text-slate-600 dark:text-slate-300">{{ row.label }}</span>
                <template v-if="row.key === 'key' && !hasLiveKey">
                  <button
                    type="button"
                    class="inline-flex items-center gap-1.5 rounded-lg bg-primary/10 px-3 py-1 text-xs font-medium text-primary transition hover:bg-primary/15"
                    @click="requestFillKey"
                  >
                    <Icon name="key" size="xs" />
                    <span>{{ t('docs.agentSetup.paramKeyMissingBtn') }}</span>
                  </button>
                </template>
                <template v-else>
                  <code class="min-w-0 flex-1 truncate font-mono text-[13px] text-slate-900 dark:text-slate-100">{{ row.value }}</code>
                  <button
                    v-if="row.copyable"
                    type="button"
                    class="inline-flex shrink-0 items-center gap-1 rounded-lg px-2.5 py-1 text-xs text-slate-500 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-dark-800 dark:hover:text-white"
                    :aria-label="t('docs.agentSetup.copyValue')"
                    @click="copyText(`ccs-field-${row.key}`, row.key === 'key' ? liveApiKey.trim() : row.value)"
                  >
                    <Icon :name="copiedId === `ccs-field-${row.key}` ? 'check' : 'copy'" size="xs" />
                    <span>{{ copiedId === `ccs-field-${row.key}` ? t('docs.copied') : t('docs.agentSetup.copyValue') }}</span>
                  </button>
                </template>
              </div>
            </div>
          </details>
        </div>
      </section>

      <!-- Verify & Example Prompts -->
      <section id="verify-connection" class="mb-16 scroll-mt-36">
        <h2 class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[28px]">
          {{ t('docs.agentSetup.verifyTitle') }}
        </h2>
        <p class="mt-2.5 max-w-2xl text-[15px] leading-7 text-slate-600 dark:text-slate-300">
          {{ t('docs.agentSetup.verifyDesc') }}
        </p>

        <!-- Beginner-Friendly 1-Click In-Browser Connectivity Test -->
        <div
          data-testid="agent-browser-verify"
          class="mt-5 mb-6 max-w-3xl rounded-xl border border-slate-200/80 bg-white p-5 shadow-(--app-shadow-card) dark:border-dark-700/80 dark:bg-dark-900"
        >
          <div class="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
            <div class="min-w-0 flex-1">
              <h3 class="text-[15px] font-semibold text-slate-950 dark:text-slate-50">
                {{ t('docs.agentSetup.verifyBrowserTestTitle') }}
              </h3>
              <p class="mt-1 text-[13.5px] leading-6 text-slate-600 dark:text-slate-300">
                {{ t('docs.agentSetup.verifyBrowserTestDesc') }}
              </p>
            </div>
            <button
              type="button"
              data-testid="agent-browser-verify-btn"
              :disabled="verifyRunning"
              class="inline-flex h-10 w-full shrink-0 items-center justify-center gap-2 rounded-xl px-4 text-[13.5px] font-medium transition disabled:opacity-60 sm:w-auto"
              :class="hasLiveKey
                ? 'bg-primary text-inverted shadow-xs hover:bg-primary/90'
                : 'border border-slate-200 bg-slate-50 text-slate-800 hover:bg-slate-100 dark:border-dark-700 dark:bg-dark-800 dark:text-slate-100 dark:hover:bg-dark-700'"
              @click="hasLiveKey ? runBrowserConnectivityTest() : requestFillKey()"
            >
              <Icon :name="verifyRunning ? 'refresh' : hasLiveKey ? 'play' : 'key'" size="xs" :class="{ 'animate-spin': verifyRunning }" />
              <span>
                {{ verifyRunning ? t('docs.agentSetup.verifyBrowserTesting') : hasLiveKey ? t('docs.agentSetup.verifyBrowserTestBtn') : t('docs.agentSetup.verifyBrowserTestNeedKey') }}
              </span>
            </button>
          </div>

          <div
            v-if="verifyResult"
            data-testid="agent-browser-verify-result"
            class="mt-4 rounded-xl border px-4 py-3 text-[13.5px] leading-6"
            :class="verifyResult.ok
              ? 'border-emerald-200 bg-emerald-50/75 text-emerald-900 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-200'
              : 'border-rose-200 bg-rose-50/75 text-rose-900 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-200'"
            role="status"
          >
            {{ verifyResult.message }}
          </div>
        </div>

        <!-- Optional Terminal Verify Command (Cleanly Wrapped, Auto-Filled Key) -->
        <div v-if="activeVerifyCommand" class="mb-8 max-w-3xl">
          <p class="mb-2.5 text-xs font-medium text-slate-500 dark:text-slate-400">
            {{ t('docs.agentSetup.verifyTerminalFallbackLabel') }}
          </p>
          <div class="overflow-hidden rounded-2xl border border-slate-200 bg-[#f8f9fb] dark:border-dark-700 dark:bg-dark-900">
            <div class="flex items-center justify-between gap-2 border-b border-slate-200 px-4 py-2.5 dark:border-dark-700">
              <span class="font-mono text-xs text-slate-500">{{ currentOsLabel }}</span>
              <button
                type="button"
                data-testid="agent-copy-verify"
                class="inline-flex items-center gap-1.5 rounded-lg px-3 py-1 text-xs font-medium text-slate-600 hover:bg-white hover:text-slate-950 dark:text-slate-300 dark:hover:bg-dark-800 dark:hover:text-white"
                @click="copyText('agent-verify', rawVerifyCommand)"
              >
                <Icon :name="copiedId === 'agent-verify' ? 'check' : 'copy'" size="xs" />
                <span>{{ copiedId === 'agent-verify' ? t('docs.copied') : t('docs.agentSetup.copyCommand') }}</span>
              </button>
            </div>
            <div
              v-if="!hasLiveKey && activeVerifyCommand.includes('YOUR_API_KEY')"
              class="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200/80 bg-slate-100/80 px-4 py-2 text-xs text-slate-700 dark:border-dark-700 dark:bg-dark-800/70 dark:text-slate-200"
            >
              <span>{{ t('docs.agentSetup.snippetKeyWarning') }}</span>
              <button
                type="button"
                class="inline-flex shrink-0 items-center gap-1 rounded-lg bg-primary px-3 py-1 text-[11.5px] font-medium text-inverted transition hover:bg-primary/90"
                @click="requestFillKey"
              >
                <Icon name="key" size="xs" />
                <span>{{ t('docs.agentSetup.snippetFillKeyBtn') }}</span>
              </button>
            </div>
            <pre class="whitespace-pre-wrap break-all p-5 font-mono text-[13.5px] leading-7 text-slate-800 dark:text-slate-200"><code><template v-for="(seg, segIdx) in splitCodeForHighlight(activeVerifyCommand)" :key="segIdx"><button v-if="seg.isPlaceholder" type="button" class="mx-0.5 inline rounded bg-primary/12 px-1.5 py-0.5 font-mono text-[12.5px] font-semibold text-primary underline decoration-primary/50 underline-offset-2 transition hover:bg-primary/20" @click="requestFillKey">{{ seg.text }}</button><template v-else>{{ seg.text }}</template></template></code></pre>
          </div>
        </div>

        <h3 class="mb-3.5 text-[18px] font-semibold text-slate-950 dark:text-slate-50">
          {{ t('docs.agentSetup.examplePromptsTitle') }}
        </h3>
        <div class="max-w-3xl space-y-3">
          <div
            v-for="(prompt, pIdx) in activeAgent.examplePrompts"
            :key="pIdx"
            class="flex items-start justify-between gap-4 rounded-2xl border border-slate-200 bg-white px-5 py-4 dark:border-dark-700 dark:bg-dark-900/60"
          >
            <p class="text-[15px] leading-7 text-slate-700 dark:text-slate-200">{{ prompt }}</p>
            <button
              type="button"
              class="inline-flex shrink-0 items-center gap-1 rounded-lg p-2 text-slate-500 hover:bg-slate-100 hover:text-slate-950 dark:text-slate-400 dark:hover:bg-dark-800 dark:hover:text-white"
              :aria-label="t('docs.agentSetup.copyValue')"
              @click="copyText(`prompt-${pIdx}`, prompt)"
            >
              <Icon :name="copiedId === `prompt-${pIdx}` ? 'check' : 'copy'" size="xs" />
            </button>
          </div>
        </div>

        <div v-if="activeAgent.tips.length" class="mt-7 max-w-3xl rounded-2xl border border-blue-200/80 bg-blue-50/50 p-5 dark:border-blue-800/70 dark:bg-blue-500/10">
          <h3 class="text-[15px] font-semibold text-blue-900 dark:text-blue-200">{{ t('docs.agentSetup.tipsTitle') }}</h3>
          <ul class="mt-2.5 list-disc space-y-2 pl-5 text-[15px] leading-7 text-blue-800 dark:text-blue-200/90">
            <li v-for="tip in activeAgent.tips" :key="tip">{{ tip }}</li>
          </ul>
        </div>
      </section>

      <!-- FAQ -->
      <section v-if="activeAgent.faq.length" id="agent-faq" class="mb-14 scroll-mt-36">
        <h2 class="mb-5 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[28px]">
          {{ t('docs.agentSetup.faqTitle') }}
        </h2>
        <div class="max-w-3xl space-y-3">
          <details
            v-for="item in activeAgent.faq"
            :key="item.question"
            class="agent-details group rounded-2xl border border-slate-200 bg-white dark:border-dark-700 dark:bg-dark-900/50"
          >
            <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-5 py-4 text-[16px] font-medium text-slate-900 dark:text-slate-100">
              <span>{{ item.question }}</span>
              <Icon name="chevronDown" size="sm" class="shrink-0 text-slate-400 transition-transform group-open:rotate-180" />
            </summary>
            <div class="border-t border-slate-100 px-5 py-4 text-[15px] leading-7 text-slate-600 dark:border-dark-800 dark:text-slate-300">
              {{ item.answer }}
            </div>
          </details>
        </div>
      </section>

      <!-- Troubleshooting -->
      <section v-if="activeAgent.troubleshooting.length" id="agent-troubleshooting" class="mb-14 scroll-mt-36">
        <h2 class="mb-5 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[28px]">
          {{ t('docs.agentSetup.detailTroubleshootingTitle') }}
        </h2>
        <div class="max-w-3xl space-y-3">
          <details
            v-for="item in activeAgent.troubleshooting"
            :key="item.question"
            class="agent-details group rounded-2xl border border-slate-200 bg-white dark:border-dark-700 dark:bg-dark-900/50"
          >
            <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-5 py-4 text-[16px] font-medium text-slate-900 dark:text-slate-100">
              <span>{{ item.question }}</span>
              <Icon name="chevronDown" size="sm" class="shrink-0 text-slate-400 transition-transform group-open:rotate-180" />
            </summary>
            <div class="border-t border-slate-100 px-5 py-4 text-[15px] leading-7 text-slate-600 dark:border-dark-800 dark:text-slate-300">
              {{ item.answer }}
            </div>
          </details>
        </div>
      </section>

      <!-- Other Agents -->
      <section id="other-agents" class="mb-4 scroll-mt-36 border-t border-slate-200 pt-10 dark:border-dark-700">
        <h2 class="mb-6 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[28px]">
          {{ t('docs.agentSetup.otherAgentsTitle') }}
        </h2>
        <div class="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
          <router-link
            v-for="other in otherAgents"
            :key="other.id"
            :to="agentLocation(other.id)"
            class="agent-card-interactive group flex min-w-0 flex-col justify-between rounded-2xl border border-slate-200 bg-white p-5 dark:border-dark-700 dark:bg-dark-900/50"
          >
            <div class="min-w-0">
              <div class="flex min-w-0 items-center gap-3">
                <span class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-slate-200 bg-slate-50 dark:border-dark-700 dark:bg-dark-950">
                  <AgentBrandIcon :icon-key="other.iconKey" :platform="other.platform" size="md" />
                </span>
                <p class="truncate text-[16px] font-semibold text-slate-900 dark:text-slate-100">{{ other.name }}</p>
              </div>
              <p class="mt-3 line-clamp-2 text-[14px] leading-6 text-slate-500 dark:text-slate-400">{{ other.summary }}</p>
            </div>
            <span class="mt-4 inline-flex items-center gap-1.5 text-[14px] font-medium text-blue-600 dark:text-blue-400">
              <span>{{ t('docs.agentSetup.viewGuide') }}</span>
              <Icon name="arrowRight" size="xs" class="transition-transform group-hover:translate-x-0.5" />
            </span>
          </router-link>
        </div>
      </section>
    </template>

    <!-- ==================== OVERVIEW: DESKTOP / MOBILE SPLIT ==================== -->
    <template v-else>
      <header class="mb-12 pb-2 sm:mb-16">
        <p class="text-[14px] font-medium text-blue-600 dark:text-blue-400">
          {{ t('docs.category.integrations') }}
        </p>

        <!-- Prominent Segmented Device Switcher: Desktop Coding Agents vs Mobile Chat Apps -->
        <div
          data-testid="agent-device-switcher"
          role="tablist"
          :aria-label="t('docs.agentSetup.deviceSwitcherLabel')"
          class="mt-4 inline-grid w-full max-w-lg grid-cols-2 gap-1 rounded-2xl border border-slate-200/90 bg-slate-100/85 p-1 dark:border-dark-700 dark:bg-dark-900 sm:w-auto"
        >
          <button
            type="button"
            role="tab"
            data-testid="agent-device-desktop"
            :aria-selected="activeDevice === 'desktop'"
            class="inline-flex min-h-11 items-center justify-center gap-1.5 rounded-xl px-2.5 py-2 text-center text-[12.5px] font-semibold leading-snug transition sm:min-h-10 sm:gap-2 sm:px-5 sm:text-[13.5px]"
            :class="activeDevice === 'desktop'
              ? 'bg-white text-slate-950 shadow-xs ring-1 ring-slate-200/80 dark:bg-dark-800 dark:text-white dark:ring-dark-600'
              : 'text-slate-600 hover:text-slate-950 dark:text-slate-300 dark:hover:text-white'"
            @click="selectDeviceMode('desktop')"
          >
            <Icon
              name="computerDesktop"
              size="sm"
              class="shrink-0"
              :class="activeDevice === 'desktop' ? 'text-primary' : 'text-slate-400 dark:text-slate-500'"
            />
            <span>{{ t('docs.agentSetup.deviceDesktopTab') }}</span>
          </button>
          <button
            type="button"
            role="tab"
            data-testid="agent-device-mobile"
            :aria-selected="activeDevice === 'mobile'"
            class="inline-flex min-h-11 items-center justify-center gap-1.5 rounded-xl px-2.5 py-2 text-center text-[12.5px] font-semibold leading-snug transition sm:min-h-10 sm:gap-2 sm:px-5 sm:text-[13.5px]"
            :class="activeDevice === 'mobile'
              ? 'bg-white text-slate-950 shadow-xs ring-1 ring-slate-200/80 dark:bg-dark-800 dark:text-white dark:ring-dark-600'
              : 'text-slate-600 hover:text-slate-950 dark:text-slate-300 dark:hover:text-white'"
            @click="selectDeviceMode('mobile')"
          >
            <Icon
              name="devicePhoneMobile"
              size="sm"
              class="shrink-0"
              :class="activeDevice === 'mobile' ? 'text-primary' : 'text-slate-400 dark:text-slate-500'"
            />
            <span>{{ t('docs.agentSetup.deviceMobileTab') }}</span>
          </button>
        </div>

        <h1 class="mt-4 text-balance text-[32px] font-semibold leading-[1.14] tracking-[-0.03em] text-slate-950 dark:text-slate-50 sm:text-[46px]">
          {{ activeDevice === 'mobile' ? t('docs.agentSetup.mobileTitle') : t('docs.agentSetup.title') }}
        </h1>
        <p class="mt-4 max-w-2xl text-[16px] leading-[1.68] text-slate-600 dark:text-slate-300 sm:mt-5 sm:text-[19px]">
          {{ activeDevice === 'mobile' ? t('docs.agentSetup.mobileSubtitle') : t('docs.agentSetup.subtitle') }}
        </p>

        <!-- Primary Actions -->
        <div class="mt-7 flex flex-wrap items-center gap-3 sm:mt-8 sm:gap-3.5" data-testid="agent-quick-actions">
          <button
            v-if="isAuthenticated"
            type="button"
            data-testid="agent-overview-keys-cta"
            class="inline-flex h-11 items-center gap-2 rounded-xl bg-primary px-5 text-[14.5px] font-medium text-inverted shadow-xs transition hover:bg-primary/90 sm:px-6 sm:text-[15px]"
            @click="openInPageCreateKey"
          >
            <Icon name="key" size="sm" />
            <span>{{ t('docs.agentSetup.goCreateKeyAndImport') }}</span>
          </button>
          <router-link
            v-else
            :to="keysActionPath"
            data-testid="agent-overview-keys-cta"
            class="inline-flex h-11 items-center gap-2 rounded-xl bg-primary px-5 text-[14.5px] font-medium text-inverted shadow-xs transition hover:bg-primary/90 sm:px-6 sm:text-[15px]"
          >
            <Icon name="key" size="sm" />
            <span>{{ t('docs.agentSetup.signInForKey') }}</span>
          </router-link>

          <template v-if="activeDevice === 'desktop'">
            <a
              data-testid="agent-overview-download-ccs"
              :href="catalog.ccSwitchUrl"
              target="_blank"
              rel="noopener noreferrer"
              class="inline-flex h-11 items-center gap-2 rounded-xl border border-slate-200 bg-white px-5 text-[15px] font-medium text-slate-800 transition hover:border-slate-300 hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-900 dark:text-slate-100 dark:hover:bg-dark-800"
            >
              <AgentBrandIcon icon-key="ccswitch" size="sm" />
              <span>{{ t('docs.agentSetup.downloadCcSwitch') }}</span>
              <Icon name="externalLink" size="xs" />
            </a>
            <a
              data-testid="agent-overview-download-magpie"
              :href="MAGPIE_DOWNLOAD_URL"
              target="_blank"
              rel="noopener noreferrer"
              class="inline-flex h-11 items-center gap-2 rounded-xl border border-slate-200 bg-white px-5 text-[15px] font-medium text-slate-800 transition hover:border-slate-300 hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-900 dark:text-slate-100 dark:hover:bg-dark-800"
            >
              <AgentBrandIcon icon-key="magpie" size="sm" />
              <span>{{ t('docs.agentSetup.downloadMagpie') }}</span>
              <Icon name="externalLink" size="xs" />
            </a>
          </template>
          <router-link
            v-else
            :to="agentLocation('chatbox')"
            data-testid="agent-mobile-start-chatbox"
            class="inline-flex h-11 items-center gap-2 rounded-xl border border-slate-200 bg-white px-5 text-[14.5px] font-medium text-slate-800 transition hover:border-slate-300 hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-900 dark:text-slate-100 dark:hover:bg-dark-800 sm:text-[15px]"
          >
            <AgentBrandIcon icon-key="chatbox" size="sm" />
            <span>{{ t('docs.agentSetup.mobilePrimaryStartChatbox') }}</span>
            <Icon name="arrowRight" size="xs" />
          </router-link>
        </div>

        <!-- Quiet Inline Secondary Links (always shows gateway origin on mobile too) -->
        <div class="mt-5 flex flex-wrap items-center gap-x-5 gap-y-2.5 text-[14px] text-slate-500 dark:text-slate-400 sm:gap-x-6">
          <router-link
            v-if="isAuthenticated"
            to="/keys"
            data-testid="agent-overview-manage-keys"
            class="inline-flex items-center gap-1.5 transition hover:text-slate-950 dark:hover:text-white"
          >
            <Icon name="key" size="xs" />
            <span>{{ t('docs.agentSetup.manageAllKeys') }}</span>
          </router-link>
          <router-link
            to="/model-plaza"
            data-testid="agent-quick-plaza"
            class="inline-flex items-center gap-1.5 transition hover:text-slate-950 dark:hover:text-white"
          >
            <Icon name="grid" size="xs" />
            <span>{{ t('docs.agentSetup.browseModelPlaza') }}</span>
          </router-link>
          <router-link
            :to="usageActionPath"
            data-testid="agent-quick-usage"
            class="inline-flex items-center gap-1.5 transition hover:text-slate-950 dark:hover:text-white"
          >
            <Icon name="chartBar" size="xs" />
            <span>{{ t('docs.agentSetup.openUsageRecords') }}</span>
          </router-link>
          <button
            type="button"
            data-testid="agent-copy-gateway"
            class="inline-flex max-w-full flex-wrap items-center gap-1.5 text-left transition hover:text-slate-950 dark:hover:text-white"
            :title="t('docs.agentSetup.copyValue')"
            @click="copyText('overview-origin', catalog.origin)"
          >
            <Icon :name="copiedId === 'overview-origin' ? 'check' : 'copy'" size="xs" class="shrink-0" />
            <span class="shrink-0">{{ copiedId === 'overview-origin' ? t('docs.copied') : t('docs.agentSetup.copyGatewayUrl') }}</span>
            <code
              data-testid="agent-overview-origin-code"
              class="break-all rounded-md bg-slate-100 px-2 py-0.5 font-mono text-xs text-slate-700 dark:bg-dark-800 dark:text-slate-300"
            >{{ catalog.origin }}</code>
          </button>
        </div>
      </header>

      <!-- ==================== MOBILE OVERVIEW BODY (NO CC SWITCH) ==================== -->
      <template v-if="activeDevice === 'mobile'">
        <!-- Mobile Section 1: 3-Step Quick Start + Mobile-Friendly API Key Bar -->
        <section
          id="mobile-quickstart"
          data-testid="mobile-quickstart-section"
          class="mb-16 scroll-mt-36"
        >
          <div class="flex flex-wrap items-center gap-2.5">
            <h2 class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[32px]">
              {{ t('docs.agentSetup.mobileQuickstartTitle') }}
            </h2>
            <span class="rounded-md bg-emerald-50 px-2.5 py-1 text-xs font-medium text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300">
              {{ t('docs.agentSetup.mobileNoCcsBadge') }}
            </span>
          </div>
          <p class="mt-2 text-[15px] leading-7 text-slate-500 dark:text-slate-400">
            {{ t('docs.agentSetup.mobileQuickstartSubtitle') }}
          </p>

          <div class="mt-6 space-y-5">
            <!-- 3 Simple Mobile Steps -->
            <ol class="grid grid-cols-1 gap-3.5 md:grid-cols-3" data-testid="mobile-workflow-steps">
              <li
                v-for="step in catalog.mobileWorkflowSteps"
                :key="step.step"
                class="flex min-w-0 flex-col rounded-2xl border border-slate-200/85 bg-white p-4.5 shadow-2xs dark:border-dark-700/85 dark:bg-dark-900/75"
              >
                <div class="flex items-center gap-2.5">
                  <span class="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-primary font-mono text-xs font-semibold text-inverted">
                    {{ step.step }}
                  </span>
                  <h3 class="min-w-0 text-[15.5px] font-semibold leading-5 text-slate-950 dark:text-slate-50">
                    {{ step.title }}
                  </h3>
                </div>
                <span class="mt-2 text-xs font-medium text-blue-600 dark:text-blue-400">{{ step.where }}</span>
                <p class="mt-2 text-[13.5px] leading-6 text-slate-600 dark:text-slate-300">
                  {{ step.description }}
                </p>
              </li>
            </ol>

            <!-- Mobile-friendly API Key Bar (CC Switch hidden, prominent Copy Key button) -->
            <DocsApiKeyBar
              ref="keyBarRef"
              v-model="liveApiKey"
              v-model:masked="maskKeyDisplay"
              :origin="catalog.origin"
              :is-authenticated="isAuthenticated"
              :device="deviceQueryParam"
              :show-ccs-import="false"
              :site-name="siteName"
              @models-loaded="onModelsLoaded"
              @key-meta="onKeyMeta"
            />

            <!-- Quick-Copy Gateway URLs -->
            <div class="rounded-2xl border border-slate-200/85 bg-white p-4 shadow-2xs dark:border-dark-700/85 dark:bg-dark-900/75 sm:p-5">
              <div class="mb-3">
                <h3 class="text-[14.5px] font-semibold text-slate-950 dark:text-slate-50">
                  {{ t('docs.agentSetup.mobileQuickUrlsTitle') }}
                </h3>
                <p class="mt-0.5 text-xs text-slate-500 dark:text-slate-400">
                  {{ t('docs.agentSetup.mobileQuickUrlsHint') }}
                </p>
              </div>
              <div class="grid grid-cols-1 gap-2.5 lg:grid-cols-3">
                <div
                  v-for="item in mobileQuickUrlItems"
                  :key="item.id"
                  class="flex min-w-0 flex-col justify-between gap-2 rounded-xl border p-3.5"
                  :class="item.warn
                    ? 'border-amber-200/90 bg-amber-50/70 dark:border-amber-500/30 dark:bg-amber-500/10'
                    : 'border-slate-200/80 bg-slate-50/70 dark:border-dark-700/80 dark:bg-dark-950/70'"
                >
                  <div class="min-w-0">
                    <span class="block text-xs font-medium text-slate-600 dark:text-slate-300">{{ item.label }}</span>
                    <code class="mt-1.5 block break-all font-mono text-[13px] font-semibold text-slate-900 dark:text-slate-100">{{ item.url }}</code>
                  </div>
                  <button
                    type="button"
                    :data-testid="`mobile-quick-copy-${item.id}`"
                    class="inline-flex min-h-10 w-full items-center justify-center gap-1.5 rounded-xl border border-slate-200 bg-white px-3 text-xs font-medium text-slate-700 transition hover:border-primary/40 hover:bg-primary/10 hover:text-primary dark:border-dark-600 dark:bg-dark-800 dark:text-slate-200"
                    @click="copyText(`quick-url-${item.id}`, item.url)"
                  >
                    <Icon :name="copiedId === `quick-url-${item.id}` ? 'check' : 'copy'" size="xs" />
                    <span>{{ copiedId === `quick-url-${item.id}` ? t('docs.copied') : t('docs.agentSetup.copyValue') }}</span>
                  </button>
                </div>
              </div>
            </div>
          </div>
        </section>

        <!-- Mobile Section 2: Pick Your Mobile App (4 Curated Native Clients) -->
        <section id="mobile-apps" data-testid="mobile-apps-section" class="mb-16 scroll-mt-36">
          <div class="flex flex-wrap items-end justify-between gap-4">
            <div>
              <h2 class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[32px]">
                {{ t('docs.agentSetup.mobileAppsTitle') }}
              </h2>
              <p class="mt-2 text-[15px] leading-7 text-slate-500 dark:text-slate-400">
                {{ t('docs.agentSetup.mobileAppsSubtitle') }}
              </p>
            </div>
            <span class="text-sm tabular-nums text-slate-400 dark:text-slate-500">
              {{ t('docs.agentSetup.matchedCount', { count: catalog.mobileAgents.length, total: catalog.mobileAgents.length }) }}
            </span>
          </div>

          <div class="mt-6 grid grid-cols-1 gap-4 sm:grid-cols-2 sm:gap-5" data-testid="mobile-agent-card-grid">
            <router-link
              v-for="app in catalog.mobileAgents"
              :key="app.id"
              :to="agentLocation(app.id)"
              :data-testid="`mobile-agent-card-${app.id}`"
              class="agent-card-interactive group flex min-w-0 flex-col justify-between rounded-2xl border bg-white p-5 dark:bg-dark-900/70 dark:shadow-[inset_0_1px_0_rgba(255,255,255,0.04)] sm:p-6"
              :class="app.recommended
                ? 'border-primary/45 ring-1 ring-primary/15 dark:border-primary/45'
                : 'border-slate-200/90 dark:border-dark-700'"
            >
              <div class="min-w-0">
                <div class="flex items-start justify-between gap-3">
                  <div class="flex min-w-0 items-center gap-3">
                    <span class="flex h-11 w-11 shrink-0 items-center justify-center rounded-xl border border-slate-200 bg-slate-50 dark:border-dark-700 dark:bg-dark-950">
                      <AgentBrandIcon :icon-key="app.iconKey" size="md" />
                    </span>
                    <div class="min-w-0">
                      <h3 class="truncate text-[18px] font-semibold tracking-[-0.015em] text-slate-950 dark:text-slate-50">
                        {{ app.name }}
                      </h3>
                      <p class="mt-0.5 text-xs font-medium text-slate-500 dark:text-slate-400">
                        {{ app.platformsLabel }}
                      </p>
                    </div>
                  </div>
                  <div class="flex shrink-0 flex-wrap justify-end gap-1.5">
                    <span
                      v-if="app.recommended"
                      class="rounded-md bg-primary/10 px-2 py-0.5 text-xs font-semibold text-primary"
                    >
                      {{ t('docs.agentSetup.mobileRecommendedBadge') }}
                    </span>
                    <span
                      v-else-if="app.openSource"
                      class="rounded-md bg-emerald-50 px-2 py-0.5 text-xs font-medium text-emerald-700 dark:bg-emerald-500/12 dark:text-emerald-300"
                    >
                      {{ t('docs.agentSetup.mobileOpenSourceBadge') }}
                    </span>
                  </div>
                </div>

                <p class="mt-3.5 text-[14.5px] leading-6.5 text-slate-600 dark:text-slate-300">
                  {{ app.summary }}
                </p>

                <p class="mt-3 rounded-xl bg-slate-50 px-3 py-2 text-xs leading-5 text-slate-600 dark:bg-dark-950/75 dark:text-slate-300">
                  {{ app.cardHighlight }}
                </p>
              </div>

              <div class="mt-4.5 flex items-center justify-between gap-3 pt-1">
                <span class="inline-flex items-center gap-1.5 text-[14px] font-medium text-blue-600 dark:text-blue-400">
                  <span>{{ t('docs.agentSetup.viewGuide') }}</span>
                  <Icon name="arrowRight" size="xs" class="transition-transform group-hover:translate-x-0.5" />
                </span>
                <span
                  v-if="app.statusBadge"
                  class="truncate rounded-md bg-amber-50 px-2 py-0.5 text-[11px] font-medium text-amber-800 dark:bg-amber-500/15 dark:text-amber-200"
                >
                  {{ app.statusBadge }}
                </span>
              </div>
            </router-link>
          </div>
        </section>

        <!-- Mobile Section 3: 4x3 Protocol Base URL Matrix -->
        <section id="mobile-protocols" data-testid="mobile-protocols-section" class="mb-16 scroll-mt-36">
          <div class="mb-6">
            <h2 class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[32px]">
              {{ t('docs.agentSetup.mobileProtocolsTitle') }}
            </h2>
            <p class="mt-2 text-[15px] leading-7 text-slate-500 dark:text-slate-400">
              {{ t('docs.agentSetup.mobileProtocolsSubtitle') }}
            </p>
          </div>

          <AgentMobileProtocolMatrix
            :rows="catalog.mobileProtocolMatrix"
            :copied-id="copiedId"
            :app-location="agentLocation"
            @copy="copyText"
          />
        </section>

        <!-- Mobile Section 4: Mobile-Specific FAQ & Pitfalls -->
        <section id="mobile-faq" data-testid="mobile-faq-section" class="mb-6 scroll-mt-36">
          <h2 class="mb-6 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[32px]">
            {{ t('docs.agentSetup.mobileFaqTitle') }}
          </h2>
          <div class="space-y-3">
            <details
              v-for="item in catalog.mobileGlobalFaq"
              :key="item.question"
              class="agent-details group rounded-2xl border border-slate-200 bg-white dark:border-dark-700 dark:bg-dark-900/55"
            >
              <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-5 py-4 text-[15.5px] font-medium text-slate-950 dark:text-slate-100 sm:px-6 sm:py-4.5 sm:text-[16px]">
                <span>{{ item.question }}</span>
                <Icon name="chevronDown" size="sm" class="shrink-0 text-slate-400 transition-transform group-open:rotate-180" />
              </summary>
              <div class="border-t border-slate-100 px-5 py-4 text-[14.5px] leading-7 text-slate-600 dark:border-dark-800 dark:text-slate-300 sm:px-6 sm:text-[15px]">
                {{ item.answer }}
              </div>
            </details>
          </div>
        </section>
      </template>

      <!-- ==================== DESKTOP OVERVIEW BODY ==================== -->
      <template v-else>
      <!-- Section 1: Interactive 4-Step Walkthrough + Live CC Switch Simulator -->
      <section
        id="site-ccswitch-workflow"
        data-testid="site-ccswitch-workflow"
        class="mb-20 scroll-mt-36"
      >
        <div class="flex flex-wrap items-end justify-between gap-4">
          <div>
            <h2 class="text-[26px] font-semibold leading-[1.18] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[32px]">
              {{ t('docs.agentSetup.workflowSectionTitle') }}
            </h2>
            <p class="mt-2 text-[15px] leading-7 text-slate-500 dark:text-slate-400">
              {{ t('docs.agentSetup.workflowSectionSubtitle') }}
            </p>
          </div>
        </div>

        <div class="mt-7 space-y-5">
          <!-- Top: 4 Horizontal Interactive Step Cards (keeps simulator full-width like ccswitch.io) -->
          <ol class="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
            <li
              v-for="(step, idx) in catalog.siteWorkflowSteps"
              :key="step.step"
              class="min-w-0"
            >
              <button
                type="button"
                :data-testid="`workflow-step-${idx + 1}`"
                :aria-pressed="activeWorkflowStep === idx"
                class="group flex h-full w-full flex-col rounded-xl border p-4 text-left transition"
                :class="activeWorkflowStep === idx
                  ? 'border-primary/60 bg-primary/[0.06] shadow-xs dark:border-primary/50 dark:bg-primary/10'
                  : 'border-slate-200/80 bg-white hover:border-slate-300 dark:border-dark-700/80 dark:bg-dark-900 dark:hover:border-dark-600'"
                @click="activeWorkflowStep = idx"
              >
                <div class="flex items-center gap-2.5">
                  <span
                    class="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg font-mono text-xs font-semibold transition"
                    :class="activeWorkflowStep === idx
                      ? 'bg-primary text-inverted'
                      : 'bg-slate-100 text-slate-500 dark:bg-dark-800 dark:text-slate-400'"
                  >
                    {{ step.step }}
                  </span>
                  <h3 class="min-w-0 text-[15px] font-semibold leading-5 text-slate-950 dark:text-slate-50">
                    {{ step.title }}
                  </h3>
                </div>
                <p
                  class="mt-2.5 text-[13px] leading-5.5 transition-colors"
                  :class="activeWorkflowStep === idx ? 'text-slate-700 dark:text-slate-200' : 'text-slate-500 dark:text-slate-400'"
                >
                  {{ step.description }}
                </p>
              </button>
            </li>
          </ol>

          <!-- In-page API Key Bar for Overview so beginners can create/unlock/paste & import without leaving -->
          <DocsApiKeyBar
            ref="keyBarRef"
            v-model="liveApiKey"
            v-model:masked="maskKeyDisplay"
            :origin="catalog.origin"
            :is-authenticated="isAuthenticated"
            :device="deviceQueryParam"
            :site-name="siteName"
            @models-loaded="onModelsLoaded"
            @key-meta="onKeyMeta"
            @ccs-import-opened="clearPendingCcsImport"
            @ccs-import-cancelled="clearPendingCcsImport"
            @ccs-imported="onCcsImported"
            @key-flow-settled="flushPendingCcsImport"
          />

          <!-- Direct Magpie 1-Click Desktop Import Card (shares liveApiKey with DocsApiKeyBar above) -->
          <div
            data-testid="docs-magpie-card"
            class="rounded-2xl border border-slate-200/90 bg-white p-5 shadow-2xs dark:border-dark-700 dark:bg-dark-900/80 sm:p-6"
          >
            <div class="flex flex-col gap-4 lg:flex-row lg:items-center lg:justify-between">
              <div class="min-w-0 flex-1">
                <div class="flex flex-wrap items-center gap-2.5">
                  <AgentBrandIcon icon-key="magpie" size="sm" />
                  <h3 class="text-[16px] font-semibold text-slate-950 dark:text-slate-50">
                    {{ t('docs.agentSetup.magpieOverviewTitle') }}
                  </h3>
                  <span
                    v-if="hasLiveKey"
                    class="inline-flex items-center rounded-full bg-emerald-500/12 px-2.5 py-0.5 text-xs font-medium text-emerald-700 dark:text-emerald-300"
                  >
                    {{ t('docs.agentSetup.paramKeyAutoFilled') }}
                  </span>
                </div>
                <p class="mt-1.5 text-[13.5px] leading-6 text-slate-600 dark:text-slate-300">
                  {{ t('docs.agentSetup.magpieOverviewDesc', { siteName }) }}
                </p>
              </div>

              <div class="flex shrink-0 flex-wrap items-center gap-2.5">
                <a
                  v-if="hasLiveKey && magpieLinks.appUrl"
                  :href="magpieLinks.appUrl"
                  data-testid="docs-magpie-import-link"
                  class="inline-flex h-10 items-center gap-2 rounded-full bg-inverted px-5 text-[13.5px] font-medium text-inverted transition hover:opacity-90"
                  @click="onMagpieDeeplinkClick(magpieLinks.appUrl, magpieLinks.webUrl)"
                >
                  <AgentBrandIcon icon-key="magpie" size="sm" />
                  <span>{{ t('connectHub.magpie.importBtn') }}</span>
                </a>
                <template v-else>
                  <button
                    type="button"
                    data-testid="docs-magpie-fill-key"
                    class="inline-flex h-10 items-center gap-2 rounded-full bg-inverted px-5 text-[13.5px] font-medium text-inverted transition hover:opacity-90"
                    @click="isAuthenticated ? openInPageCreateKey() : requestFillKey()"
                  >
                    <Icon name="key" size="xs" />
                    <span>{{ t('docs.agentSetup.magpieNeedKeyBtn') }}</span>
                  </button>
                  <a
                    v-if="magpieLinksNoKey.appUrl"
                    :href="magpieLinksNoKey.appUrl"
                    data-testid="docs-magpie-import-nokey"
                    class="inline-flex h-10 items-center rounded-xl border border-slate-200 bg-white px-4 text-[13px] font-medium text-slate-700 transition hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-200 dark:hover:bg-dark-800"
                    @click="onMagpieDeeplinkClick(magpieLinksNoKey.appUrl, magpieLinksNoKey.webUrl)"
                  >
                    {{ t('connectHub.magpie.importWithoutKeyBtn') }}
                  </a>
                </template>
                <router-link
                  v-if="isAuthenticated"
                  to="/connect/magpie"
                  data-testid="docs-magpie-console-link"
                  class="inline-flex h-10 items-center gap-1 rounded-xl px-3 text-[13px] font-medium text-slate-600 transition hover:bg-slate-100 hover:text-slate-950 dark:text-slate-300 dark:hover:bg-dark-800 dark:hover:text-white"
                >
                  <span>{{ t('docs.agentSetup.magpieOpenConsoleLink') }}</span>
                  <Icon name="arrowRight" size="xs" />
                </router-link>
              </div>
            </div>

            <div
              v-if="magpieFallback"
              data-testid="docs-magpie-fallback"
              class="mt-4 space-y-2.5 rounded-xl border border-primary/25 bg-primary/8 p-3.5 text-xs text-slate-700 dark:text-slate-200"
            >
              <p class="leading-5">{{ t('connectHub.magpie.fallbackHint') }}</p>
              <div class="flex flex-wrap items-center gap-2">
                <a
                  :href="magpieFallback.appUrl"
                  class="inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 text-xs font-medium text-slate-900 transition hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-100 dark:hover:bg-dark-800"
                  @click="onMagpieDeeplinkClick(magpieFallback.appUrl, magpieFallback.webUrl)"
                >
                  <span>{{ t('connectHub.magpie.retryOpen') }}</span>
                </a>
                <button
                  type="button"
                  class="inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 text-xs font-medium text-slate-700 transition hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-200 dark:hover:bg-dark-800"
                  @click="copyText('docs-magpie-deeplink', magpieFallback.appUrl)"
                >
                  <Icon :name="copiedId === 'docs-magpie-deeplink' ? 'check' : 'copy'" size="xs" />
                  <span>{{ copiedId === 'docs-magpie-deeplink' ? t('connectHub.magpie.deeplinkCopied') : t('connectHub.magpie.copyDeeplink') }}</span>
                </button>
                <a
                  v-if="magpieFallback.webUrl"
                  :href="magpieFallback.webUrl"
                  target="_blank"
                  rel="noopener noreferrer"
                  class="inline-flex min-h-8 items-center gap-1 rounded-lg border border-slate-200 bg-white px-3 text-xs font-medium text-slate-700 transition hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-200 dark:hover:bg-dark-800"
                >
                  <span>{{ t('connectHub.magpie.openWebImport') }}</span>
                  <Icon name="externalLink" size="xs" />
                </a>
              </div>
            </div>
          </div>

          <!-- Full-Width Live Interactive CC Switch Simulator (Zero Static Screenshots) -->
          <div class="min-w-0">
            <div class="rounded-3xl border border-slate-200/90 bg-gradient-to-b from-slate-50/95 to-slate-100/60 p-4 dark:border-dark-700 dark:from-dark-900/90 dark:to-dark-950/90 sm:p-5">
              <div class="mb-3 flex flex-wrap items-center justify-between gap-2 px-1">
                <span class="font-mono text-xs font-medium tracking-wide text-slate-500 dark:text-slate-400">
                  STEP {{ activeWorkflowItem.step }} · {{ activeWorkflowItem.where }}
                </span>
              </div>

              <CcSwitchInteractiveDemo
                :origin="catalog.origin"
                :site-name="siteName"
                :active-step="activeWorkflowStep"
                :masked-key-preview="maskedKeyForDemo"
                :has-live-key="hasLiveKey"
                :imported-to-ccs="importedToCcs"
                :guided-mode="true"
                @step-change="activeWorkflowStep = $event"
                @request-create-key="handleDemoCreateKey"
                @request-import-ccs="handleDemoImportCcs"
                @provider-activated="onProviderActivated"
              />

              <div class="mt-4 flex flex-wrap items-center justify-between gap-3 px-1">
                <span class="min-w-0 flex-1 text-[13.5px] leading-6 text-slate-600 dark:text-slate-300">
                  {{ t('docs.agentSetup.overviewDemoCaption') }}
                </span>
                <a
                  v-if="activeWorkflowStep === 0"
                  :href="catalog.ccSwitchUrl"
                  target="_blank"
                  rel="noopener noreferrer"
                  class="inline-flex h-10 shrink-0 items-center gap-1.5 rounded-xl border border-slate-200 bg-white px-4 text-[13px] font-medium text-slate-800 transition hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-100 dark:hover:bg-dark-800"
                >
                  <span>{{ t('docs.agentSetup.downloadCcSwitch') }}</span>
                  <Icon name="externalLink" size="xs" />
                </a>
                <template v-else-if="activeWorkflowStep === 1">
                  <button
                    v-if="isAuthenticated"
                    type="button"
                    data-testid="overview-step-create-key"
                    class="inline-flex h-10 shrink-0 items-center gap-1.5 rounded-xl bg-primary px-4 text-[13px] font-medium text-inverted shadow-xs transition hover:bg-primary/90"
                    @click="openInPageCreateKey"
                  >
                    <Icon name="key" size="xs" />
                    <span>{{ t('docs.agentSetup.overviewCreateRealKeyBtn') }}</span>
                  </button>
                  <router-link
                    v-else
                    :to="keysActionPath"
                    data-testid="overview-step-create-key"
                    class="inline-flex h-10 shrink-0 items-center gap-1.5 rounded-xl bg-primary px-4 text-[13px] font-medium text-inverted shadow-xs transition hover:bg-primary/90"
                  >
                    <Icon name="key" size="xs" />
                    <span>{{ t('docs.agentSetup.signInForKey') }}</span>
                  </router-link>
                </template>
                <template v-else-if="activeWorkflowStep === 2">
                  <button
                    v-if="hasLiveKey || isAuthenticated"
                    type="button"
                    data-testid="overview-step-import-ccs"
                    class="inline-flex h-10 shrink-0 items-center gap-1.5 rounded-xl bg-primary px-4 text-[13px] font-medium text-inverted shadow-xs transition hover:bg-primary/90"
                    @click="triggerOverviewCcsImport"
                  >
                    <Icon name="bolt" size="xs" />
                    <span>{{ t('docs.agentSetup.overviewImportRealCcsBtn') }}</span>
                  </button>
                  <router-link
                    v-else
                    :to="keysActionPath"
                    data-testid="overview-step-import-ccs"
                    class="inline-flex h-10 shrink-0 items-center gap-1.5 rounded-xl bg-primary px-4 text-[13px] font-medium text-inverted shadow-xs transition hover:bg-primary/90"
                  >
                    <Icon name="bolt" size="xs" />
                    <span>{{ t('docs.agentSetup.overviewLoginImportCcsBtn') }}</span>
                  </router-link>
                </template>
                <router-link
                  v-else
                  :to="usageActionPath"
                  class="inline-flex h-10 shrink-0 items-center gap-1.5 rounded-xl border border-slate-200 bg-white px-4 text-[13px] font-medium text-slate-800 transition hover:bg-slate-50 dark:border-dark-700 dark:bg-dark-950 dark:text-slate-100 dark:hover:bg-dark-800"
                >
                  <Icon name="chartBar" size="xs" />
                  <span>{{ t('docs.agentSetup.openUsageRecords') }}</span>
                </router-link>
              </div>
            </div>
          </div>
        </div>
      </section>

      <!-- Section 2: Pick your agent -->
      <section id="pick-your-agent" class="mb-20 scroll-mt-36">
        <div class="flex flex-wrap items-end justify-between gap-4">
          <div>
            <h2 class="text-[26px] font-semibold leading-[1.18] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[32px]">
              {{ t('docs.agentSetup.pickTitle') }}
            </h2>
            <p class="mt-2 text-[15px] leading-7 text-slate-500 dark:text-slate-400">
              {{ t('docs.agentSetup.pickDescription') }}
            </p>
          </div>
          <span class="text-sm tabular-nums text-slate-400 dark:text-slate-500">
            {{ t('docs.agentSetup.matchedCount', { count: filteredAgents.length, total: catalog.agents.length }) }}
          </span>
        </div>

        <!-- Filter Tabs -->
        <div class="mt-6 flex flex-wrap items-center gap-2.5" role="group" :aria-label="t('docs.agentSetup.filterByWorkflow')">
          <button
            v-for="filter in workflowFilters"
            :key="filter.key"
            type="button"
            :data-testid="`agent-filter-${filter.key}`"
            :aria-pressed="activeFilter === filter.key"
            class="inline-flex h-10 items-center gap-2 rounded-xl border px-4 text-[13.5px] font-medium transition"
            :class="activeFilter === filter.key
              ? 'border-primary bg-primary text-inverted shadow-xs'
              : 'border-slate-200 bg-white text-slate-600 hover:border-slate-300 hover:text-slate-950 dark:border-dark-700 dark:bg-dark-900 dark:text-slate-300 dark:hover:text-white'"
            @click="activeFilter = filter.key"
          >
            <span>{{ filter.label }}</span>
            <span class="tabular-nums opacity-75">{{ filter.count }}</span>
          </button>
        </div>

        <!-- Agent cards grid -->
        <div v-if="filteredAgents.length" class="mt-7 grid grid-cols-1 gap-5 sm:grid-cols-2 2xl:grid-cols-3" data-testid="agent-card-grid">
          <router-link
            v-for="agent in filteredAgents"
            :key="agent.id"
            :to="agentLocation(agent.id)"
            :data-testid="`agent-card-${agent.id}`"
            class="agent-card-interactive group flex min-w-0 flex-col justify-between rounded-2xl border border-slate-200/90 bg-white p-6 dark:border-dark-700 dark:bg-dark-900/70 dark:shadow-[inset_0_1px_0_rgba(255,255,255,0.04)] sm:p-7"
          >
            <div class="min-w-0">
              <div class="flex items-center justify-between gap-3">
                <div class="flex min-w-0 items-center gap-3.5">
                  <span class="flex h-11 w-11 shrink-0 items-center justify-center rounded-xl border border-slate-200 bg-slate-50 dark:border-dark-700 dark:bg-dark-950">
                    <AgentBrandIcon :icon-key="agent.iconKey" :platform="agent.platform" size="md" />
                  </span>
                  <h3 class="truncate text-[18px] font-semibold tracking-[-0.015em] text-slate-950 dark:text-slate-50">
                    {{ agent.name }}
                  </h3>
                </div>
                <span
                  v-if="agent.ccSwitch.supported"
                  class="shrink-0 rounded-md bg-emerald-50 px-2 py-0.5 text-xs font-medium text-emerald-700 dark:bg-emerald-500/12 dark:text-emerald-300"
                >
                  {{ t('docs.agentSetup.ccsImportBadge') }}
                </span>
              </div>

              <p class="mt-4 text-[15px] leading-7 text-slate-600 dark:text-slate-300">
                {{ agent.summary }}
              </p>
            </div>

            <div class="mt-5 flex items-center justify-between gap-3">
              <span class="inline-flex items-center gap-1.5 text-[14px] font-medium text-blue-600 dark:text-blue-400">
                <span>{{ t('docs.agentSetup.viewGuide') }}</span>
                <Icon name="arrowRight" size="xs" class="transition-transform group-hover:translate-x-0.5" />
              </span>
            </div>
          </router-link>
        </div>

        <div v-else class="mt-7 rounded-2xl border border-dashed border-slate-300 p-10 text-center dark:border-dark-700">
          <p class="text-[15px] text-slate-500 dark:text-slate-400">{{ t('docs.agentSetup.noMatchingAgents') }}</p>
          <button
            type="button"
            data-testid="agent-clear-filter"
            class="mt-4 inline-flex h-10 items-center rounded-xl border border-slate-200 px-5 text-[14px] font-medium text-slate-700 hover:bg-slate-50 dark:border-dark-700 dark:text-slate-200 dark:hover:bg-dark-800"
            @click="activeFilter = 'all'"
          >
            {{ t('docs.agentSetup.clearFilter') }}
          </button>
        </div>
      </section>

      <!-- Section 3: Collapsible Reference Table & FAQ -->
      <section id="troubleshooting" class="mb-6 scroll-mt-36">
        <h2 class="mb-6 text-[26px] font-semibold leading-[1.18] tracking-[-0.025em] text-slate-950 dark:text-slate-50 sm:text-[32px]">
          {{ t('docs.agentSetup.troubleshootingTitle') }}
        </h2>

        <div class="space-y-3">
          <!-- Collapsible Quick-Reference Compare Table -->
          <details class="agent-details group rounded-2xl border border-slate-200 bg-white dark:border-dark-700 dark:bg-dark-900/55">
            <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-6 py-4.5 text-[16px] font-medium text-slate-950 dark:text-slate-100">
              <span>{{ t('docs.agentSetup.compareTitle') }}</span>
              <Icon name="chevronDown" size="sm" class="shrink-0 text-slate-400 transition-transform group-open:rotate-180" />
            </summary>
            <div class="overflow-x-auto border-t border-slate-200 dark:border-dark-700">
              <table class="w-full min-w-[760px] border-collapse text-left text-[14px]" data-testid="agent-compare-table">
                <thead class="bg-slate-50 text-xs text-slate-500 dark:bg-dark-900 dark:text-slate-400">
                  <tr>
                    <th class="whitespace-nowrap px-6 py-4 font-medium">{{ t('docs.agentSetup.colAgent') }}</th>
                    <th class="whitespace-nowrap px-6 py-4 font-medium">{{ t('docs.agentSetup.colSiteGroup') }}</th>
                    <th class="whitespace-nowrap px-6 py-4 font-medium">{{ t('docs.agentSetup.colCcSwitch') }}</th>
                    <th class="whitespace-nowrap px-6 py-4 font-medium">{{ t('docs.agentSetup.colBaseUrl') }}</th>
                  </tr>
                </thead>
                <tbody>
                  <tr
                    v-for="agent in catalog.agents"
                    :key="agent.id"
                    class="border-t border-slate-200 transition hover:bg-slate-50/70 dark:border-dark-700 dark:hover:bg-dark-900/50"
                  >
                    <td class="whitespace-nowrap px-6 py-4 font-medium">
                      <router-link :to="agentLocation(agent.id)" class="inline-flex items-center gap-2.5 whitespace-nowrap text-blue-600 hover:underline dark:text-blue-400">
                        <AgentBrandIcon :icon-key="agent.iconKey" :platform="agent.platform" size="sm" />
                        <span>{{ agent.name }}</span>
                      </router-link>
                    </td>
                    <td class="whitespace-nowrap px-6 py-4 text-slate-600 dark:text-slate-300">
                      {{ agent.siteGroupAdvice }}
                    </td>
                    <td class="whitespace-nowrap px-6 py-4 text-[13px]">
                      <span
                        v-if="agent.ccSwitch.supported"
                        class="inline-flex items-center gap-1 whitespace-nowrap font-medium text-emerald-700 dark:text-emerald-400"
                      >
                        <Icon name="bolt" size="xs" />
                        {{ agent.ccSwitch.appIds.join(', ') }}
                      </span>
                      <span v-else class="whitespace-nowrap text-slate-400">{{ t('docs.agentSetup.inAppSettings') }}</span>
                    </td>
                    <td class="whitespace-nowrap px-6 py-4">
                      <code class="whitespace-nowrap font-mono text-[13px] text-slate-600 dark:text-slate-300">{{ agent.baseUrl }}</code>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </details>

          <details
            v-for="item in catalog.globalTroubleshooting"
            :key="item.question"
            class="agent-details group rounded-2xl border border-slate-200 bg-white dark:border-dark-700 dark:bg-dark-900/55"
          >
            <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-6 py-4.5 text-[16px] font-medium text-slate-950 dark:text-slate-100">
              <span>{{ item.question }}</span>
              <Icon name="chevronDown" size="sm" class="shrink-0 text-slate-400 transition-transform group-open:rotate-180" />
            </summary>
            <div class="border-t border-slate-100 px-6 py-4 text-[15px] leading-7 text-slate-600 dark:border-dark-800 dark:text-slate-300">
              {{ item.answer }}
            </div>
          </details>
        </div>
      </section>
      </template>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import Icon from '@/components/icons/Icon.vue'
import AgentBrandIcon from '@/components/docs/AgentBrandIcon.vue'
import AgentMobileProtocolMatrix from '@/components/docs/AgentMobileProtocolMatrix.vue'
import CcSwitchInteractiveDemo from '@/components/docs/CcSwitchInteractiveDemo.vue'
import DocsApiKeyBar from '@/components/docs/DocsApiKeyBar.vue'
import { useClipboard } from '@/composables/useClipboard'
import { useAppStore } from '@/stores/app'
import {
  isCcSwitchApp,
  parseCcSwitchModelsList,
  pickCcSwitchModel,
  type CcSwitchApp,
} from '@/utils/ccswitchImport'
import {
  buildMagpieAppDeeplink,
  buildMagpieWebFallbackUrl,
  MAGPIE_DOWNLOAD_URL,
} from '@/utils/magpieImport'
import {
  DESKTOP_ONLY_ANCHORS,
  MOBILE_ONLY_ANCHORS,
  detectDefaultDeviceMode,
  extractPlazaModelsForAgent,
  extractPlazaModelsForMobileProtocol,
  getAgentSetupCatalog,
  normalizeDeviceMode,
  resolveAgentDeviceForId,
  resolveAgentGuide,
  resolveMobileAgentGuide,
  resolveSiteDefaultModelsFromPlaza,
  type AgentCodeSnippet,
  type AgentDeviceMode,
  type AgentFilterKey,
  type AgentSetupStep,
  type AgentShellOs,
  type AgentWorkflow,
  type MobileProtocolId,
} from '@/data/agentSetupGuides'
import { getModelPlaza, type ModelPlazaGroup } from '@/api/modelPlaza'
import type { GroupPlatform } from '@/types'

export interface AgentTocItem {
  id: string
  title: string
}

const props = defineProps<{
  origin: string
  siteName: string
  isAuthenticated: boolean
  selectedAgentId?: string | null
  selectedDevice?: AgentDeviceMode | '' | null
  routeHash?: string | null
}>()

const emit = defineEmits<{
  (e: 'toc-change', items: AgentTocItem[]): void
  (e: 'device-change', device: AgentDeviceMode): void
}>()

const { t, locale } = useI18n()
const { copyToClipboard } = useClipboard()
let route: ReturnType<typeof useRoute> | null = null
let router: ReturnType<typeof useRouter> | null = null
try {
  route = useRoute()
  router = useRouter()
} catch {
  route = null
  router = null
}
let appStore: ReturnType<typeof useAppStore> | null = null
try {
  appStore = useAppStore()
} catch {
  appStore = null
}
const isSubsite = computed(() => Boolean(appStore?.isSubsite) || (appStore?.subsiteId ?? 0) > 0)

const keyBarRef = ref<InstanceType<typeof DocsApiKeyBar> | null>(null)
const autoDetectedDevice = ref<AgentDeviceMode>(detectDefaultDeviceMode())
const manualDeviceOverride = ref<AgentDeviceMode | null>(null)
const selectedMobileProtocol = ref<MobileProtocolId>('openai')
const activeFilter = ref<AgentFilterKey>('all')
const activeWorkflowStep = ref(0)
const selectedOs = ref<AgentShellOs>('unix')
const osAutoDetected = ref(false)
const customModel = ref('')
// Specific agent detail pages always default to manual setup so they never duplicate the overview's CC Switch walkthrough.
const setupMode = ref<'manual' | 'ccswitch' | 'magpie'>('manual')
const magpieFallback = ref<{ appUrl: string; webUrl: string } | null>(null)
let magpieFallbackTimer: ReturnType<typeof setTimeout> | null = null
let removeMagpieFallbackListeners: (() => void) | null = null
let magpieFallbackGen = 0

function clearMagpieFallbackWatch() {
  magpieFallbackGen += 1
  if (magpieFallbackTimer) {
    clearTimeout(magpieFallbackTimer)
    magpieFallbackTimer = null
  }
  if (removeMagpieFallbackListeners) {
    removeMagpieFallbackListeners()
    removeMagpieFallbackListeners = null
  }
}

function magpieInputFingerprint(): string {
  return `${props.siteName}\0${catalog.value.origin}\0${liveApiKey.value.trim()}\0${String(isSubsite.value)}`
}

function onMagpieDeeplinkClick(appUrl: string, webUrl: string) {
  if (!appUrl) return
  magpieFallback.value = null
  clearMagpieFallbackWatch()
  if (typeof window === 'undefined' || typeof document === 'undefined') return
  const watchGen = magpieFallbackGen
  const expectedInput = magpieInputFingerprint()
  let appOpened = false
  const onFocusLost = () => {
    appOpened = true
    clearMagpieFallbackWatch()
  }
  const onVisibilityChange = () => {
    if (document.visibilityState === 'hidden') onFocusLost()
  }
  window.addEventListener('blur', onFocusLost, { once: true })
  document.addEventListener('visibilitychange', onVisibilityChange)
  removeMagpieFallbackListeners = () => {
    window.removeEventListener('blur', onFocusLost)
    document.removeEventListener('visibilitychange', onVisibilityChange)
  }
  magpieFallbackTimer = setTimeout(() => {
    const stillValid = !appOpened && watchGen === magpieFallbackGen && magpieInputFingerprint() === expectedInput
    clearMagpieFallbackWatch()
    if (stillValid) {
      magpieFallback.value = { appUrl, webUrl }
    }
  }, 1300)
}
const liveApiKey = ref('')
const maskKeyDisplay = ref(false)
const liveModels = ref<string[]>([])
const liveModelsSource = ref<'v1' | 'v1beta' | null>(null)
const autoFilledMobileModel = ref('')
const plazaGroups = ref<ModelPlazaGroup[]>([])
let plazaAbort: AbortController | null = null
let isUnmounted = false
const liveKeyPlatform = ref<GroupPlatform | undefined>(undefined)
const importedToCcs = ref(false)
const pendingCcsImportAfterKey = ref<{ defaultApp?: CcSwitchApp; allowedApps?: CcSwitchApp[] } | null>(null)
const verifyRunning = ref(false)
const verifyResult = ref<{ ok: boolean; message: string } | null>(null)
const ccsImportFeedback = ref('')
const copiedId = ref('')
let copiedTimer: ReturnType<typeof setTimeout> | undefined
let ccsFeedbackTimer: ReturnType<typeof setTimeout> | undefined

const hasLiveKey = computed(() => liveApiKey.value.trim().length > 0)

const magpieLinks = computed(() => {
  const input = {
    providerName: props.siteName,
    baseUrl: catalog.value.origin,
    apiKey: hasLiveKey.value ? liveApiKey.value.trim() : undefined,
    isSubsite: isSubsite.value,
  }
  return {
    appUrl: buildMagpieAppDeeplink(input),
    webUrl: buildMagpieWebFallbackUrl(input),
  }
})
const magpieLinksNoKey = computed(() => {
  const input = {
    providerName: props.siteName,
    baseUrl: catalog.value.origin,
    isSubsite: isSubsite.value,
  }
  return {
    appUrl: buildMagpieAppDeeplink(input),
    webUrl: buildMagpieWebFallbackUrl(input),
  }
})

const maskedKeyForDemo = computed(() => {
  const val = liveApiKey.value.trim()
  if (!val) return ''
  if (val.length <= 12) return '••••••••••••'
  return `${val.slice(0, 7)}••••••••${val.slice(-4)}`
})

const displayApiKey = computed(() => {
  const val = liveApiKey.value.trim()
  if (!val) return 'YOUR_API_KEY'
  return maskKeyDisplay.value ? maskedKeyForDemo.value : val
})

const rawApiKeyForCatalog = computed(() => liveApiKey.value.trim() || 'YOUR_API_KEY')

const siteDefaultModels = computed(() => resolveSiteDefaultModelsFromPlaza(plazaGroups.value))

const catalog = computed(() =>
  getAgentSetupCatalog(locale.value, props.origin, customModel.value, displayApiKey.value, {
    siteName: props.siteName,
    isSubsite: isSubsite.value,
    siteDefaultModels: siteDefaultModels.value,
  }),
)
const rawCatalog = computed(() =>
  maskKeyDisplay.value && hasLiveKey.value
    ? getAgentSetupCatalog(locale.value, props.origin, customModel.value, rawApiKeyForCatalog.value, {
        siteName: props.siteName,
        isSubsite: isSubsite.value,
        siteDefaultModels: siteDefaultModels.value,
      })
    : catalog.value,
)
const activeAgent = computed(() => resolveAgentGuide(catalog.value.agents, props.selectedAgentId))
const rawActiveAgent = computed(() => resolveAgentGuide(rawCatalog.value.agents, props.selectedAgentId))
const activeMobileAgent = computed(() => resolveMobileAgentGuide(catalog.value.mobileAgents, props.selectedAgentId))
const activeMobileProtocol = computed(() => {
  const app = activeMobileAgent.value
  if (!app) return null
  return (
    app.protocols.find((p) => p.id === selectedMobileProtocol.value) ??
    app.protocols.find((p) => p.id === app.defaultProtocol) ??
    app.protocols[0] ??
    null
  )
})
const otherMobileAgents = computed(() =>
  activeMobileAgent.value
    ? catalog.value.mobileAgents.filter((app) => app.id !== activeMobileAgent.value!.id)
    : [],
)

const explicitDeviceFromRouteOrProp = computed<AgentDeviceMode | null>(() => {
  const fromProp = normalizeDeviceMode(props.selectedDevice)
  if (fromProp) return fromProp
  return normalizeDeviceMode(route?.query.device)
})

const normalizedHashId = computed(() => {
  const raw = (props.routeHash ?? route?.hash ?? '').trim()
  return raw.startsWith('#') ? raw.slice(1).toLowerCase() : raw.toLowerCase()
})

// Device mode priority:
// 1) Explicit ?device=mobile|desktop (or user switcher click)
// 2) URL hash matching desktop-only / mobile-only anchor (e.g. Home -> #site-ccswitch-workflow)
// 3) ?agent=<id> matching a specific mobile or desktop client
// 4) Auto-detected mobile UA / narrow viewport (< 768px); desktop & jsdom default to desktop
const activeDevice = computed<AgentDeviceMode>(() => {
  if (activeMobileAgent.value) return 'mobile'
  if (activeAgent.value) return 'desktop'
  if (manualDeviceOverride.value) return manualDeviceOverride.value
  if (explicitDeviceFromRouteOrProp.value) return explicitDeviceFromRouteOrProp.value
  if (DESKTOP_ONLY_ANCHORS.has(normalizedHashId.value)) return 'desktop'
  if (MOBILE_ONLY_ANCHORS.has(normalizedHashId.value)) return 'mobile'
  return autoDetectedDevice.value
})

const deviceQueryParam = computed<AgentDeviceMode | undefined>(() => {
  if (activeDevice.value === 'mobile') return 'mobile'
  if (
    explicitDeviceFromRouteOrProp.value === 'desktop' ||
    manualDeviceOverride.value === 'desktop' ||
    autoDetectedDevice.value === 'mobile' ||
    (activeAgent.value && explicitDeviceFromRouteOrProp.value === 'mobile')
  ) {
    return 'desktop'
  }
  return undefined
})

const activeWorkflowItem = computed(
  () => catalog.value.siteWorkflowSteps[activeWorkflowStep.value] ?? catalog.value.siteWorkflowSteps[0],
)
const otherAgents = computed(() =>
  activeAgent.value ? catalog.value.agents.filter((agent) => agent.id !== activeAgent.value!.id) : [],
)

const currentDocsFullPath = computed(() => {
  const params = new URLSearchParams({ page: 'agent-setup' })
  if (deviceQueryParam.value) params.set('device', deviceQueryParam.value)
  const currentId = activeMobileAgent.value?.id ?? activeAgent.value?.id
  if (currentId) params.set('agent', currentId)
  return `/docs?${params.toString()}`
})
const loginRedirectLocation = computed(() => ({
  path: '/login',
  query: { redirect: currentDocsFullPath.value },
}))
const keysActionPath = computed(() => (props.isAuthenticated ? '/keys' : loginRedirectLocation.value))
const usageActionPath = computed(() => (props.isAuthenticated ? '/usage' : loginRedirectLocation.value))
const overviewLocation = computed(() => ({
  path: '/docs',
  query: deviceQueryParam.value
    ? { page: 'agent-setup', device: deviceQueryParam.value }
    : { page: 'agent-setup' },
}))
function agentLocation(id: string) {
  const targetDevice = resolveAgentDeviceForId(catalog.value, id)
  const device =
    targetDevice === 'mobile'
      ? 'mobile'
      : targetDevice === 'desktop' && deviceQueryParam.value === 'mobile'
        ? 'desktop'
        : deviceQueryParam.value
  return {
    path: '/docs',
    query: device
      ? { page: 'agent-setup', device, agent: id }
      : { page: 'agent-setup', agent: id },
  }
}

const mobileQuickUrlItems = computed(() => [
  {
    id: 'v1',
    label: t('docs.agentSetup.mobileQuickUrlOpenaiLabel'),
    url: catalog.value.v1BaseUrl,
    warn: false,
  },
  {
    id: 'v1beta',
    label: t('docs.agentSetup.mobileQuickUrlGeminiBetaLabel'),
    url: catalog.value.v1BetaBaseUrl,
    warn: false,
  },
  {
    id: 'bare',
    label: t('docs.agentSetup.mobileQuickUrlGeminiBareLabel'),
    url: catalog.value.origin,
    warn: true,
  },
])

const mobileVerifyEndpointUrl = computed(() =>
  activeMobileProtocol.value?.id === 'gemini'
    ? `${catalog.value.origin}/v1beta/models`
    : `${catalog.value.v1BaseUrl}/models`,
)

function resolveMobileLiveModelsPool(
  models: readonly string[],
  proto: { id: MobileProtocolId; defaultModel: string } | null,
  source: 'v1' | 'v1beta' | null = liveModelsSource.value,
): string[] {
  if (!models.length || !proto) return []
  if (proto.id === 'gemini') {
    // Native /v1beta discovery may include bridge models without a gemini- prefix;
    // /v1/models lists must not leak non-Gemini models into the Gemini native tab.
    const pool = source === 'v1beta' ? [...models] : models.filter((id) => /^gemini/i.test(id))
    if (!pool.length) return []
    const preferred = pool.includes(proto.defaultModel) ? proto.defaultModel : pool[0]
    return [preferred, ...pool.filter((id) => id !== preferred)]
  }
  const matcher = proto.id === 'claude' ? /^claude/i : null
  const pool = matcher ? models.filter((id) => matcher.test(id)) : models
  const candidates = pool.length > 0 ? pool : models
  const preferred = candidates.includes(proto.defaultModel) ? proto.defaultModel : candidates[0]
  if (!preferred) return []
  const rest = candidates.filter((id) => id !== preferred)
  return [preferred, ...rest]
}

const effectiveMobileModel = computed(() => {
  const manual = customModel.value.trim()
  if (manual) return manual
  if (liveModels.value.length > 0) {
    const verified = resolveMobileLiveModelsPool(liveModels.value, activeMobileProtocol.value)[0]
    if (verified) return verified
  }
  if (activeMobileProtocol.value) {
    const plazaFirst = extractPlazaModelsForMobileProtocol(plazaGroups.value, activeMobileProtocol.value.id)[0]
    if (plazaFirst) return plazaFirst
  }
  return activeMobileProtocol.value?.defaultModel || 'claude-sonnet-5-5'
})

const displayedMobileModelPresets = computed(() => {
  const proto = activeMobileProtocol.value
  if (!proto) return []
  if (liveModels.value.length > 0) {
    const verifiedPool = resolveMobileLiveModelsPool(liveModels.value, proto)
    if (verifiedPool.length > 0) {
      return verifiedPool.slice(0, 4)
    }
  }
  const plazaModels = extractPlazaModelsForMobileProtocol(plazaGroups.value, proto.id)
  if (plazaModels.length > 0) {
    return plazaModels.slice(0, 4)
  }
  return proto.modelPresets.slice(0, 4)
})

function selectDeviceMode(next: AgentDeviceMode) {
  manualDeviceOverride.value = next
  emit('device-change', next)
  if (!router || !route || route.path !== '/docs') return
  void router.replace({
    path: '/docs',
    query: { page: 'agent-setup', device: next },
    hash: '',
  })
}

function selectMobileProtocol(proto: MobileProtocolId) {
  if (selectedMobileProtocol.value === proto) return
  selectedMobileProtocol.value = proto
  customModel.value = ''
  autoFilledMobileModel.value = ''
  verifyResult.value = null
  verifyRunning.value = false
  if (liveModels.value.length > 0 && activeMobileProtocol.value) {
    const verified = resolveMobileLiveModelsPool(liveModels.value, activeMobileProtocol.value)[0]
    if (verified) {
      customModel.value = verified
      autoFilledMobileModel.value = verified
    }
  }
}

function parseVerifyModelsList(payload: unknown): string[] {
  const fromData = parseCcSwitchModelsList(payload)
  if (fromData.length > 0) return fromData
  if (!payload || typeof payload !== 'object') return []
  const models = (payload as { models?: unknown }).models
  if (!Array.isArray(models)) return []
  const seen = new Set<string>()
  const ids: string[] = []
  for (const item of models) {
    if (!item || typeof item !== 'object') continue
    const row = item as { name?: unknown; id?: unknown }
    const raw = typeof row.id === 'string' ? row.id : typeof row.name === 'string' ? row.name : ''
    const cleaned = raw.trim().replace(/^models\//, '')
    if (!cleaned || seen.has(cleaned)) continue
    seen.add(cleaned)
    ids.push(cleaned)
  }
  return ids
}

const shellOptions: Array<{ id: AgentShellOs; label: string }> = [
  { id: 'unix', label: 'macOS / Linux' },
  { id: 'powershell', label: 'Windows PowerShell' },
  { id: 'cmd', label: 'Windows CMD' },
]

const currentOsLabel = computed(
  () => shellOptions.find((option) => option.id === selectedOs.value)?.label ?? 'macOS / Linux',
)

const effectiveModel = computed(() => customModel.value.trim() || activeAgent.value?.defaultModel || 'claude-sonnet-4-6')

const displayedModelPresets = computed(() => {
  if (!activeAgent.value) return []
  if (liveModels.value.length > 0) {
    const preferred = pickCcSwitchModel(
      activeAgent.value.defaultModel,
      liveModels.value,
      activeAgent.value.ccSwitch.appIds[0],
    )
    const rest = liveModels.value.filter((id) => id !== preferred)
    return [preferred, ...rest].slice(0, 4)
  }
  const plazaModels = extractPlazaModelsForAgent(plazaGroups.value, activeAgent.value)
  if (plazaModels.length > 0) {
    return plazaModels.slice(0, 4)
  }
  return activeAgent.value.modelPresets.slice(0, 4)
})

const workflowFilters = computed<Array<{ key: AgentFilterKey; label: string; count: number }>>(() => {
  const agents = catalog.value.agents
  const countBy = (predicate: (agent: (typeof agents)[number]) => boolean) => agents.filter(predicate).length
  return [
    { key: 'all', label: t('docs.agentSetup.filterAll'), count: agents.length },
    { key: 'ccswitch', label: t('docs.agentSetup.filterCcSwitch'), count: countBy((a) => a.ccSwitch.supported) },
    { key: 'terminal', label: t('docs.agentSetup.workflowTerminal'), count: countBy((a) => a.workflows.includes('terminal')) },
    { key: 'ide', label: t('docs.agentSetup.workflowIde'), count: countBy((a) => a.workflows.includes('ide') || a.workflows.includes('extension')) },
    { key: 'desktop', label: t('docs.agentSetup.workflowDesktop'), count: countBy((a) => a.workflows.includes('desktop')) },
  ]
})

const filteredAgents = computed(() => {
  const agents = catalog.value.agents
  switch (activeFilter.value) {
    case 'all':
      return agents
    case 'ide':
      return agents.filter((agent) => agent.workflows.includes('ide') || agent.workflows.includes('extension'))
    case 'ccswitch':
      return agents.filter((agent) => agent.ccSwitch.supported)
    default:
      return agents.filter((agent) => agent.workflows.includes(activeFilter.value as AgentWorkflow))
  }
})

const ccSwitchFieldRows = computed(() => {
  if (!activeAgent.value) return []
  const ccs = activeAgent.value.ccSwitch
  const modelValue = customModel.value.trim() || ccs.defaultModel
  return [
    { key: 'app', label: t('docs.agentSetup.ccsFieldApp'), value: ccs.appLabel, copyable: false },
    { key: 'endpoint', label: t('docs.agentSetup.ccsFieldBaseUrl'), value: ccs.endpoint, copyable: true },
    { key: 'protocol', label: t('docs.agentSetup.ccsFieldProtocol'), value: ccs.protocolLabel, copyable: false },
    { key: 'model', label: t('docs.agentSetup.ccsFieldModel'), value: modelValue, copyable: true },
    { key: 'key', label: t('docs.agentSetup.ccsFieldKey'), value: displayApiKey.value, copyable: hasLiveKey.value },
  ]
})

const activeVerifyCommand = computed(() => {
  if (!activeAgent.value) return ''
  return activeAgent.value.verifyCommands[selectedOs.value] || activeAgent.value.verifyCommands.unix || ''
})

const rawVerifyCommand = computed(() => {
  if (!rawActiveAgent.value) return ''
  return rawActiveAgent.value.verifyCommands[selectedOs.value] || rawActiveAgent.value.verifyCommands.unix || ''
})

function stepSnippets(step: AgentSetupStep): AgentCodeSnippet[] {
  const byOs = step.snippets?.[selectedOs.value] ?? step.snippets?.unix ?? []
  const generic = step.genericSnippets ?? []
  return [...byOs, ...generic]
}

function rawSnippetCode(stepIdx: number, snippetIdx: number, fallback: string): string {
  const rawStep = rawActiveAgent.value?.manualSteps[stepIdx]
  if (!rawStep) return fallback
  return stepSnippets(rawStep)[snippetIdx]?.code ?? fallback
}

function snippetCopyLabel(snippet: AgentCodeSnippet): string {
  if (snippet.copyKind === 'command') return t('docs.agentSetup.copyCommand')
  if (snippet.copyKind === 'config') return t('docs.agentSetup.copyConfig')
  if (snippet.copyKind === 'value') return t('docs.agentSetup.copyValue')
  return t('docs.copy')
}

function splitCodeForHighlight(code: string): Array<{ text: string; isPlaceholder: boolean }> {
  if (hasLiveKey.value || !code.includes('YOUR_API_KEY')) {
    return [{ text: code, isPlaceholder: false }]
  }
  const parts = code.split('YOUR_API_KEY')
  const segments: Array<{ text: string; isPlaceholder: boolean }> = []
  parts.forEach((part, index) => {
    if (part) segments.push({ text: part, isPlaceholder: false })
    if (index < parts.length - 1) segments.push({ text: 'YOUR_API_KEY', isPlaceholder: true })
  })
  return segments
}

function requestFillKey() {
  keyBarRef.value?.requestFill()
}

function openInPageCreateKey() {
  if (props.isAuthenticated) {
    keyBarRef.value?.openCreateModal()
    return
  }
  requestFillKey()
}

function handleDemoCreateKey() {
  if (props.isAuthenticated) {
    keyBarRef.value?.openCreateModal()
    return
  }
  requestFillKey()
}

function handleDemoImportCcs(appId: string) {
  const validApp = isCcSwitchApp(appId) ? appId : undefined
  if (!hasLiveKey.value) {
    pendingCcsImportAfterKey.value = {
      defaultApp: validApp ?? activeAgent.value?.ccSwitch.appIds[0],
      allowedApps: activeAgent.value?.ccSwitch.appIds,
    }
    requestFillKey()
    return
  }
  keyBarRef.value?.openImportCcsModal({
    defaultApp: validApp ?? activeAgent.value?.ccSwitch.appIds[0],
    allowedApps: activeAgent.value?.ccSwitch.appIds,
    platform: liveKeyPlatform.value ?? activeAgent.value?.platform ?? 'anthropic',
  })
}

function triggerOverviewCcsImport() {
  if (!hasLiveKey.value) {
    pendingCcsImportAfterKey.value = {}
    requestFillKey()
    return
  }
  keyBarRef.value?.openImportCcsModal({
    platform: liveKeyPlatform.value ?? 'anthropic',
  })
}

function clearPendingCcsImport() {
  pendingCcsImportAfterKey.value = null
}

function flushPendingCcsImport() {
  const secret = liveApiKey.value.trim()
  if (!hasLiveKey.value || !secret || !pendingCcsImportAfterKey.value) return
  if (keyBarRef.value?.hasOpenKeyDialog) return
  const pending = pendingCcsImportAfterKey.value
  pendingCcsImportAfterKey.value = null
  keyBarRef.value?.openImportCcsModal({
    secret,
    defaultApp: pending.defaultApp,
    allowedApps: pending.allowedApps,
    platform: liveKeyPlatform.value ?? activeAgent.value?.platform ?? 'anthropic',
  })
}

function onCcsImported(payload?: { app: CcSwitchApp; model: string; deeplink: string }) {
  importedToCcs.value = true
  pendingCcsImportAfterKey.value = null
  const importedModel = payload?.model?.trim()
  if (
    importedModel &&
    activeAgent.value &&
    (!payload?.app || activeAgent.value.ccSwitch.appIds.includes(payload.app))
  ) {
    customModel.value = importedModel
  }
  if (!activeAgent.value) {
    activeWorkflowStep.value = 3
  }
  ccsImportFeedback.value = t('docs.agentSetup.ccsImportTriggered')
  if (ccsFeedbackTimer) clearTimeout(ccsFeedbackTimer)
  ccsFeedbackTimer = setTimeout(() => {
    ccsImportFeedback.value = ''
  }, 4000)
}

function onProviderActivated() {
  importedToCcs.value = true
}

function selectOs(os: AgentShellOs) {
  selectedOs.value = os
  osAutoDetected.value = false
}

function onModelsLoaded(models: string[], source: 'v1' | 'v1beta' = 'v1') {
  liveModels.value = models
  liveModelsSource.value = models.length ? source : null
  if (!models.length) {
    if (autoFilledMobileModel.value && customModel.value === autoFilledMobileModel.value) {
      customModel.value = ''
    }
    autoFilledMobileModel.value = ''
    return
  }
  if (activeAgent.value) {
    if (customModel.value.trim()) return
    const matched = pickCcSwitchModel(
      activeAgent.value.defaultModel,
      models,
      activeAgent.value.ccSwitch.appIds[0],
    )
    if (matched) customModel.value = matched
    return
  }
  if (activeMobileProtocol.value) {
    const current = customModel.value.trim()
    if (current && models.includes(current)) return
    const verified = resolveMobileLiveModelsPool(models, activeMobileProtocol.value, source)[0]
    if (verified) {
      customModel.value = verified
      autoFilledMobileModel.value = verified
    }
  }
}

function onKeyMeta(meta: { name: string; platform?: GroupPlatform }) {
  liveKeyPlatform.value = meta.platform
}

async function runBrowserConnectivityTest() {
  const key = liveApiKey.value.trim()
  if (!key || (!activeAgent.value && !activeMobileAgent.value)) {
    requestFillKey()
    return
  }
  const requestKey = key
  const requestProtocolId = activeMobileProtocol.value?.id
  const requestAgentId = activeAgent.value?.id
  const requestMobileAgentId = activeMobileAgent.value?.id
  verifyRunning.value = true
  verifyResult.value = null
  const isGemini = activeMobileAgent.value
    ? activeMobileProtocol.value?.id === 'gemini'
    : activeAgent.value?.id === 'gemini-cli'
  const geminiBase = activeMobileAgent.value ? catalog.value.origin : (activeAgent.value?.baseUrl || catalog.value.origin)
  const url = isGemini ? `${geminiBase}/v1beta/models` : `${catalog.value.v1BaseUrl}/models`
  const headers: Record<string, string> = isGemini
    ? { 'x-goog-api-key': key }
    : { Authorization: `Bearer ${key}` }
  const started = performance.now()
  try {
    const resp = await fetch(url, { headers })
    if (
      isUnmounted ||
      liveApiKey.value.trim() !== requestKey ||
      activeMobileProtocol.value?.id !== requestProtocolId ||
      activeAgent.value?.id !== requestAgentId ||
      activeMobileAgent.value?.id !== requestMobileAgentId
    ) {
      return
    }
    const elapsedMs = Math.max(1, Math.round(performance.now() - started))
    if (resp.ok) {
      const payload = await resp.json().catch(() => ({}))
      if (
        isUnmounted ||
        liveApiKey.value.trim() !== requestKey ||
        activeMobileProtocol.value?.id !== requestProtocolId ||
        activeAgent.value?.id !== requestAgentId ||
        activeMobileAgent.value?.id !== requestMobileAgentId
      ) {
        return
      }
      const models = parseVerifyModelsList(payload)
      if (models.length > 0) {
        onModelsLoaded(models, isGemini ? 'v1beta' : 'v1')
      }
      verifyResult.value = {
        ok: true,
        message: t('docs.agentSetup.verifyBrowserTestOk', { ms: elapsedMs, count: models.length }),
      }
    } else if (resp.status === 401) {
      verifyResult.value = { ok: false, message: t('docs.agentSetup.verifyBrowserTestErr401') }
    } else if (resp.status === 403) {
      verifyResult.value = { ok: false, message: t('docs.agentSetup.verifyBrowserTestErr403') }
    } else {
      verifyResult.value = {
        ok: false,
        message: t('docs.agentSetup.verifyBrowserTestErrOther', { detail: `HTTP ${resp.status}` }),
      }
    }
  } catch (err) {
    if (
      isUnmounted ||
      liveApiKey.value.trim() !== requestKey ||
      activeMobileProtocol.value?.id !== requestProtocolId ||
      activeAgent.value?.id !== requestAgentId ||
      activeMobileAgent.value?.id !== requestMobileAgentId
    ) {
      return
    }
    const detail = err instanceof Error ? err.message : 'Network error'
    verifyResult.value = {
      ok: false,
      message: t('docs.agentSetup.verifyBrowserTestErrOther', { detail }),
    }
  } finally {
    if (
      liveApiKey.value.trim() === requestKey &&
      activeMobileProtocol.value?.id === requestProtocolId &&
      activeAgent.value?.id === requestAgentId &&
      activeMobileAgent.value?.id === requestMobileAgentId
    ) {
      verifyRunning.value = false
    }
  }
}

function triggerDirectCcsImport() {
  if (!activeAgent.value?.ccSwitch.supported) return
  if (!hasLiveKey.value) {
    pendingCcsImportAfterKey.value = {
      defaultApp: activeAgent.value.ccSwitch.appIds[0],
      allowedApps: activeAgent.value.ccSwitch.appIds,
    }
    requestFillKey()
    return
  }
  keyBarRef.value?.openImportCcsModal({
    defaultApp: activeAgent.value.ccSwitch.appIds[0],
    allowedApps: activeAgent.value.ccSwitch.appIds,
    platform: liveKeyPlatform.value ?? activeAgent.value.platform ?? 'anthropic',
  })
}

async function copyText(id: string, text: string) {
  if (!text) return
  if (!(await copyToClipboard(text, t('docs.copied')))) return
  copiedId.value = id
  if (copiedTimer) clearTimeout(copiedTimer)
  copiedTimer = setTimeout(() => {
    copiedId.value = ''
  }, 2000)
}

const tocItems = computed<AgentTocItem[]>(() => {
  if (activeMobileAgent.value) {
    const items: AgentTocItem[] = [
      { id: 'quick-start', title: t('docs.agentSetup.quickStartTitle') },
      { id: 'verify-connection', title: t('docs.agentSetup.verifyTitle') },
    ]
    if (activeMobileAgent.value.faq.length) {
      items.push({ id: 'agent-faq', title: t('docs.agentSetup.faqTitle') })
    }
    if (activeMobileAgent.value.troubleshooting.length) {
      items.push({ id: 'agent-troubleshooting', title: t('docs.agentSetup.detailTroubleshootingTitle') })
    }
    items.push({ id: 'other-agents', title: t('docs.agentSetup.mobileOtherAppsTitle') })
    return items
  }
  if (activeAgent.value) {
    const items: AgentTocItem[] = [
      { id: 'quick-start', title: t('docs.agentSetup.quickStartTitle') },
      { id: 'verify-connection', title: t('docs.agentSetup.verifyTitle') },
    ]
    if (activeAgent.value.faq.length) {
      items.push({ id: 'agent-faq', title: t('docs.agentSetup.faqTitle') })
    }
    if (activeAgent.value.troubleshooting.length) {
      items.push({ id: 'agent-troubleshooting', title: t('docs.agentSetup.detailTroubleshootingTitle') })
    }
    items.push({ id: 'other-agents', title: t('docs.agentSetup.otherAgentsTitle') })
    return items
  }
  if (activeDevice.value === 'mobile') {
    return [
      { id: 'mobile-quickstart', title: t('docs.agentSetup.mobileQuickstartTitle') },
      { id: 'mobile-apps', title: t('docs.agentSetup.mobileAppsTitle') },
      { id: 'mobile-protocols', title: t('docs.agentSetup.mobileProtocolsTitle') },
      { id: 'mobile-faq', title: t('docs.agentSetup.mobileFaqTitle') },
    ]
  }
  return [
    { id: 'site-ccswitch-workflow', title: t('docs.agentSetup.workflowSectionTitle') },
    { id: 'pick-your-agent', title: t('docs.agentSetup.pickTitle') },
    { id: 'troubleshooting', title: t('docs.agentSetup.troubleshootingTitle') },
  ]
})

watch(
  () => liveApiKey.value.trim(),
  (nextKey, prevKey) => {
    if (nextKey === prevKey) return
    liveModels.value = []
    liveModelsSource.value = null
    verifyResult.value = null
    verifyRunning.value = false
    if (autoFilledMobileModel.value && customModel.value === autoFilledMobileModel.value) {
      customModel.value = ''
    }
    autoFilledMobileModel.value = ''
  },
)

watch(
  hasLiveKey,
  (ready) => {
    if (!ready) return
    if (!activeAgent.value && !activeMobileAgent.value && activeWorkflowStep.value <= 1) {
      activeWorkflowStep.value = 2
    }
    flushPendingCcsImport()
  },
  { flush: 'post' },
)

watch(
  [() => props.selectedDevice, () => route?.query.device],
  () => {
    manualDeviceOverride.value = null
  },
)

watch(
  () => activeMobileAgent.value?.id,
  () => {
    selectedMobileProtocol.value = activeMobileAgent.value?.defaultProtocol ?? 'openai'
    customModel.value = ''
    autoFilledMobileModel.value = ''
    verifyResult.value = null
    if (liveModels.value.length > 0 && activeMobileProtocol.value) {
      const verified = resolveMobileLiveModelsPool(liveModels.value, activeMobileProtocol.value)[0]
      if (verified) {
        customModel.value = verified
        autoFilledMobileModel.value = verified
      }
    }
  },
  { immediate: true },
)

watch(
  [() => props.siteName, () => catalog.value.origin, () => liveApiKey.value, isSubsite],
  () => {
    magpieFallback.value = null
    clearMagpieFallbackWatch()
  },
)

watch(
  () => activeAgent.value?.id,
  () => {
    customModel.value = ''
    verifyResult.value = null
    ccsImportFeedback.value = ''
    magpieFallback.value = null
    clearMagpieFallbackWatch()
    setupMode.value = 'manual'
    if (liveModels.value.length > 0 && activeAgent.value) {
      const matched = pickCcSwitchModel(
        activeAgent.value.defaultModel,
        liveModels.value,
        activeAgent.value.ccSwitch.appIds[0],
      )
      if (matched) customModel.value = matched
    }
  },
  { immediate: true },
)

watch(
  tocItems,
  (items) => {
    emit('toc-change', items)
  },
  { immediate: true },
)

const modelPlazaEnabled = computed(() => appStore?.cachedPublicSettings?.model_plaza_enabled === true)

async function loadSitePlazaModels() {
  if (!modelPlazaEnabled.value || isUnmounted) return
  plazaAbort?.abort()
  plazaAbort = new AbortController()
  try {
    const res = await getModelPlaza({ signal: plazaAbort.signal })
    if (!isUnmounted && Array.isArray(res?.groups)) {
      plazaGroups.value = res.groups
    }
  } catch {
    // Public docs degrade silently to static fallback presets when Model Plaza is disabled or unreachable.
  }
}

watch(
  modelPlazaEnabled,
  (enabled) => {
    if (enabled && plazaGroups.value.length === 0) {
      void loadSitePlazaModels()
    }
  },
  { immediate: true },
)

onMounted(() => {
  if (typeof navigator !== 'undefined' && /win/i.test(navigator.platform || navigator.userAgent || '')) {
    selectedOs.value = 'powershell'
    osAutoDetected.value = true
  }
})

onBeforeUnmount(() => {
  isUnmounted = true
  if (copiedTimer) clearTimeout(copiedTimer)
  if (ccsFeedbackTimer) clearTimeout(ccsFeedbackTimer)
  plazaAbort?.abort()
  clearMagpieFallbackWatch()
})
</script>

<style scoped>
.agent-details summary::-webkit-details-marker {
  display: none;
}

/* Tactile press feedback across buttons, tabs, filter pills and interactive cards (emil-design-eng). */
.agent-setup :is(button, a[data-testid^='agent-'], [role='tab']):not(:disabled):not(.ccswitch-app-demo *) {
  transition:
    transform 150ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    background-color 150ms ease,
    border-color 150ms ease,
    color 150ms ease,
    box-shadow 160ms ease;
}

.agent-setup :is(button, a[data-testid^='agent-'], [role='tab']):not(:disabled):not(.ccswitch-app-demo *):active {
  transform: scale(0.97);
}

.agent-card-interactive {
  transition:
    transform 160ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    border-color 150ms ease,
    background-color 150ms ease,
    box-shadow 160ms ease;
}

.agent-card-interactive:active {
  transform: scale(0.985);
}

@media (hover: hover) and (pointer: fine) {
  .agent-card-interactive:hover {
    transform: translateY(-2px);
    border-color: rgb(59 130 246 / 0.5);
    box-shadow: var(--app-shadow-card);
  }
}

@media (prefers-reduced-motion: reduce) {
  .agent-setup :is(button, a[data-testid^='agent-'], [role='tab']):not(.ccswitch-app-demo *):active,
  .agent-card-interactive:hover,
  .agent-card-interactive:active {
    transform: none;
  }
}
</style>
