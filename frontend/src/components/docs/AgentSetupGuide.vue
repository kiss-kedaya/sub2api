<template>
  <div class="agent-setup min-w-0" data-testid="agent-setup-guide">
    <!-- ==================== MOBILE CLIENT DETAIL VIEW ==================== -->
    <template v-if="activeMobileAgent && activeMobileProtocol">
      <div class="mb-6">
        <router-link
          :to="overviewLocation"
          data-testid="agent-back-all"
          class="inline-flex min-h-10 items-center gap-2 text-[15px] font-medium text-muted transition-colors hover:text-primary"
        >
          <UIcon name="i-kubai-arrow-left" class="size-4" aria-hidden="true" />
          <span>{{ t('docs.agentSetup.mobileAllAppsBack') }}</span>
        </router-link>
      </div>

      <!-- Mobile Detail Hero -->
      <header class="mb-9 border-b border-default pb-9" data-testid="agent-detail-header">
        <div class="flex flex-wrap items-start gap-4 sm:gap-5">
          <div class="flex h-14 w-14 shrink-0 items-center justify-center rounded-2xl border border-default bg-muted">
            <AgentBrandIcon :icon-key="activeMobileAgent.iconKey" size="lg" />
          </div>
          <div class="min-w-0 flex-1">
            <div class="flex flex-wrap items-center gap-2">
              <span class="inline-flex items-center gap-1 rounded-md bg-primary/10 px-2.5 py-0.5 text-xs font-medium text-primary">
                <UIcon name="i-kubai-smartphone" class="size-3.5" aria-hidden="true" />
                <span>{{ activeMobileAgent.platformsLabel }}</span>
              </span>
              <span class="rounded-md bg-success/10 px-2.5 py-0.5 text-xs font-medium text-success">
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
                class="rounded-md bg-warning/10 px-2.5 py-0.5 text-xs font-medium text-warning"
              >
                {{ activeMobileAgent.statusBadge }}
              </span>
            </div>
            <h1 class="mt-3 text-balance text-[30px] font-semibold leading-[1.15] tracking-[-0.03em] text-highlighted sm:text-[40px]">
              {{ activeMobileAgent.name }} + {{ siteName }}
            </h1>
            <p class="mt-3.5 max-w-2xl text-[16px] leading-[1.68] text-muted sm:text-[17px]">
              {{ activeMobileAgent.description }}
            </p>
          </div>
        </div>

        <!-- Official Direct Downloads -->
        <div class="mt-6" data-testid="mobile-download-links">
          <p class="mb-2.5 text-xs font-semibold uppercase tracking-wide text-muted">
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
              class="inline-flex min-h-11 items-center gap-2 rounded-xl px-4 text-[13.5px] font-medium transition-colors sm:min-h-10"
              :class="dl.primary
                ? 'bg-primary text-inverted shadow-xs hover:bg-primary/90'
                : 'border border-default bg-default text-highlighted hover:border-accented hover:bg-muted'"
            >
              <UIcon name="i-kubai-download" class="size-3.5" aria-hidden="true" />
              <span>{{ dl.label }}</span>
              <UIcon name="i-kubai-external-link" class="size-3.5" aria-hidden="true" />
            </a>
          </div>
        </div>

        <!-- Key CTA & Secondary Links -->
        <div class="mt-5 flex flex-wrap items-center gap-x-5 gap-y-2.5 text-[14px] text-muted">
          <UButton
            v-if="isAuthenticated"
            type="button"
            color="neutral"
            variant="outline"
            size="md"
            icon="i-kubai-key-round"
            data-testid="agent-detail-keys-cta"
            class="min-h-10 rounded-xl px-3.5 text-[13.5px] font-medium"
            @click="openInPageCreateKey"
          >
            {{ t('docs.agentSetup.goCreateKeyAndImport') }}
          </UButton>
          <router-link
            v-else
            :to="keysActionPath"
            data-testid="agent-detail-keys-cta"
            class="inline-flex min-h-10 items-center gap-1.5 rounded-xl border border-default bg-default px-3.5 text-[13.5px] font-medium text-highlighted transition-colors hover:bg-muted"
          >
            <UIcon name="i-kubai-key-round" class="size-3.5" aria-hidden="true" />
            <span>{{ t('docs.agentSetup.signInForKey') }}</span>
          </router-link>
          <router-link
            v-if="isAuthenticated"
            to="/keys"
            data-testid="agent-detail-manage-keys"
            class="inline-flex items-center gap-1.5 transition-colors hover:text-highlighted"
          >
            <UIcon name="i-kubai-key-round" class="size-3.5" aria-hidden="true" />
            <span>{{ t('docs.agentSetup.manageAllKeys') }}</span>
          </router-link>
          <router-link to="/model-plaza" class="inline-flex items-center gap-1.5 transition-colors hover:text-highlighted">
            <UIcon name="i-kubai-layout-grid" class="size-3.5" aria-hidden="true" />
            <span>{{ t('docs.agentSetup.browseModelPlaza') }}</span>
          </router-link>
          <router-link :to="usageActionPath" class="inline-flex items-center gap-1.5 transition-colors hover:text-highlighted">
            <UIcon name="i-kubai-chart-bar-increasing" class="size-3.5" aria-hidden="true" />
            <span>{{ t('docs.agentSetup.openUsageRecords') }}</span>
          </router-link>
        </div>
      </header>

      <!-- Mobile Quick Summary Strip (No CCS column, full break-all Base URL) -->
      <section
        class="mb-10 grid grid-cols-1 gap-4 rounded-3xl border border-default bg-muted/75 p-4 sm:p-5 md:grid-cols-3"
        :aria-label="t('docs.agentSetup.siteSummaryLabel')"
      >
        <div class="min-w-0 rounded-2xl border border-default bg-default p-4 sm:p-4.5">
          <span class="block text-xs font-medium text-dimmed">{{ t('docs.agentSetup.mobileSupportedPlatformsLabel') }}</span>
          <p class="mt-2 text-[15px] font-semibold leading-6 text-highlighted">{{ activeMobileAgent.platformsLabel }}</p>
          <p class="mt-1 text-xs leading-5 text-success">{{ t('docs.agentSetup.mobileNoCcsBadge') }}</p>
        </div>

        <div class="min-w-0 rounded-2xl border border-default bg-default p-4 sm:p-4.5">
          <span class="block text-xs font-medium text-dimmed">{{ t('docs.agentSetup.recommendedGroupLabel') }}</span>
          <p class="mt-2 text-[14.5px] font-semibold leading-6 text-highlighted">{{ activeMobileProtocol.siteGroupAdvice }}</p>
        </div>

        <div class="min-w-0 rounded-2xl border border-default bg-default p-4 sm:p-4.5">
          <div class="flex items-center justify-between gap-2">
            <span class="text-xs font-medium text-dimmed">{{ t('docs.agentSetup.recommendedBaseUrl') }}</span>
            <UButton
              type="button"
              color="neutral"
              variant="outline"
              size="xs"
              :icon="copiedId === 'mobile-summary-baseurl' ? 'i-kubai-check' : 'i-kubai-copy'"
              data-testid="agent-copy-baseurl"
              class="min-h-10 shrink-0 rounded-lg px-3 text-xs font-medium"
              @click="copyText('mobile-summary-baseurl', activeMobileProtocol.baseUrl)"
            >
              {{ copiedId === 'mobile-summary-baseurl' ? t('docs.copied') : t('docs.agentSetup.copyValue') }}
            </UButton>
          </div>
          <code data-testid="mobile-summary-baseurl" class="mt-2 block break-all font-mono text-[14px] font-semibold text-highlighted">{{ activeMobileProtocol.baseUrl }}</code>
          <p class="mt-1.5 text-xs leading-5 text-muted">{{ activeMobileProtocol.ruleNote }}</p>
        </div>
      </section>

      <!-- Mobile Setup Steps (No Shell OS selector, No CC Switch) -->
      <section id="quick-start" data-testid="mobile-detail-quickstart" class="mb-14 scroll-mt-36">
        <h2 class="mb-5 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[28px]">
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
        <div class="mb-7 max-w-3xl space-y-4 rounded-2xl border border-default bg-default p-4 shadow-(--app-shadow-card) dark:border-accented/85 sm:p-5">
          <div>
            <span class="block text-xs font-medium text-muted">
              {{ t('docs.agentSetup.mobileProtocolSelectLabel') }}
            </span>
            <div
              data-testid="mobile-protocol-tabs"
              role="tablist"
              :aria-label="t('docs.agentSetup.mobileProtocolSelectLabel')"
              class="mt-2.5 grid grid-cols-1 gap-1.5 rounded-xl border border-default bg-muted p-1 sm:grid-cols-3"
            >
              <UButton
                v-for="proto in activeMobileAgent.protocols"
                :key="proto.id"
                type="button"
                role="tab"
                :color="activeMobileProtocol.id === proto.id ? 'primary' : 'neutral'"
                :variant="activeMobileProtocol.id === proto.id ? 'solid' : 'ghost'"
                size="sm"
                :data-testid="`mobile-protocol-${proto.id}`"
                :aria-selected="activeMobileProtocol.id === proto.id"
                class="min-h-11 justify-between gap-2 rounded-lg px-3 py-2 text-left text-[13.5px] font-medium sm:min-h-10 sm:justify-center"
                @click="selectMobileProtocol(proto.id)"
              >
                <span class="truncate">{{ proto.label }}</span>
                <span
                  v-if="proto.badge"
                  class="shrink-0 rounded-md px-1.5 py-0.5 text-[10.5px] font-medium"
                  :class="activeMobileProtocol.id === proto.id
                    ? 'bg-default/20 text-inverted'
                    : 'bg-elevated text-toned'"
                >
                  {{ proto.badge }}
                </span>
              </UButton>
            </div>
          </div>

          <!-- Protocol Pitfall Warning (e.g. Chatbox Gemini bare origin) -->
          <div
            v-if="activeMobileProtocol.pitfallNote"
            data-testid="mobile-protocol-pitfall"
            class="flex items-start gap-2.5 rounded-xl border border-warning/30 bg-warning/10 px-3.5 py-3 text-[13px] leading-6 text-default"
          >
            <UIcon name="i-kubai-triangle-alert" class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
            <span>{{ activeMobileProtocol.pitfallNote }}</span>
          </div>

          <!-- Model Picker -->
          <div>
            <label for="mobile-model-input" class="block text-xs font-medium text-muted">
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
                class="h-10 w-full rounded-xl border border-default bg-muted/70 px-3.5 font-mono text-[13px] text-highlighted outline-hidden transition-colors focus:border-primary focus:bg-default focus:ring-2 focus:ring-primary/20"
              />
              <div class="flex flex-wrap items-center gap-1.5">
                <UButton
                  v-for="preset in displayedMobileModelPresets"
                  :key="preset"
                  type="button"
                  :color="effectiveMobileModel === preset ? 'primary' : 'neutral'"
                  :variant="effectiveMobileModel === preset ? 'soft' : 'outline'"
                  size="xs"
                  class="min-h-9 rounded-lg px-2.5 py-1 font-mono text-xs"
                  :class="effectiveMobileModel === preset ? 'ring-1 ring-inset ring-primary/50' : ''"
                  @click="customModel = preset"
                >
                  {{ preset }}
                </UButton>
              </div>
            </div>
          </div>
        </div>

        <!-- Step-by-Step Mobile Walkthrough -->
        <ol class="ml-3.5 space-y-8 border-l border-default pl-6 sm:pl-7">
          <li v-for="(step, idx) in activeMobileAgent.setupSteps" :key="step.title" class="relative">
            <span class="absolute -left-[38.5px] top-0.5 flex h-7 w-7 items-center justify-center rounded-full border border-accented bg-default font-mono text-xs font-semibold text-default sm:-left-[42.5px]">
              {{ idx + 1 }}
            </span>
            <h3 class="text-[18px] font-semibold tracking-[-0.015em] text-highlighted sm:text-[19px]">{{ step.title }}</h3>
            <p class="mt-2 max-w-2xl text-[14.5px] leading-7 text-muted sm:text-[15px]">{{ step.description }}</p>

            <!-- Live Protocol-Aware Copyable Parameter Card -->
            <div
              v-if="step.showProtocolParams"
              data-testid="mobile-protocol-param-card"
              class="mt-4 max-w-3xl overflow-hidden rounded-2xl border border-default bg-default shadow-2xs dark:border-accented/85"
            >
              <div class="flex flex-wrap items-center justify-between gap-2 border-b border-default bg-muted/85 px-4 py-3 sm:px-4.5">
                <span class="text-[14px] font-semibold text-highlighted">
                  {{ t('docs.agentSetup.mobileProtocolParamTitle', { app: activeMobileAgent.name, protocol: activeMobileProtocol.label }) }}
                </span>
                <span class="rounded-md bg-primary/10 px-2 py-0.5 text-xs font-medium text-primary">
                  {{ t('docs.agentSetup.mobileProtocolParamBadge') }}
                </span>
              </div>

              <div class="divide-y divide-default">
                <!-- Row 1: API Mode -->
                <div class="flex flex-col gap-2 px-4 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4 sm:px-4.5">
                  <span class="min-w-[140px] shrink-0 text-[13.5px] font-medium text-muted">
                    {{ t('docs.agentSetup.mobileFieldApiMode') }}
                  </span>
                  <div class="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-2">
                    <code class="break-all rounded-lg bg-elevated px-2.5 py-1 font-mono text-[13px] font-medium text-highlighted">
                      {{ activeMobileProtocol.apiModeLabel }}
                    </code>
                    <span class="shrink-0 rounded-md bg-elevated px-2.5 py-1 text-[11px] font-medium text-muted">
                      {{ t('docs.agentSetup.paramSelectHint') }}
                    </span>
                  </div>
                </div>

                <!-- Row 2: Base URL (NEVER truncated) -->
                <div class="flex flex-col gap-2 px-4 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4 sm:px-4.5">
                  <div class="min-w-[140px] shrink-0">
                    <span class="text-[13.5px] font-medium text-muted">
                      {{ t('docs.agentSetup.mobileFieldBaseUrl') }}
                    </span>
                    <p v-if="activeMobileProtocol.apiPathHint" class="mt-0.5 text-xs text-dimmed">
                      {{ activeMobileProtocol.apiPathHint }}
                    </p>
                  </div>
                  <div class="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-2.5">
                    <code
                      data-testid="mobile-protocol-baseurl"
                      class="min-w-0 flex-1 break-all font-mono text-[13.5px] font-semibold text-highlighted"
                    >{{ activeMobileProtocol.baseUrl }}</code>
                    <UButton
                      type="button"
                      color="neutral"
                      variant="outline"
                      size="xs"
                      :icon="copiedId === 'mobile-proto-baseurl' ? 'i-kubai-check' : 'i-kubai-copy'"
                      data-testid="mobile-copy-protocol-baseurl"
                      class="min-h-10 shrink-0 rounded-xl px-3.5 text-xs font-medium"
                      @click="copyText('mobile-proto-baseurl', activeMobileProtocol.baseUrl)"
                    >
                      {{ copiedId === 'mobile-proto-baseurl' ? t('docs.copied') : t('docs.agentSetup.copyValue') }}
                    </UButton>
                  </div>
                </div>

                <!-- Row 3: API Key -->
                <div class="flex flex-col gap-2 px-4 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4 sm:px-4.5">
                  <span class="min-w-[140px] shrink-0 text-[13.5px] font-medium text-muted">
                    {{ t('docs.agentSetup.mobileFieldApiKey') }}
                  </span>
                  <div v-if="hasLiveKey" class="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-2.5">
                    <div class="flex min-w-0 flex-1 items-center gap-2">
                      <span class="h-2 w-2 shrink-0 rounded-full bg-success" aria-hidden="true" />
                      <code
                        data-testid="mobile-protocol-apikey-value"
                        class="min-w-0 break-all font-mono text-[13.5px] font-medium text-highlighted"
                      >{{ displayApiKey }}</code>
                    </div>
                    <UButton
                      type="button"
                      color="neutral"
                      variant="outline"
                      size="xs"
                      :icon="copiedId === 'mobile-proto-apikey' ? 'i-kubai-check' : 'i-kubai-copy'"
                      data-testid="mobile-copy-protocol-apikey"
                      class="min-h-10 shrink-0 rounded-xl px-3.5 text-xs font-medium"
                      @click="copyText('mobile-proto-apikey', liveApiKey.trim())"
                    >
                      {{ copiedId === 'mobile-proto-apikey' ? t('docs.copied') : t('docs.agentSetup.copyValue') }}
                    </UButton>
                  </div>
                  <div v-else class="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-2.5">
                    <span class="text-xs text-muted">
                      {{ t('docs.agentSetup.paramKeyMissingHint') }}
                    </span>
                    <UButton
                      type="button"
                      color="primary"
                      variant="soft"
                      size="xs"
                      icon="i-kubai-key-round"
                      data-testid="mobile-fill-key-btn"
                      class="min-h-10 shrink-0 rounded-xl px-3.5 text-xs font-medium"
                      @click="requestFillKey"
                    >
                      {{ t('docs.agentSetup.paramKeyMissingBtn') }}
                    </UButton>
                  </div>
                </div>

                <!-- Row 4: Recommended Model -->
                <div class="flex flex-col gap-2 px-4 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4 sm:px-4.5">
                  <span class="min-w-[140px] shrink-0 text-[13.5px] font-medium text-muted">
                    {{ t('docs.agentSetup.mobileFieldModel') }}
                  </span>
                  <div class="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-2.5">
                    <code class="min-w-0 flex-1 break-all font-mono text-[13.5px] font-medium text-highlighted">
                      {{ effectiveMobileModel }}
                    </code>
                    <UButton
                      type="button"
                      color="neutral"
                      variant="outline"
                      size="xs"
                      :icon="copiedId === 'mobile-proto-model' ? 'i-kubai-check' : 'i-kubai-copy'"
                      data-testid="mobile-copy-protocol-model"
                      class="min-h-10 shrink-0 rounded-xl px-3.5 text-xs font-medium"
                      @click="copyText('mobile-proto-model', effectiveMobileModel)"
                    >
                      {{ copiedId === 'mobile-proto-model' ? t('docs.copied') : t('docs.agentSetup.copyValue') }}
                    </UButton>
                  </div>
                </div>

                <!-- Extra app-specific switches (e.g. Chatbox Improve Network Compatibility) -->
                <div
                  v-for="(extraRow, eIdx) in activeMobileProtocol.extraRows ?? []"
                  :key="`extra-${eIdx}-${extraRow.label}`"
                  class="flex flex-col gap-2 px-4 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4 sm:px-4.5"
                >
                  <span class="min-w-[140px] shrink-0 text-[13.5px] font-medium text-muted">
                    {{ extraRow.label }}
                  </span>
                  <span class="inline-flex min-w-0 items-center rounded-lg bg-primary/10 px-3 py-1.5 text-[13px] font-medium text-primary">
                    {{ extraRow.value }}
                  </span>
                </div>
              </div>

              <p class="border-t border-default bg-muted/60 px-4 py-3 text-[13px] leading-6 text-muted sm:px-4.5">
                {{ activeMobileProtocol.ruleNote }}
              </p>
            </div>

            <!-- Optional Step Callout -->
            <div
              v-if="step.calloutText"
              class="mt-4 max-w-3xl rounded-2xl border p-4 text-[13.5px] leading-6 text-default"
              :class="step.calloutTone === 'warning'
                ? 'border-warning/30 bg-warning/10'
                : 'border-primary/25 bg-primary/10'"
            >
              <p v-if="step.calloutTitle" class="font-semibold text-highlighted">{{ step.calloutTitle }}</p>
              <p class="mt-1 text-toned">{{ step.calloutText }}</p>
            </div>
          </li>
        </ol>
      </section>

      <!-- Mobile In-Browser Connectivity Verification (No terminal fallback clutter) -->
      <section id="verify-connection" class="mb-14 scroll-mt-36">
        <h2 class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[28px]">
          {{ t('docs.agentSetup.verifyTitle') }}
        </h2>
        <p class="mt-2.5 max-w-2xl text-[15px] leading-7 text-muted">
          {{ t('docs.agentSetup.verifyDesc') }}
        </p>

        <div
          data-testid="agent-browser-verify"
          class="mt-5 mb-7 max-w-3xl rounded-2xl border border-default bg-default p-4 shadow-(--app-shadow-card) dark:border-accented/85 sm:p-5"
        >
          <div class="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
            <div class="min-w-0 flex-1">
              <h3 class="text-[15px] font-semibold text-highlighted">
                {{ t('docs.agentSetup.verifyBrowserTestTitle') }}
              </h3>
              <p class="mt-1 text-[13.5px] leading-6 text-muted">
                {{ t('docs.agentSetup.verifyBrowserTestDesc') }}
              </p>
              <div class="mt-2 text-xs text-muted">
                <span class="block">{{ t('docs.agentSetup.mobileVerifyEndpointLabel') }}</span>
                <code data-testid="mobile-verify-endpoint" class="mt-1 inline-block max-w-full overflow-x-auto whitespace-nowrap rounded-md bg-elevated px-2 py-1 font-mono text-[12px] text-default">
                  GET {{ mobileVerifyEndpointUrl }}
                </code>
              </div>
            </div>
            <UButton
              type="button"
              :color="hasLiveKey ? 'primary' : 'neutral'"
              :variant="hasLiveKey ? 'solid' : 'outline'"
              size="md"
              :icon="verifyRunning ? 'i-kubai-rotate-cw' : hasLiveKey ? 'i-kubai-play' : 'i-kubai-key-round'"
              :ui="{ leadingIcon: verifyRunning ? 'animate-spin motion-reduce:animate-none' : '' }"
              data-testid="agent-browser-verify-btn"
              :disabled="verifyRunning"
              class="min-h-10 w-full shrink-0 justify-center rounded-xl px-4 text-[13.5px] font-medium sm:w-auto"
              @click="hasLiveKey ? runBrowserConnectivityTest() : requestFillKey()"
            >
              {{ verifyRunning ? t('docs.agentSetup.verifyBrowserTesting') : hasLiveKey ? t('docs.agentSetup.verifyBrowserTestBtn') : t('docs.agentSetup.verifyBrowserTestNeedKey') }}
            </UButton>
          </div>

          <div
            v-if="verifyResult"
            data-testid="agent-browser-verify-result"
            class="mt-4 rounded-xl border px-4 py-3 text-[13.5px] leading-6"
            :class="verifyResult.ok
              ? 'border-success/30 bg-success/10 text-success'
              : 'border-error/30 bg-error/10 text-error'"
            role="status"
          >
            {{ verifyResult.message }}
          </div>
        </div>

        <h3 class="mb-3.5 text-[18px] font-semibold text-highlighted">
          {{ t('docs.agentSetup.examplePromptsTitle') }}
        </h3>
        <div class="max-w-3xl space-y-3">
          <div
            v-for="(prompt, pIdx) in activeMobileAgent.examplePrompts"
            :key="pIdx"
            class="flex items-start justify-between gap-3 rounded-2xl border border-default bg-default px-4 py-3.5 sm:px-5 sm:py-4"
          >
            <p class="text-[14.5px] leading-7 text-default sm:text-[15px]">{{ prompt }}</p>
            <UButton
              type="button"
              color="neutral"
              variant="ghost"
              size="sm"
              square
              :icon="copiedId === `mobile-prompt-${pIdx}` ? 'i-kubai-check' : 'i-kubai-copy'"
              class="min-h-10 min-w-10 shrink-0 justify-center rounded-lg"
              :aria-label="t('docs.agentSetup.copyValue')"
              @click="copyText(`mobile-prompt-${pIdx}`, prompt)"
            />
          </div>
        </div>

        <details
          v-if="activeMobileAgent.tips.length"
          class="agent-details group mt-6 max-w-3xl rounded-2xl border border-primary/25 bg-primary/10"
        >
          <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-4.5 py-3.5 text-[15px] font-semibold text-highlighted sm:px-5">
            <span>{{ t('docs.agentSetup.tipsTitle') }}</span>
            <UIcon name="i-kubai-chevron-down" class="size-4 shrink-0 text-primary transition-transform group-open:rotate-180" aria-hidden="true" />
          </summary>
          <ul class="list-disc space-y-2 border-t border-primary/20 px-4.5 pb-4.5 pt-3.5 pl-9 text-[14.5px] leading-7 text-default sm:px-5 sm:pl-10 sm:text-[15px]">
            <li v-for="tip in activeMobileAgent.tips" :key="tip">{{ tip }}</li>
          </ul>
        </details>
      </section>

      <!-- Mobile Client FAQ -->
      <section v-if="activeMobileAgent.faq.length" id="agent-faq" class="mb-12 scroll-mt-36">
        <h2 class="mb-5 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[28px]">
          {{ t('docs.agentSetup.faqTitle') }}
        </h2>
        <div class="max-w-3xl space-y-3">
          <details
            v-for="item in activeMobileAgent.faq"
            :key="item.question"
            class="agent-details group rounded-2xl border border-default bg-default"
          >
            <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-4.5 py-4 text-[15.5px] font-medium text-highlighted sm:px-5 sm:text-[16px]">
              <span>{{ item.question }}</span>
              <UIcon name="i-kubai-chevron-down" class="size-4 shrink-0 text-dimmed transition-transform group-open:rotate-180" aria-hidden="true" />
            </summary>
            <div class="border-t border-default px-4.5 py-4 text-[14.5px] leading-7 text-muted sm:px-5 sm:text-[15px]">
              {{ item.answer }}
            </div>
          </details>
        </div>
      </section>

      <!-- Mobile Client Troubleshooting -->
      <section v-if="activeMobileAgent.troubleshooting.length" id="agent-troubleshooting" class="mb-12 scroll-mt-36">
        <h2 class="mb-5 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[28px]">
          {{ t('docs.agentSetup.detailTroubleshootingTitle') }}
        </h2>
        <div class="max-w-3xl space-y-3">
          <details
            v-for="item in activeMobileAgent.troubleshooting"
            :key="item.question"
            class="agent-details group rounded-2xl border border-default bg-default"
          >
            <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-4.5 py-4 text-[15.5px] font-medium text-highlighted sm:px-5 sm:text-[16px]">
              <span>{{ item.question }}</span>
              <UIcon name="i-kubai-chevron-down" class="size-4 shrink-0 text-dimmed transition-transform group-open:rotate-180" aria-hidden="true" />
            </summary>
            <div class="border-t border-default px-4.5 py-4 text-[14.5px] leading-7 text-muted sm:px-5 sm:text-[15px]">
              {{ item.answer }}
            </div>
          </details>
        </div>
      </section>

      <!-- Other Mobile Clients (strictly isolated from Desktop Agents) -->
      <section id="other-agents" class="mb-4 scroll-mt-36 border-t border-default pt-10">
        <h2 class="mb-6 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[28px]">
          {{ t('docs.agentSetup.mobileOtherAppsTitle') }}
        </h2>
        <div class="grid grid-cols-1 gap-4 sm:grid-cols-3" data-testid="mobile-other-agents-grid">
          <router-link
            v-for="other in otherMobileAgents"
            :key="other.id"
            :to="agentLocation(other.id)"
            class="agent-card-interactive group flex min-w-0 flex-col justify-between rounded-2xl border border-default bg-default p-5"
          >
            <div class="min-w-0">
              <div class="flex min-w-0 items-center gap-3">
                <span class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-default bg-muted">
                  <AgentBrandIcon :icon-key="other.iconKey" size="md" />
                </span>
                <div class="min-w-0">
                  <p class="truncate text-[16px] font-semibold text-highlighted">{{ other.name }}</p>
                  <p class="truncate text-xs text-muted">{{ other.platformsLabel }}</p>
                </div>
              </div>
              <p class="mt-3 line-clamp-2 text-[14px] leading-6 text-muted">{{ other.summary }}</p>
            </div>
            <span class="mt-4 inline-flex items-center gap-1.5 text-[14px] font-medium text-primary">
              <span>{{ t('docs.agentSetup.viewGuide') }}</span>
              <UIcon name="i-kubai-arrow-right" class="size-3.5 transition-transform group-hover:translate-x-0.5" aria-hidden="true" />
            </span>
          </router-link>
        </div>

        <div class="mt-6 flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-default bg-muted/70 px-4.5 py-3.5 text-[13.5px]">
          <span class="text-muted">{{ t('docs.agentSetup.mobileSwitchToDesktopHint') }}</span>
          <router-link
            :to="{ path: '/docs', query: { page: 'agent-setup', device: 'desktop' } }"
            class="inline-flex items-center gap-1.5 font-medium text-primary hover:underline"
          >
            <span>{{ t('docs.agentSetup.mobileSwitchToDesktopLink') }}</span>
            <UIcon name="i-kubai-arrow-right" class="size-3.5" aria-hidden="true" />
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
          class="inline-flex items-center gap-2 text-[15px] font-medium text-muted transition-colors hover:text-primary"
        >
          <UIcon name="i-kubai-arrow-left" class="size-4" aria-hidden="true" />
          <span>{{ t('docs.agentSetup.allAgents') }}</span>
        </router-link>
      </div>

      <!-- Detail hero -->
      <header class="mb-10 border-b border-default pb-10" data-testid="agent-detail-header">
        <div class="flex flex-wrap items-start gap-5">
          <div class="flex h-14 w-14 shrink-0 items-center justify-center rounded-2xl border border-default bg-muted">
            <AgentBrandIcon :icon-key="activeAgent.iconKey" :platform="activeAgent.platform" size="lg" />
          </div>
          <div class="min-w-0 flex-1">
            <h1 class="text-balance text-[34px] font-semibold leading-[1.14] tracking-[-0.03em] text-highlighted sm:text-[42px]">
              {{ activeAgent.name }} + {{ siteName }}
            </h1>
            <p class="mt-4 max-w-2xl text-[17px] leading-[1.68] text-muted">
              {{ activeAgent.description }}
            </p>
          </div>
        </div>

        <!-- Primary Actions -->
        <div class="mt-7 flex flex-wrap items-center gap-3">
          <UButton
            v-if="isAuthenticated"
            type="button"
            color="primary"
            variant="solid"
            size="md"
            icon="i-kubai-key-round"
            data-testid="agent-detail-keys-cta"
            class="h-10 rounded-xl px-5 text-[14px] font-medium shadow-xs"
            @click="openInPageCreateKey"
          >
            {{ t('docs.agentSetup.goCreateKeyAndImport') }}
          </UButton>
          <router-link
            v-else
            :to="keysActionPath"
            data-testid="agent-detail-keys-cta"
            class="inline-flex h-10 items-center gap-2 rounded-xl bg-primary px-5 text-[14px] font-medium text-inverted shadow-xs transition-colors hover:bg-primary/90"
          >
            <UIcon name="i-kubai-key-round" class="size-4" aria-hidden="true" />
            <span>{{ t('docs.agentSetup.signInForKey') }}</span>
          </router-link>
          <a
            v-if="activeAgent.ccSwitch.supported"
            :href="catalog.ccSwitchUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="inline-flex h-10 items-center gap-2 rounded-xl border border-default bg-default px-4 text-[14px] font-medium text-highlighted transition-colors hover:border-accented hover:bg-muted"
          >
            <AgentBrandIcon icon-key="ccswitch" size="sm" />
            <span>{{ t('docs.agentSetup.downloadCcSwitch') }}</span>
            <UIcon name="i-kubai-external-link" class="size-3.5" aria-hidden="true" />
          </a>
          <a
            :href="MAGPIE_DOWNLOAD_URL"
            target="_blank"
            rel="noopener noreferrer"
            data-testid="agent-detail-download-magpie"
            class="inline-flex h-10 items-center gap-2 rounded-xl border border-default bg-default px-4 text-[14px] font-medium text-highlighted transition-colors hover:border-accented hover:bg-muted"
          >
            <AgentBrandIcon icon-key="magpie" size="sm" />
            <span>{{ t('docs.agentSetup.downloadMagpie') }}</span>
            <UIcon name="i-kubai-external-link" class="size-3.5" aria-hidden="true" />
          </a>
          <a
            :href="activeAgent.officialDocsUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="inline-flex h-10 items-center gap-1.5 rounded-xl px-4 text-[14px] font-medium text-muted transition-colors hover:bg-elevated hover:text-highlighted"
          >
            <span>{{ t('docs.agentSetup.officialDocs') }}</span>
            <UIcon name="i-kubai-external-link" class="size-3.5" aria-hidden="true" />
          </a>
        </div>

        <div class="mt-4 flex flex-wrap items-center gap-x-6 gap-y-2 text-[14px] text-muted">
          <router-link
            v-if="isAuthenticated"
            to="/keys"
            data-testid="agent-detail-manage-keys"
            class="inline-flex items-center gap-1.5 transition-colors hover:text-highlighted"
          >
            <UIcon name="i-kubai-key-round" class="size-3.5" aria-hidden="true" />
            <span>{{ t('docs.agentSetup.manageAllKeys') }}</span>
          </router-link>
          <router-link to="/model-plaza" class="inline-flex items-center gap-1.5 transition-colors hover:text-highlighted">
            <UIcon name="i-kubai-layout-grid" class="size-3.5" aria-hidden="true" />
            <span>{{ t('docs.agentSetup.browseModelPlaza') }}</span>
          </router-link>
          <router-link :to="usageActionPath" class="inline-flex items-center gap-1.5 transition-colors hover:text-highlighted">
            <UIcon name="i-kubai-chart-bar-increasing" class="size-3.5" aria-hidden="true" />
            <span>{{ t('docs.agentSetup.openUsageRecords') }}</span>
          </router-link>
          <span class="font-mono text-xs text-dimmed">{{ activeAgent.protocolLabel }}</span>
        </div>
      </header>

      <!-- Site Quick Summary Strip -->
      <section
        class="mb-10 grid grid-cols-1 gap-4 rounded-3xl border border-default bg-muted/75 p-5 md:grid-cols-3"
        :aria-label="t('docs.agentSetup.siteSummaryLabel')"
      >
        <div class="min-w-0 rounded-2xl border border-default bg-default p-4.5">
          <span class="block text-xs font-medium text-dimmed">{{ t('docs.agentSetup.recommendedGroupLabel') }}</span>
          <p class="mt-2 text-[15px] font-semibold leading-6 text-highlighted">{{ activeAgent.siteGroupAdvice }}</p>
        </div>

        <div class="min-w-0 rounded-2xl border border-default bg-default p-4.5">
          <span class="block text-xs font-medium text-dimmed">{{ t('docs.agentSetup.ccsAppSelectionLabel') }}</span>
          <p class="mt-2 font-mono text-[15px] font-semibold leading-6 text-highlighted">{{ activeAgent.ccSwitch.appLabel }}</p>
        </div>

        <div class="min-w-0 rounded-2xl border border-default bg-default p-4.5">
          <div class="flex items-center justify-between gap-2">
            <span class="text-xs font-medium text-dimmed">{{ t('docs.agentSetup.recommendedBaseUrl') }}</span>
            <UButton
              type="button"
              color="neutral"
              variant="ghost"
              size="xs"
              :icon="copiedId === 'agent-base-url' ? 'i-kubai-check' : 'i-kubai-copy'"
              data-testid="agent-copy-baseurl"
              class="rounded-lg px-2.5 py-1 text-xs font-medium"
              @click="copyText('agent-base-url', activeAgent.baseUrl)"
            >
              {{ copiedId === 'agent-base-url' ? t('docs.copied') : t('docs.agentSetup.copyValue') }}
            </UButton>
          </div>
          <code class="mt-2 block break-all font-mono text-[14px] font-semibold text-highlighted sm:truncate">{{ activeAgent.baseUrl }}</code>
          <p class="mt-1.5 text-xs leading-5 text-muted">{{ activeAgent.baseUrlRule }}</p>
        </div>
      </section>

      <!-- Main Setup Section: Manual First (Default) + Compact CC Switch 1-Click Tab -->
      <section id="quick-start" class="mb-16 scroll-mt-36">
        <div class="mb-6 flex flex-wrap items-center justify-between gap-4">
          <h2 class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[28px]">
            {{ t('docs.agentSetup.quickStartTitle') }}
          </h2>

          <div
            class="inline-flex flex-wrap rounded-xl border border-default bg-elevated/80 p-1"
            role="tablist"
            :aria-label="t('docs.agentSetup.setupMethodLabel')"
          >
            <UButton
              type="button"
              role="tab"
              color="neutral"
              variant="ghost"
              size="sm"
              icon="i-kubai-terminal"
              data-testid="setup-mode-manual"
              :aria-selected="setupMode === 'manual'"
              class="h-9 rounded-lg px-3.5 text-[13.5px] font-medium"
              :class="setupMode === 'manual'
                ? 'bg-default text-highlighted shadow-xs ring-1 ring-default hover:bg-default'
                : 'text-muted hover:text-highlighted'"
              @click="setupMode = 'manual'"
            >
              {{ t('docs.agentSetup.modeManual') }}
            </UButton>
            <UButton
              v-if="activeAgent.ccSwitch.supported"
              type="button"
              role="tab"
              color="neutral"
              variant="ghost"
              size="sm"
              data-testid="setup-mode-ccswitch"
              :aria-selected="setupMode === 'ccswitch'"
              class="h-9 gap-1.5 rounded-lg px-3.5 text-[13.5px] font-medium"
              :class="setupMode === 'ccswitch'
                ? 'bg-default text-highlighted shadow-xs ring-1 ring-default hover:bg-default'
                : 'text-muted hover:text-highlighted'"
              @click="setupMode = 'ccswitch'"
            >
              <AgentBrandIcon icon-key="ccswitch" size="sm" inherit-color />
              <span>{{ t('docs.agentSetup.modeCcSwitchShort') }}</span>
            </UButton>
            <UButton
              type="button"
              role="tab"
              color="neutral"
              variant="ghost"
              size="sm"
              data-testid="setup-mode-magpie"
              :aria-selected="setupMode === 'magpie'"
              class="h-9 gap-1.5 rounded-lg px-3.5 text-[13.5px] font-medium"
              :class="setupMode === 'magpie'
                ? 'bg-default text-highlighted shadow-xs ring-1 ring-default hover:bg-default'
                : 'text-muted hover:text-highlighted'"
              @click="setupMode = 'magpie'"
            >
              <AgentBrandIcon icon-key="magpie" size="sm" inherit-color />
              <span>{{ t('docs.agentSetup.modeMagpieShort') }}</span>
            </UButton>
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
          <div class="flex max-w-3xl flex-wrap items-start justify-between gap-5 rounded-xl border border-default bg-default p-5 shadow-(--app-shadow-card) dark:border-accented/85">
            <div>
              <div class="flex items-center gap-2">
                <span class="text-xs font-medium text-muted">{{ t('docs.agentSetup.shellSelector') }}</span>
                <span v-if="osAutoDetected" class="rounded-md bg-elevated px-2 py-0.5 text-[10.5px] text-muted">
                  {{ t('docs.agentSetup.beginnerOsAutoHint') }}
                </span>
              </div>
              <div class="mt-2 inline-flex flex-wrap gap-1 rounded-xl border border-default bg-muted p-1" role="group" :aria-label="t('docs.agentSetup.shellSelector')">
                <UButton
                  v-for="os in shellOptions"
                  :key="os.id"
                  type="button"
                  :color="selectedOs === os.id ? 'primary' : 'neutral'"
                  :variant="selectedOs === os.id ? 'solid' : 'ghost'"
                  size="xs"
                  :data-testid="`agent-os-${os.id}`"
                  :aria-pressed="selectedOs === os.id"
                  class="rounded-lg px-3 py-1.5 text-[13px] font-medium"
                  @click="selectOs(os.id)"
                >
                  {{ os.label }}
                </UButton>
              </div>
            </div>

            <div class="min-w-[260px] flex-1">
              <label for="agent-model-input" class="block text-xs font-medium text-muted">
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
                  class="h-10 w-full rounded-xl border border-default bg-muted/70 px-3.5 font-mono text-[13px] text-highlighted outline-hidden transition-colors focus:border-primary focus:bg-default focus:ring-2 focus:ring-primary/20"
                />
                <div class="flex flex-wrap items-center gap-1.5">
                  <UButton
                    v-for="preset in displayedModelPresets"
                    :key="preset"
                    type="button"
                    :color="effectiveModel === preset ? 'primary' : 'neutral'"
                    :variant="effectiveModel === preset ? 'soft' : 'outline'"
                    size="xs"
                    class="rounded-lg px-2.5 py-1.5 font-mono text-xs"
                    :class="effectiveModel === preset ? 'ring-1 ring-inset ring-primary/50' : ''"
                    @click="customModel = preset"
                  >
                    {{ preset }}
                  </UButton>
                </div>
              </div>
              <p class="mt-2 text-xs text-muted">
                {{ t('docs.agentSetup.beginnerModelHint') }}
              </p>
            </div>
          </div>

          <ol class="ml-3.5 space-y-9 border-l border-default pl-7">
            <li v-for="(step, idx) in activeAgent.manualSteps" :key="step.title" class="relative">
              <span class="absolute -left-[42.5px] top-0.5 flex h-7 w-7 items-center justify-center rounded-full border border-accented bg-default font-mono text-xs font-semibold text-default">
                {{ idx + 1 }}
              </span>
              <h3 class="text-[19px] font-semibold tracking-[-0.015em] text-highlighted">{{ step.title }}</h3>
              <p class="mt-2 max-w-2xl text-[15px] leading-7 text-muted">{{ step.description }}</p>

              <!-- Structured GUI Form Parameter Cards (Per-Row Copy, Zero Useless Whole-Block "Copy Code") -->
              <div
                v-for="(card, cIdx) in step.paramCards ?? []"
                :key="`${idx}-card-${cIdx}-${card.title}`"
                :data-testid="`agent-param-card-${idx}-${cIdx}`"
                class="mt-4 max-w-3xl overflow-hidden rounded-2xl border border-default bg-default shadow-2xs dark:border-accented/85"
              >
                <div class="flex flex-wrap items-center justify-between gap-2 border-b border-default bg-muted/85 px-4.5 py-3">
                  <span class="text-[14px] font-semibold text-highlighted">{{ card.title }}</span>
                  <span
                    v-if="card.badge"
                    class="rounded-md bg-primary/10 px-2 py-0.5 text-xs font-medium text-primary"
                  >
                    {{ card.badge }}
                  </span>
                </div>

                <div class="divide-y divide-default">
                  <div
                    v-for="(row, rIdx) in card.rows"
                    :key="`${cIdx}-row-${rIdx}-${row.label}`"
                    class="flex flex-col gap-2 px-4.5 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4"
                  >
                    <div class="min-w-[165px] shrink-0">
                      <span class="text-[13.5px] font-medium text-muted">{{ row.label }}</span>
                      <p v-if="row.hint" class="mt-0.5 text-xs text-dimmed">{{ row.hint }}</p>
                    </div>

                    <!-- Special API Key row: never ask beginners to manually edit YOUR_API_KEY -->
                    <template v-if="row.kind === 'apiKey'">
                      <div v-if="hasLiveKey" class="flex min-w-0 flex-1 items-center justify-between gap-3">
                        <div class="flex min-w-0 items-center gap-2">
                          <span class="h-2 w-2 shrink-0 rounded-full bg-success" aria-hidden="true" />
                          <code
                            :data-testid="`param-apikey-value-${idx}-${cIdx}-${rIdx}`"
                            class="min-w-0 truncate font-mono text-[13.5px] font-medium text-highlighted"
                          >{{ displayApiKey }}</code>
                          <span class="hidden shrink-0 rounded-md bg-success/10 px-2 py-0.5 text-[11px] font-medium text-success sm:inline">
                            {{ t('docs.agentSetup.paramKeyAutoFilled') }}
                          </span>
                        </div>
                        <UButton
                          type="button"
                          color="neutral"
                          variant="outline"
                          size="xs"
                          :icon="copiedId === `param-${idx}-${cIdx}-${rIdx}` ? 'i-kubai-check' : 'i-kubai-copy'"
                          :data-testid="`agent-copy-param-${idx}-${cIdx}-${rIdx}`"
                          class="shrink-0 rounded-lg px-3 py-1.5 text-xs font-medium"
                          @click="copyText(`param-${idx}-${cIdx}-${rIdx}`, liveApiKey.trim())"
                        >
                          {{ copiedId === `param-${idx}-${cIdx}-${rIdx}` ? t('docs.copied') : t('docs.agentSetup.copyValue') }}
                        </UButton>
                      </div>

                      <div v-else class="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-2.5">
                        <span class="text-xs text-muted">
                          {{ t('docs.agentSetup.paramKeyMissingHint') }}
                        </span>
                        <UButton
                          type="button"
                          color="primary"
                          variant="soft"
                          size="xs"
                          icon="i-kubai-key-round"
                          :data-testid="`param-fill-key-btn-${idx}-${cIdx}-${rIdx}`"
                          class="shrink-0 rounded-lg px-3 py-1.5 text-xs font-medium"
                          @click="requestFillKey"
                        >
                          {{ t('docs.agentSetup.paramKeyMissingBtn') }}
                        </UButton>
                      </div>
                    </template>

                    <!-- Dropdown / non-copyable selection row -->
                    <template v-else-if="row.kind === 'select' || !row.copyable">
                      <div class="flex min-w-0 flex-1 items-center justify-between gap-3">
                        <code class="min-w-0 truncate rounded-lg bg-elevated px-2.5 py-1 font-mono text-[13px] font-medium text-highlighted">
                          {{ row.value }}
                        </code>
                        <span class="shrink-0 rounded-md bg-elevated px-2.5 py-1 text-[11px] font-medium text-muted">
                          {{ t('docs.agentSetup.paramSelectHint') }}
                        </span>
                      </div>
                    </template>

                    <!-- Individual copyable parameter row (URL / Model ID / etc.) -->
                    <template v-else>
                      <div class="flex min-w-0 flex-1 items-center justify-between gap-3">
                        <code class="min-w-0 truncate font-mono text-[13.5px] font-medium text-highlighted">
                          {{ row.value }}
                        </code>
                        <UButton
                          type="button"
                          color="neutral"
                          variant="outline"
                          size="xs"
                          :icon="copiedId === `param-${idx}-${cIdx}-${rIdx}` ? 'i-kubai-check' : 'i-kubai-copy'"
                          :data-testid="`agent-copy-param-${idx}-${cIdx}-${rIdx}`"
                          class="shrink-0 rounded-lg px-3 py-1.5 text-xs font-medium"
                          @click="copyText(`param-${idx}-${cIdx}-${rIdx}`, row.value)"
                        >
                          {{ copiedId === `param-${idx}-${cIdx}-${rIdx}` ? t('docs.copied') : t('docs.agentSetup.copyValue') }}
                        </UButton>
                      </div>
                    </template>
                  </div>
                </div>

                <p v-if="card.note" class="border-t border-default bg-muted/60 px-4.5 py-3 text-[13px] leading-6 text-muted">
                  {{ card.note }}
                </p>
              </div>

              <!-- Real Pasteable Code / Config Snippets (JSON, TOML, Shell commands) -->
              <div
                v-for="(snippet, sIdx) in stepSnippets(step)"
                :key="`${idx}-${sIdx}-${snippet.label}`"
                class="mt-4 max-w-3xl overflow-hidden rounded-2xl border border-default bg-muted/70 dark:border-accented/85 dark:bg-muted"
              >
                <div class="flex items-center justify-between gap-2 border-b border-default bg-elevated/60 px-4 py-2.5">
                  <span class="min-w-0 truncate font-mono text-xs text-toned">{{ snippet.path || snippet.label }}</span>
                  <UButton
                    type="button"
                    color="neutral"
                    variant="ghost"
                    size="xs"
                    :icon="copiedId === `manual-${idx}-${sIdx}` ? 'i-kubai-check' : 'i-kubai-copy'"
                    :data-testid="`agent-copy-step-${idx}-${sIdx}`"
                    class="shrink-0 rounded-lg px-3 py-1 text-xs font-medium"
                    @click="copyText(`manual-${idx}-${sIdx}`, rawSnippetCode(idx, sIdx, snippet.code))"
                  >
                    {{ copiedId === `manual-${idx}-${sIdx}` ? t('docs.copied') : snippetCopyLabel(snippet) }}
                  </UButton>
                </div>

                <!-- Gentle inline reminder if snippet still has unfilled API key placeholder -->
                <div
                  v-if="!hasLiveKey && snippet.code.includes('YOUR_API_KEY')"
                  class="flex flex-wrap items-center justify-between gap-2 border-b border-default bg-elevated/80 px-4 py-2 text-xs text-default"
                >
                  <span>{{ t('docs.agentSetup.snippetKeyWarning') }}</span>
                  <UButton
                    type="button"
                    color="primary"
                    variant="solid"
                    size="xs"
                    icon="i-kubai-key-round"
                    class="shrink-0 rounded-lg px-3 py-1 text-[11.5px] font-medium"
                    @click="requestFillKey"
                  >
                    {{ t('docs.agentSetup.snippetFillKeyBtn') }}
                  </UButton>
                </div>

                <pre class="overflow-x-auto p-5 font-mono text-[13.5px] leading-7 text-default"><code><template v-for="(seg, segIdx) in splitCodeForHighlight(snippet.code)" :key="segIdx"><button v-if="seg.isPlaceholder" type="button" class="mx-0.5 inline rounded bg-primary/12 px-1.5 py-0.5 font-mono text-[12.5px] font-semibold text-primary underline decoration-primary/50 underline-offset-2 transition-colors hover:bg-primary/20" @click="requestFillKey">{{ seg.text }}</button><template v-else>{{ seg.text }}</template></template></code></pre>
                <p v-if="snippet.note" class="border-t border-default px-5 py-3 text-[13px] leading-6 text-muted">
                  {{ snippet.note }}
                </p>
              </div>
            </li>
          </ol>
        </div>

        <!-- Mode C: Magpie 1-Click Panel for this Agent -->
        <div v-else-if="setupMode === 'magpie'" data-testid="agent-magpie-panel" class="max-w-3xl space-y-6">
          <div class="rounded-2xl border border-default bg-default p-5 shadow-2xs dark:border-accented/85">
            <div class="flex flex-wrap items-start justify-between gap-4">
              <div class="min-w-0 flex-1">
                <div class="flex items-center gap-2.5">
                  <AgentBrandIcon icon-key="magpie" size="sm" />
                  <h3 class="text-[18px] font-semibold text-highlighted">
                    {{ t('docs.agentSetup.magpieDetailTitle', { agent: activeAgent.name }) }}
                  </h3>
                </div>
                <p class="mt-1.5 text-[14.5px] leading-6 text-muted">
                  {{ t('docs.agentSetup.magpieDetailDesc', { siteName, agent: activeAgent.name }) }}
                </p>
              </div>
            </div>

            <div class="mt-5 flex flex-wrap items-center gap-3">
              <a
                v-if="hasLiveKey && magpieLinks.appUrl"
                :href="magpieLinks.appUrl"
                data-testid="agent-direct-magpie-import"
                class="inline-flex h-10 items-center gap-2 rounded-full bg-inverted px-5 text-[14px] font-medium text-inverted shadow-xs transition-opacity hover:opacity-90"
                @click="onMagpieDeeplinkClick(magpieLinks.appUrl, magpieLinks.webUrl)"
              >
                <AgentBrandIcon icon-key="magpie" size="sm" />
                <span>{{ t('connectHub.magpie.importBtn') }}</span>
              </a>
              <template v-else>
                <UButton
                  type="button"
                  color="neutral"
                  variant="solid"
                  size="md"
                  icon="i-kubai-key-round"
                  data-testid="agent-direct-magpie-fill-key"
                  class="h-10 rounded-full px-5 text-[14px] font-medium shadow-xs"
                  @click="requestFillKey"
                >
                  {{ t('docs.agentSetup.magpieNeedKeyBtn') }}
                </UButton>
                <a
                  v-if="magpieLinksNoKey.appUrl"
                  :href="magpieLinksNoKey.appUrl"
                  data-testid="agent-direct-magpie-nokey"
                  class="inline-flex h-10 items-center gap-1.5 rounded-xl border border-default bg-default px-4 text-[13.5px] font-medium text-default transition-colors hover:bg-muted"
                  @click="onMagpieDeeplinkClick(magpieLinksNoKey.appUrl, magpieLinksNoKey.webUrl)"
                >
                  <span>{{ t('connectHub.magpie.importWithoutKeyBtn') }}</span>
                </a>
              </template>
              <a
                :href="MAGPIE_DOWNLOAD_URL"
                target="_blank"
                rel="noopener noreferrer"
                class="inline-flex h-10 items-center gap-1.5 rounded-xl border border-default bg-default px-4 text-[13.5px] font-medium text-default transition-colors hover:bg-muted"
              >
                <span>{{ t('docs.agentSetup.downloadMagpie') }}</span>
                <UIcon name="i-kubai-external-link" class="size-3.5" aria-hidden="true" />
              </a>
            </div>

            <div
              v-if="magpieFallback"
              data-testid="docs-magpie-fallback"
              class="mt-4 space-y-2.5 rounded-xl border border-primary/25 bg-primary/10 p-3.5 text-xs text-default"
            >
              <p class="leading-5">{{ t('connectHub.magpie.fallbackHint') }}</p>
              <div class="flex flex-wrap items-center gap-2">
                <a
                  :href="magpieFallback.appUrl"
                  class="inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-default bg-default px-3 text-xs font-medium text-highlighted transition-colors hover:bg-muted"
                  @click="onMagpieDeeplinkClick(magpieFallback.appUrl, magpieFallback.webUrl)"
                >
                  <span>{{ t('connectHub.magpie.retryOpen') }}</span>
                </a>
                <UButton
                  type="button"
                  color="neutral"
                  variant="outline"
                  size="xs"
                  :icon="copiedId === 'docs-magpie-deeplink' ? 'i-kubai-check' : 'i-kubai-copy'"
                  class="min-h-8 rounded-lg px-3 text-xs font-medium"
                  @click="copyText('docs-magpie-deeplink', magpieFallback.appUrl)"
                >
                  {{ copiedId === 'docs-magpie-deeplink' ? t('connectHub.magpie.deeplinkCopied') : t('connectHub.magpie.copyDeeplink') }}
                </UButton>
                <a
                  v-if="magpieFallback.webUrl"
                  :href="magpieFallback.webUrl"
                  target="_blank"
                  rel="noopener noreferrer"
                  class="inline-flex min-h-8 items-center gap-1 rounded-lg border border-default bg-default px-3 text-xs font-medium text-default transition-colors hover:bg-muted"
                >
                  <span>{{ t('connectHub.magpie.openWebImport') }}</span>
                  <UIcon name="i-kubai-external-link" class="size-3.5" aria-hidden="true" />
                </a>
              </div>
            </div>
          </div>

          <!-- Launch Command -->
          <div class="overflow-hidden rounded-2xl border border-default bg-muted/70 dark:border-accented/85 dark:bg-muted">
            <div class="flex items-center justify-between border-b border-default bg-elevated/60 px-4 py-2.5">
              <span class="font-mono text-xs text-muted">{{ t('docs.agentSetup.launchCommandLabel') }}</span>
              <UButton
                type="button"
                color="neutral"
                variant="ghost"
                size="xs"
                :icon="copiedId === 'magpie-launch' ? 'i-kubai-check' : 'i-kubai-copy'"
                class="rounded-lg px-3 py-1 text-xs font-medium"
                @click="copyText('magpie-launch', activeAgent.launchCommand)"
              >
                {{ copiedId === 'magpie-launch' ? t('docs.copied') : t('docs.agentSetup.copyCommand') }}
              </UButton>
            </div>
            <pre class="overflow-x-auto p-4.5 font-mono text-[13.5px] leading-7 text-default"><code>{{ activeAgent.launchCommand }}</code></pre>
          </div>
        </div>

        <!-- Mode B (SECONDARY): Compact Agent-Specific CC Switch 1-Click Panel (No Duplication with Overview) -->
        <div v-else data-testid="agent-ccswitch-panel" class="max-w-3xl space-y-6">
          <div class="rounded-2xl border border-default bg-default p-5 shadow-2xs dark:border-accented/85">
            <div class="flex flex-wrap items-start justify-between gap-4">
              <div class="min-w-0 flex-1">
                <div class="flex items-center">
                  <h3 class="text-[18px] font-semibold text-highlighted">
                    {{ t('docs.agentSetup.ccsCompactTitle', { agent: activeAgent.name }) }}
                  </h3>
                  <HelpTooltip
                    trigger="auto"
                    :content="t('docs.agentSetup.ccsCompactDesc')"
                    :aria-label="t('docs.agentSetup.ccsCompactTitle', { agent: activeAgent.name })"
                    width-class="w-72"
                  />
                </div>
                <p class="mt-1.5 text-[14px] leading-6 text-muted">
                  {{ activeAgent.ccSwitch.installNote }}
                </p>
              </div>
            </div>

            <div class="mt-5 flex flex-wrap items-center gap-3">
              <UButton
                type="button"
                color="primary"
                variant="solid"
                size="md"
                icon="i-kubai-zap"
                data-testid="agent-direct-ccs-import"
                class="h-10 rounded-xl px-5 text-[14px] font-medium shadow-xs"
                @click="triggerDirectCcsImport"
              >
                {{ hasLiveKey ? t('docs.agentSetup.ccsDirectImportBtn') : t('docs.agentSetup.ccsDirectImportNeedKeyBtn') }}
              </UButton>
              <router-link
                :to="{
                  path: '/docs',
                  query: deviceQueryParam ? { page: 'agent-setup', device: deviceQueryParam } : { page: 'agent-setup' },
                  hash: '#site-ccswitch-workflow',
                }"
                class="inline-flex h-10 items-center gap-1.5 rounded-xl border border-default bg-default px-4 text-[13.5px] font-medium text-default transition-colors hover:bg-muted"
              >
                <span>{{ t('docs.agentSetup.ccsViewFullWalkthrough') }}</span>
                <UIcon name="i-kubai-arrow-right" class="size-3.5" aria-hidden="true" />
              </router-link>
            </div>

            <p v-if="ccsImportFeedback" class="mt-3 text-xs font-medium text-success" role="status">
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
          <div class="overflow-hidden rounded-2xl border border-default bg-muted/70 dark:border-accented/85 dark:bg-muted">
            <div class="flex items-center justify-between border-b border-default bg-elevated/60 px-4 py-2.5">
              <span class="font-mono text-xs text-muted">{{ t('docs.agentSetup.launchCommandLabel') }}</span>
              <UButton
                type="button"
                color="neutral"
                variant="ghost"
                size="xs"
                :icon="copiedId === 'ccs-launch' ? 'i-kubai-check' : 'i-kubai-copy'"
                class="rounded-lg px-3 py-1 text-xs font-medium"
                @click="copyText('ccs-launch', activeAgent.launchCommand)"
              >
                {{ copiedId === 'ccs-launch' ? t('docs.copied') : t('docs.agentSetup.copyCommand') }}
              </UButton>
            </div>
            <pre class="overflow-x-auto p-4.5 font-mono text-[13.5px] leading-7 text-default"><code>{{ activeAgent.launchCommand }}</code></pre>
          </div>

          <!-- Collapsible fallback if user needs manual fields in CC Switch -->
          <details class="agent-details group rounded-2xl border border-default bg-default">
            <summary class="flex cursor-pointer list-none items-center justify-between gap-3 px-5 py-3.5 text-[14px] font-medium text-default">
              <span>{{ t('docs.agentSetup.ccsManualFieldsToggle') }}</span>
              <UIcon name="i-kubai-chevron-down" class="size-4 shrink-0 text-dimmed transition-transform group-open:rotate-180" aria-hidden="true" />
            </summary>
            <div class="divide-y divide-default border-t border-default">
              <div
                v-for="row in ccSwitchFieldRows"
                :key="row.key"
                class="flex flex-wrap items-center justify-between gap-3 px-4.5 py-3 text-[13.5px]"
              >
                <span class="w-32 shrink-0 font-medium text-muted">{{ row.label }}</span>
                <template v-if="row.key === 'key' && !hasLiveKey">
                  <UButton
                    type="button"
                    color="primary"
                    variant="soft"
                    size="xs"
                    icon="i-kubai-key-round"
                    class="rounded-lg px-3 py-1 text-xs font-medium"
                    @click="requestFillKey"
                  >
                    {{ t('docs.agentSetup.paramKeyMissingBtn') }}
                  </UButton>
                </template>
                <template v-else>
                  <code class="min-w-0 flex-1 truncate font-mono text-[13px] text-highlighted">{{ row.value }}</code>
                  <UButton
                    v-if="row.copyable"
                    type="button"
                    color="neutral"
                    variant="ghost"
                    size="xs"
                    :icon="copiedId === `ccs-field-${row.key}` ? 'i-kubai-check' : 'i-kubai-copy'"
                    class="shrink-0 rounded-lg px-2.5 py-1 text-xs"
                    :aria-label="t('docs.agentSetup.copyValue')"
                    @click="copyText(`ccs-field-${row.key}`, row.key === 'key' ? liveApiKey.trim() : row.value)"
                  >
                    {{ copiedId === `ccs-field-${row.key}` ? t('docs.copied') : t('docs.agentSetup.copyValue') }}
                  </UButton>
                </template>
              </div>
            </div>
          </details>
        </div>
      </section>

      <!-- Verify & Example Prompts -->
      <section id="verify-connection" class="mb-16 scroll-mt-36">
        <h2 class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[28px]">
          {{ t('docs.agentSetup.verifyTitle') }}
        </h2>
        <p class="mt-2.5 max-w-2xl text-[15px] leading-7 text-muted">
          {{ t('docs.agentSetup.verifyDesc') }}
        </p>

        <!-- Beginner-Friendly 1-Click In-Browser Connectivity Test -->
        <div
          data-testid="agent-browser-verify"
          class="mt-5 mb-6 max-w-3xl rounded-xl border border-default bg-default p-5 shadow-(--app-shadow-card) dark:border-accented/85"
        >
          <div class="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
            <div class="min-w-0 flex-1">
              <h3 class="text-[15px] font-semibold text-highlighted">
                {{ t('docs.agentSetup.verifyBrowserTestTitle') }}
              </h3>
              <p class="mt-1 text-[13.5px] leading-6 text-muted">
                {{ t('docs.agentSetup.verifyBrowserTestDesc') }}
              </p>
            </div>
            <UButton
              type="button"
              :color="hasLiveKey ? 'primary' : 'neutral'"
              :variant="hasLiveKey ? 'solid' : 'outline'"
              size="md"
              :icon="verifyRunning ? 'i-kubai-rotate-cw' : hasLiveKey ? 'i-kubai-play' : 'i-kubai-key-round'"
              :ui="{ leadingIcon: verifyRunning ? 'animate-spin motion-reduce:animate-none' : '' }"
              data-testid="agent-browser-verify-btn"
              :disabled="verifyRunning"
              class="h-10 w-full shrink-0 justify-center rounded-xl px-4 text-[13.5px] font-medium sm:w-auto"
              @click="hasLiveKey ? runBrowserConnectivityTest() : requestFillKey()"
            >
              {{ verifyRunning ? t('docs.agentSetup.verifyBrowserTesting') : hasLiveKey ? t('docs.agentSetup.verifyBrowserTestBtn') : t('docs.agentSetup.verifyBrowserTestNeedKey') }}
            </UButton>
          </div>

          <div
            v-if="verifyResult"
            data-testid="agent-browser-verify-result"
            class="mt-4 rounded-xl border px-4 py-3 text-[13.5px] leading-6"
            :class="verifyResult.ok
              ? 'border-success/30 bg-success/10 text-success'
              : 'border-error/30 bg-error/10 text-error'"
            role="status"
          >
            {{ verifyResult.message }}
          </div>
        </div>

        <!-- Optional Terminal Verify Command (Cleanly Wrapped, Auto-Filled Key) -->
        <div v-if="activeVerifyCommand" class="mb-8 max-w-3xl">
          <p class="mb-2.5 text-xs font-medium text-muted">
            {{ t('docs.agentSetup.verifyTerminalFallbackLabel') }}
          </p>
          <div class="overflow-hidden rounded-2xl border border-default bg-muted/70 dark:border-accented/85 dark:bg-muted">
            <div class="flex items-center justify-between gap-2 border-b border-default bg-elevated/60 px-4 py-2.5">
              <span class="font-mono text-xs text-muted">{{ currentOsLabel }}</span>
              <UButton
                type="button"
                color="neutral"
                variant="ghost"
                size="xs"
                :icon="copiedId === 'agent-verify' ? 'i-kubai-check' : 'i-kubai-copy'"
                data-testid="agent-copy-verify"
                class="rounded-lg px-3 py-1 text-xs font-medium"
                @click="copyText('agent-verify', rawVerifyCommand)"
              >
                {{ copiedId === 'agent-verify' ? t('docs.copied') : t('docs.agentSetup.copyCommand') }}
              </UButton>
            </div>
            <div
              v-if="!hasLiveKey && activeVerifyCommand.includes('YOUR_API_KEY')"
              class="flex flex-wrap items-center justify-between gap-2 border-b border-default bg-elevated/80 px-4 py-2 text-xs text-default"
            >
              <span>{{ t('docs.agentSetup.snippetKeyWarning') }}</span>
              <UButton
                type="button"
                color="primary"
                variant="solid"
                size="xs"
                icon="i-kubai-key-round"
                class="shrink-0 rounded-lg px-3 py-1 text-[11.5px] font-medium"
                @click="requestFillKey"
              >
                {{ t('docs.agentSetup.snippetFillKeyBtn') }}
              </UButton>
            </div>
            <pre class="whitespace-pre-wrap break-all p-5 font-mono text-[13.5px] leading-7 text-default"><code><template v-for="(seg, segIdx) in splitCodeForHighlight(activeVerifyCommand)" :key="segIdx"><button v-if="seg.isPlaceholder" type="button" class="mx-0.5 inline rounded bg-primary/12 px-1.5 py-0.5 font-mono text-[12.5px] font-semibold text-primary underline decoration-primary/50 underline-offset-2 transition-colors hover:bg-primary/20" @click="requestFillKey">{{ seg.text }}</button><template v-else>{{ seg.text }}</template></template></code></pre>
          </div>
        </div>

        <h3 class="mb-3.5 text-[18px] font-semibold text-highlighted">
          {{ t('docs.agentSetup.examplePromptsTitle') }}
        </h3>
        <div class="max-w-3xl space-y-3">
          <div
            v-for="(prompt, pIdx) in activeAgent.examplePrompts"
            :key="pIdx"
            class="flex items-start justify-between gap-4 rounded-2xl border border-default bg-default px-5 py-4"
          >
            <p class="text-[15px] leading-7 text-default">{{ prompt }}</p>
            <UButton
              type="button"
              color="neutral"
              variant="ghost"
              size="xs"
              square
              :icon="copiedId === `prompt-${pIdx}` ? 'i-kubai-check' : 'i-kubai-copy'"
              class="shrink-0 justify-center rounded-lg p-2"
              :aria-label="t('docs.agentSetup.copyValue')"
              @click="copyText(`prompt-${pIdx}`, prompt)"
            />
          </div>
        </div>

        <details
          v-if="activeAgent.tips.length"
          class="agent-details group mt-7 max-w-3xl rounded-2xl border border-primary/25 bg-primary/10"
        >
          <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-5 py-3.5 text-[15px] font-semibold text-highlighted">
            <span>{{ t('docs.agentSetup.tipsTitle') }}</span>
            <UIcon name="i-kubai-chevron-down" class="size-4 shrink-0 text-primary transition-transform group-open:rotate-180" aria-hidden="true" />
          </summary>
          <ul class="list-disc space-y-2 border-t border-primary/20 px-5 pb-5 pt-3.5 pl-10 text-[15px] leading-7 text-default">
            <li v-for="tip in activeAgent.tips" :key="tip">{{ tip }}</li>
          </ul>
        </details>
      </section>

      <!-- FAQ -->
      <section v-if="activeAgent.faq.length" id="agent-faq" class="mb-14 scroll-mt-36">
        <h2 class="mb-5 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[28px]">
          {{ t('docs.agentSetup.faqTitle') }}
        </h2>
        <div class="max-w-3xl space-y-3">
          <details
            v-for="item in activeAgent.faq"
            :key="item.question"
            class="agent-details group rounded-2xl border border-default bg-default"
          >
            <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-5 py-4 text-[16px] font-medium text-highlighted">
              <span>{{ item.question }}</span>
              <UIcon name="i-kubai-chevron-down" class="size-4 shrink-0 text-dimmed transition-transform group-open:rotate-180" aria-hidden="true" />
            </summary>
            <div class="border-t border-default px-5 py-4 text-[15px] leading-7 text-muted">
              {{ item.answer }}
            </div>
          </details>
        </div>
      </section>

      <!-- Troubleshooting -->
      <section v-if="activeAgent.troubleshooting.length" id="agent-troubleshooting" class="mb-14 scroll-mt-36">
        <h2 class="mb-5 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[28px]">
          {{ t('docs.agentSetup.detailTroubleshootingTitle') }}
        </h2>
        <div class="max-w-3xl space-y-3">
          <details
            v-for="item in activeAgent.troubleshooting"
            :key="item.question"
            class="agent-details group rounded-2xl border border-default bg-default"
          >
            <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-5 py-4 text-[16px] font-medium text-highlighted">
              <span>{{ item.question }}</span>
              <UIcon name="i-kubai-chevron-down" class="size-4 shrink-0 text-dimmed transition-transform group-open:rotate-180" aria-hidden="true" />
            </summary>
            <div class="border-t border-default px-5 py-4 text-[15px] leading-7 text-muted">
              {{ item.answer }}
            </div>
          </details>
        </div>
      </section>

      <!-- Other Agents -->
      <section id="other-agents" class="mb-4 scroll-mt-36 border-t border-default pt-10">
        <h2 class="mb-6 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[28px]">
          {{ t('docs.agentSetup.otherAgentsTitle') }}
        </h2>
        <div class="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
          <router-link
            v-for="other in otherAgents"
            :key="other.id"
            :to="agentLocation(other.id)"
            class="agent-card-interactive group flex min-w-0 flex-col justify-between rounded-2xl border border-default bg-default p-5"
          >
            <div class="min-w-0">
              <div class="flex min-w-0 items-center gap-3">
                <span class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-default bg-muted">
                  <AgentBrandIcon :icon-key="other.iconKey" :platform="other.platform" size="md" />
                </span>
                <p class="truncate text-[16px] font-semibold text-highlighted">{{ other.name }}</p>
              </div>
              <p class="mt-3 line-clamp-2 text-[14px] leading-6 text-muted">{{ other.summary }}</p>
            </div>
            <span class="mt-4 inline-flex items-center gap-1.5 text-[14px] font-medium text-primary">
              <span>{{ t('docs.agentSetup.viewGuide') }}</span>
              <UIcon name="i-kubai-arrow-right" class="size-3.5 transition-transform group-hover:translate-x-0.5" aria-hidden="true" />
            </span>
          </router-link>
        </div>
      </section>
    </template>

    <!-- ==================== OVERVIEW: DESKTOP / MOBILE SPLIT ==================== -->
    <template v-else>
      <header class="mb-12 pb-2 sm:mb-16">
        <p class="text-[14px] font-medium text-primary">
          {{ t('docs.category.integrations') }}
        </p>

        <!-- Prominent Segmented Device Switcher: Desktop Coding Agents vs Mobile Chat Apps -->
        <div
          data-testid="agent-device-switcher"
          role="tablist"
          :aria-label="t('docs.agentSetup.deviceSwitcherLabel')"
          class="mt-4 inline-grid w-full max-w-lg grid-cols-2 gap-1 rounded-2xl border border-default bg-elevated/85 p-1 sm:w-auto"
        >
          <UButton
            type="button"
            role="tab"
            color="neutral"
            variant="ghost"
            size="sm"
            data-testid="agent-device-desktop"
            :aria-selected="activeDevice === 'desktop'"
            class="min-h-11 justify-center gap-1.5 rounded-xl px-2.5 py-2 text-center text-[12.5px] font-semibold leading-snug sm:min-h-10 sm:gap-2 sm:px-5 sm:text-[13.5px]"
            :class="activeDevice === 'desktop'
              ? 'bg-default text-highlighted shadow-xs ring-1 ring-default hover:bg-default'
              : 'text-muted hover:text-highlighted'"
            @click="selectDeviceMode('desktop')"
          >
            <UIcon
              name="i-kubai-monitor"
              class="size-4 shrink-0"
              :class="activeDevice === 'desktop' ? 'text-primary' : 'text-dimmed'"
              aria-hidden="true"
            />
            <span>{{ t('docs.agentSetup.deviceDesktopTab') }}</span>
          </UButton>
          <UButton
            type="button"
            role="tab"
            color="neutral"
            variant="ghost"
            size="sm"
            data-testid="agent-device-mobile"
            :aria-selected="activeDevice === 'mobile'"
            class="min-h-11 justify-center gap-1.5 rounded-xl px-2.5 py-2 text-center text-[12.5px] font-semibold leading-snug sm:min-h-10 sm:gap-2 sm:px-5 sm:text-[13.5px]"
            :class="activeDevice === 'mobile'
              ? 'bg-default text-highlighted shadow-xs ring-1 ring-default hover:bg-default'
              : 'text-muted hover:text-highlighted'"
            @click="selectDeviceMode('mobile')"
          >
            <UIcon
              name="i-kubai-smartphone"
              class="size-4 shrink-0"
              :class="activeDevice === 'mobile' ? 'text-primary' : 'text-dimmed'"
              aria-hidden="true"
            />
            <span>{{ t('docs.agentSetup.deviceMobileTab') }}</span>
          </UButton>
        </div>

        <h1 class="mt-4 text-balance text-[32px] font-semibold leading-[1.14] tracking-[-0.03em] text-highlighted sm:text-[46px]">
          {{ activeDevice === 'mobile' ? t('docs.agentSetup.mobileTitle') : t('docs.agentSetup.title') }}
        </h1>
        <p class="mt-4 max-w-2xl text-[16px] leading-[1.68] text-muted sm:mt-5 sm:text-[19px]">
          {{ activeDevice === 'mobile' ? t('docs.agentSetup.mobileSubtitle') : t('docs.agentSetup.subtitle') }}
        </p>

        <!-- Primary Actions -->
        <div class="mt-7 flex flex-wrap items-center gap-3 sm:mt-8 sm:gap-3.5" data-testid="agent-quick-actions">
          <UButton
            v-if="isAuthenticated"
            type="button"
            color="primary"
            variant="solid"
            size="lg"
            icon="i-kubai-key-round"
            data-testid="agent-overview-keys-cta"
            class="h-11 rounded-xl px-5 text-[14.5px] font-medium shadow-xs sm:px-6 sm:text-[15px]"
            @click="openInPageCreateKey"
          >
            {{ t('docs.agentSetup.goCreateKeyAndImport') }}
          </UButton>
          <router-link
            v-else
            :to="keysActionPath"
            data-testid="agent-overview-keys-cta"
            class="inline-flex h-11 items-center gap-2 rounded-xl bg-primary px-5 text-[14.5px] font-medium text-inverted shadow-xs transition-colors hover:bg-primary/90 sm:px-6 sm:text-[15px]"
          >
            <UIcon name="i-kubai-key-round" class="size-4" aria-hidden="true" />
            <span>{{ t('docs.agentSetup.signInForKey') }}</span>
          </router-link>

          <template v-if="activeDevice === 'desktop'">
            <a
              data-testid="agent-overview-download-ccs"
              :href="catalog.ccSwitchUrl"
              target="_blank"
              rel="noopener noreferrer"
              class="inline-flex h-11 items-center gap-2 rounded-xl border border-default bg-default px-5 text-[15px] font-medium text-highlighted transition-colors hover:border-accented hover:bg-muted"
            >
              <AgentBrandIcon icon-key="ccswitch" size="sm" />
              <span>{{ t('docs.agentSetup.downloadCcSwitch') }}</span>
              <UIcon name="i-kubai-external-link" class="size-3.5" aria-hidden="true" />
            </a>
            <a
              data-testid="agent-overview-download-magpie"
              :href="MAGPIE_DOWNLOAD_URL"
              target="_blank"
              rel="noopener noreferrer"
              class="inline-flex h-11 items-center gap-2 rounded-xl border border-default bg-default px-5 text-[15px] font-medium text-highlighted transition-colors hover:border-accented hover:bg-muted"
            >
              <AgentBrandIcon icon-key="magpie" size="sm" />
              <span>{{ t('docs.agentSetup.downloadMagpie') }}</span>
              <UIcon name="i-kubai-external-link" class="size-3.5" aria-hidden="true" />
            </a>
          </template>
          <router-link
            v-else
            :to="agentLocation('chatbox')"
            data-testid="agent-mobile-start-chatbox"
            class="inline-flex h-11 items-center gap-2 rounded-xl border border-default bg-default px-5 text-[14.5px] font-medium text-highlighted transition-colors hover:border-accented hover:bg-muted sm:text-[15px]"
          >
            <AgentBrandIcon icon-key="chatbox" size="sm" />
            <span>{{ t('docs.agentSetup.mobilePrimaryStartChatbox') }}</span>
            <UIcon name="i-kubai-arrow-right" class="size-3.5" aria-hidden="true" />
          </router-link>
        </div>

        <!-- Quiet Inline Secondary Links (always shows gateway origin on mobile too) -->
        <div class="mt-5 flex flex-wrap items-center gap-x-5 gap-y-2.5 text-[14px] text-muted sm:gap-x-6">
          <router-link
            v-if="isAuthenticated"
            to="/keys"
            data-testid="agent-overview-manage-keys"
            class="inline-flex items-center gap-1.5 transition-colors hover:text-highlighted"
          >
            <UIcon name="i-kubai-key-round" class="size-3.5" aria-hidden="true" />
            <span>{{ t('docs.agentSetup.manageAllKeys') }}</span>
          </router-link>
          <router-link
            to="/model-plaza"
            data-testid="agent-quick-plaza"
            class="inline-flex items-center gap-1.5 transition-colors hover:text-highlighted"
          >
            <UIcon name="i-kubai-layout-grid" class="size-3.5" aria-hidden="true" />
            <span>{{ t('docs.agentSetup.browseModelPlaza') }}</span>
          </router-link>
          <router-link
            :to="usageActionPath"
            data-testid="agent-quick-usage"
            class="inline-flex items-center gap-1.5 transition-colors hover:text-highlighted"
          >
            <UIcon name="i-kubai-chart-bar-increasing" class="size-3.5" aria-hidden="true" />
            <span>{{ t('docs.agentSetup.openUsageRecords') }}</span>
          </router-link>
          <UButton
            type="button"
            color="neutral"
            variant="ghost"
            size="sm"
            data-testid="agent-copy-gateway"
            class="max-w-full flex-wrap gap-1.5 p-0 text-left text-[14px] font-normal text-muted hover:bg-transparent hover:text-highlighted"
            :title="t('docs.agentSetup.copyValue')"
            @click="copyText('overview-origin', catalog.origin)"
          >
            <UIcon :name="copiedId === 'overview-origin' ? 'i-kubai-check' : 'i-kubai-copy'" class="size-3.5 shrink-0" aria-hidden="true" />
            <span class="shrink-0">{{ copiedId === 'overview-origin' ? t('docs.copied') : t('docs.agentSetup.copyGatewayUrl') }}</span>
            <code
              data-testid="agent-overview-origin-code"
              class="break-all rounded-md bg-elevated px-2 py-0.5 font-mono text-xs text-toned"
            >{{ catalog.origin }}</code>
          </UButton>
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
            <h2 class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[32px]">
              {{ t('docs.agentSetup.mobileQuickstartTitle') }}
            </h2>
            <span class="rounded-md bg-success/10 px-2.5 py-1 text-xs font-medium text-success">
              {{ t('docs.agentSetup.mobileNoCcsBadge') }}
            </span>
          </div>
          <p class="mt-2 text-[15px] leading-7 text-muted">
            {{ t('docs.agentSetup.mobileQuickstartSubtitle') }}
          </p>

          <div class="mt-6 space-y-5">
            <!-- 3 Simple Mobile Steps -->
            <ol class="grid grid-cols-1 gap-3.5 md:grid-cols-3" data-testid="mobile-workflow-steps">
              <li
                v-for="step in catalog.mobileWorkflowSteps"
                :key="step.step"
                class="flex min-w-0 flex-col rounded-2xl border border-default bg-default p-4.5 shadow-2xs dark:border-accented/85"
              >
                <div class="flex items-center gap-2.5">
                  <span class="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-primary font-mono text-xs font-semibold text-inverted">
                    {{ step.step }}
                  </span>
                  <h3 class="min-w-0 text-[15.5px] font-semibold leading-5 text-highlighted">
                    {{ step.title }}
                  </h3>
                </div>
                <span class="mt-2 text-xs font-medium text-primary">{{ step.where }}</span>
                <p class="mt-2 text-[13.5px] leading-6 text-muted">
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
            <div class="rounded-2xl border border-default bg-default p-4 shadow-2xs dark:border-accented/85 sm:p-5">
              <div class="mb-3 flex items-center">
                <h3 class="text-[14.5px] font-semibold text-highlighted">
                  {{ t('docs.agentSetup.mobileQuickUrlsTitle') }}
                </h3>
                <HelpTooltip
                  trigger="auto"
                  :content="t('docs.agentSetup.mobileQuickUrlsHint')"
                  :aria-label="t('docs.agentSetup.mobileQuickUrlsTitle')"
                  width-class="w-72"
                />
              </div>
              <div class="grid grid-cols-1 gap-2.5 lg:grid-cols-3">
                <div
                  v-for="item in mobileQuickUrlItems"
                  :key="item.id"
                  class="flex min-w-0 flex-col justify-between gap-2 rounded-xl border p-3.5"
                  :class="item.warn
                    ? 'border-warning/30 bg-warning/10'
                    : 'border-default bg-muted/70'"
                >
                  <div class="min-w-0">
                    <span class="block text-xs font-medium text-muted">{{ item.label }}</span>
                    <code class="mt-1.5 block break-all font-mono text-[13px] font-semibold text-highlighted">{{ item.url }}</code>
                  </div>
                  <UButton
                    type="button"
                    color="neutral"
                    variant="outline"
                    size="xs"
                    block
                    :icon="copiedId === `quick-url-${item.id}` ? 'i-kubai-check' : 'i-kubai-copy'"
                    :data-testid="`mobile-quick-copy-${item.id}`"
                    class="min-h-10 justify-center rounded-xl px-3 text-xs font-medium"
                    @click="copyText(`quick-url-${item.id}`, item.url)"
                  >
                    {{ copiedId === `quick-url-${item.id}` ? t('docs.copied') : t('docs.agentSetup.copyValue') }}
                  </UButton>
                </div>
              </div>
            </div>
          </div>
        </section>

        <!-- Mobile Section 2: Pick Your Mobile App (4 Curated Native Clients) -->
        <section id="mobile-apps" data-testid="mobile-apps-section" class="mb-16 scroll-mt-36">
          <div class="flex flex-wrap items-end justify-between gap-4">
            <h2 class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[32px]">
              {{ t('docs.agentSetup.mobileAppsTitle') }}
            </h2>
            <span class="text-sm tabular-nums text-dimmed">
              {{ t('docs.agentSetup.matchedCount', { count: catalog.mobileAgents.length, total: catalog.mobileAgents.length }) }}
            </span>
          </div>

          <div class="mt-6 grid grid-cols-1 gap-4 sm:grid-cols-2 sm:gap-5" data-testid="mobile-agent-card-grid">
            <router-link
              v-for="app in catalog.mobileAgents"
              :key="app.id"
              :to="agentLocation(app.id)"
              :data-testid="`mobile-agent-card-${app.id}`"
              class="agent-card-interactive group flex min-w-0 flex-col justify-between rounded-2xl border bg-default p-5 shadow-(--app-shadow-card) sm:p-6"
              :class="app.recommended
                ? 'border-primary/45 ring-1 ring-primary/15'
                : 'border-default dark:border-accented/85'"
            >
              <div class="min-w-0">
                <div class="flex items-start justify-between gap-3">
                  <div class="flex min-w-0 items-center gap-3">
                    <span class="flex h-11 w-11 shrink-0 items-center justify-center rounded-xl border border-default bg-muted">
                      <AgentBrandIcon :icon-key="app.iconKey" size="md" />
                    </span>
                    <div class="min-w-0">
                      <h3 class="truncate text-[18px] font-semibold tracking-[-0.015em] text-highlighted">
                        {{ app.name }}
                      </h3>
                      <p class="mt-0.5 text-xs font-medium text-muted">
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
                      class="rounded-md bg-success/10 px-2 py-0.5 text-xs font-medium text-success"
                    >
                      {{ t('docs.agentSetup.mobileOpenSourceBadge') }}
                    </span>
                  </div>
                </div>

                <p class="mt-3.5 text-[14.5px] leading-6.5 text-muted">
                  {{ app.summary }}
                </p>

                <p class="mt-3 rounded-xl bg-muted px-3 py-2 text-xs leading-5 text-muted">
                  {{ app.cardHighlight }}
                </p>
              </div>

              <div class="mt-4.5 flex items-center justify-between gap-3 pt-1">
                <span class="inline-flex items-center gap-1.5 text-[14px] font-medium text-primary">
                  <span>{{ t('docs.agentSetup.viewGuide') }}</span>
                  <UIcon name="i-kubai-arrow-right" class="size-3.5 transition-transform group-hover:translate-x-0.5" aria-hidden="true" />
                </span>
                <span
                  v-if="app.statusBadge"
                  class="truncate rounded-md bg-warning/10 px-2 py-0.5 text-[11px] font-medium text-warning"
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
            <h2 class="text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[32px]">
              {{ t('docs.agentSetup.mobileProtocolsTitle') }}
            </h2>
            <p class="mt-2 text-[15px] leading-7 text-muted">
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
          <h2 class="mb-6 text-[24px] font-semibold leading-[1.2] tracking-[-0.025em] text-highlighted sm:text-[32px]">
            {{ t('docs.agentSetup.mobileFaqTitle') }}
          </h2>
          <div class="space-y-3">
            <details
              v-for="item in catalog.mobileGlobalFaq"
              :key="item.question"
              class="agent-details group rounded-2xl border border-default bg-default"
            >
              <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-5 py-4 text-[15.5px] font-medium text-highlighted sm:px-6 sm:py-4.5 sm:text-[16px]">
                <span>{{ item.question }}</span>
                <UIcon name="i-kubai-chevron-down" class="size-4 shrink-0 text-dimmed transition-transform group-open:rotate-180" aria-hidden="true" />
              </summary>
              <div class="border-t border-default px-5 py-4 text-[14.5px] leading-7 text-muted sm:px-6 sm:text-[15px]">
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
            <h2 class="text-[26px] font-semibold leading-[1.18] tracking-[-0.025em] text-highlighted sm:text-[32px]">
              {{ t('docs.agentSetup.workflowSectionTitle') }}
            </h2>
            <p class="mt-2 text-[15px] leading-7 text-muted">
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
                class="group flex h-full w-full flex-col rounded-xl border p-4 text-left transition-colors"
                :class="activeWorkflowStep === idx
                  ? 'border-primary/60 bg-primary/10 shadow-xs'
                  : 'border-default bg-default hover:border-accented'"
                @click="activeWorkflowStep = idx"
              >
                <div class="flex items-center gap-2.5">
                  <span
                    class="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg font-mono text-xs font-semibold transition-colors"
                    :class="activeWorkflowStep === idx
                      ? 'bg-primary text-inverted'
                      : 'bg-elevated text-muted'"
                  >
                    {{ step.step }}
                  </span>
                  <h3 class="min-w-0 text-[15px] font-semibold leading-5 text-highlighted">
                    {{ step.title }}
                  </h3>
                </div>
                <p
                  class="mt-2.5 text-[13px] leading-5.5 transition-colors"
                  :class="activeWorkflowStep === idx ? 'text-default' : 'text-muted'"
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
            class="rounded-2xl border border-default bg-default p-5 shadow-2xs dark:border-accented/85 sm:p-6"
          >
            <div class="flex flex-col gap-4 lg:flex-row lg:items-center lg:justify-between">
              <div class="min-w-0 flex-1">
                <div class="flex flex-wrap items-center gap-2.5">
                  <AgentBrandIcon icon-key="magpie" size="sm" />
                  <h3 class="text-[16px] font-semibold text-highlighted">
                    {{ t('docs.agentSetup.magpieOverviewTitle') }}
                  </h3>
                  <span
                    v-if="hasLiveKey"
                    class="inline-flex items-center rounded-full bg-success/10 px-2.5 py-0.5 text-xs font-medium text-success"
                  >
                    {{ t('docs.agentSetup.paramKeyAutoFilled') }}
                  </span>
                </div>
                <p class="mt-1.5 text-[13.5px] leading-6 text-muted">
                  {{ t('docs.agentSetup.magpieOverviewDesc', { siteName }) }}
                </p>
              </div>

              <div class="flex shrink-0 flex-wrap items-center gap-2.5">
                <a
                  v-if="hasLiveKey && magpieLinks.appUrl"
                  :href="magpieLinks.appUrl"
                  data-testid="docs-magpie-import-link"
                  class="inline-flex h-10 items-center gap-2 rounded-full bg-inverted px-5 text-[13.5px] font-medium text-inverted transition-opacity hover:opacity-90"
                  @click="onMagpieDeeplinkClick(magpieLinks.appUrl, magpieLinks.webUrl)"
                >
                  <AgentBrandIcon icon-key="magpie" size="sm" />
                  <span>{{ t('connectHub.magpie.importBtn') }}</span>
                </a>
                <template v-else>
                  <UButton
                    type="button"
                    color="neutral"
                    variant="solid"
                    size="md"
                    icon="i-kubai-key-round"
                    data-testid="docs-magpie-fill-key"
                    class="h-10 rounded-full px-5 text-[13.5px] font-medium"
                    @click="isAuthenticated ? openInPageCreateKey() : requestFillKey()"
                  >
                    {{ t('docs.agentSetup.magpieNeedKeyBtn') }}
                  </UButton>
                  <a
                    v-if="magpieLinksNoKey.appUrl"
                    :href="magpieLinksNoKey.appUrl"
                    data-testid="docs-magpie-import-nokey"
                    class="inline-flex h-10 items-center rounded-xl border border-default bg-default px-4 text-[13px] font-medium text-default transition-colors hover:bg-muted"
                    @click="onMagpieDeeplinkClick(magpieLinksNoKey.appUrl, magpieLinksNoKey.webUrl)"
                  >
                    {{ t('connectHub.magpie.importWithoutKeyBtn') }}
                  </a>
                </template>
                <router-link
                  v-if="isAuthenticated"
                  to="/connect/magpie"
                  data-testid="docs-magpie-console-link"
                  class="inline-flex h-10 items-center gap-1 rounded-xl px-3 text-[13px] font-medium text-muted transition-colors hover:bg-elevated hover:text-highlighted"
                >
                  <span>{{ t('docs.agentSetup.magpieOpenConsoleLink') }}</span>
                  <UIcon name="i-kubai-arrow-right" class="size-3.5" aria-hidden="true" />
                </router-link>
              </div>
            </div>

            <div
              v-if="magpieFallback"
              data-testid="docs-magpie-fallback"
              class="mt-4 space-y-2.5 rounded-xl border border-primary/25 bg-primary/10 p-3.5 text-xs text-default"
            >
              <p class="leading-5">{{ t('connectHub.magpie.fallbackHint') }}</p>
              <div class="flex flex-wrap items-center gap-2">
                <a
                  :href="magpieFallback.appUrl"
                  class="inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-default bg-default px-3 text-xs font-medium text-highlighted transition-colors hover:bg-muted"
                  @click="onMagpieDeeplinkClick(magpieFallback.appUrl, magpieFallback.webUrl)"
                >
                  <span>{{ t('connectHub.magpie.retryOpen') }}</span>
                </a>
                <UButton
                  type="button"
                  color="neutral"
                  variant="outline"
                  size="xs"
                  :icon="copiedId === 'docs-magpie-deeplink' ? 'i-kubai-check' : 'i-kubai-copy'"
                  class="min-h-8 rounded-lg px-3 text-xs font-medium"
                  @click="copyText('docs-magpie-deeplink', magpieFallback.appUrl)"
                >
                  {{ copiedId === 'docs-magpie-deeplink' ? t('connectHub.magpie.deeplinkCopied') : t('connectHub.magpie.copyDeeplink') }}
                </UButton>
                <a
                  v-if="magpieFallback.webUrl"
                  :href="magpieFallback.webUrl"
                  target="_blank"
                  rel="noopener noreferrer"
                  class="inline-flex min-h-8 items-center gap-1 rounded-lg border border-default bg-default px-3 text-xs font-medium text-default transition-colors hover:bg-muted"
                >
                  <span>{{ t('connectHub.magpie.openWebImport') }}</span>
                  <UIcon name="i-kubai-external-link" class="size-3.5" aria-hidden="true" />
                </a>
              </div>
            </div>
          </div>

          <!-- Full-Width Live Interactive CC Switch Simulator (Zero Static Screenshots) -->
          <div class="min-w-0">
            <div class="rounded-3xl border border-default bg-gradient-to-b from-muted/95 to-elevated/60 p-4 dark:border-accented/85 sm:p-5">
              <div class="mb-3 flex flex-wrap items-center justify-between gap-2 px-1">
                <span class="font-mono text-xs font-medium tracking-wide text-muted">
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
                <span class="min-w-0 flex-1 text-[13.5px] leading-6 text-muted">
                  {{ t('docs.agentSetup.overviewDemoCaption') }}
                </span>
                <a
                  v-if="activeWorkflowStep === 0"
                  :href="catalog.ccSwitchUrl"
                  target="_blank"
                  rel="noopener noreferrer"
                  class="inline-flex h-10 shrink-0 items-center gap-1.5 rounded-xl border border-default bg-default px-4 text-[13px] font-medium text-highlighted transition-colors hover:bg-muted"
                >
                  <span>{{ t('docs.agentSetup.downloadCcSwitch') }}</span>
                  <UIcon name="i-kubai-external-link" class="size-3.5" aria-hidden="true" />
                </a>
                <template v-else-if="activeWorkflowStep === 1">
                  <UButton
                    v-if="isAuthenticated"
                    type="button"
                    color="primary"
                    variant="solid"
                    size="md"
                    icon="i-kubai-key-round"
                    data-testid="overview-step-create-key"
                    class="h-10 shrink-0 rounded-xl px-4 text-[13px] font-medium shadow-xs"
                    @click="openInPageCreateKey"
                  >
                    {{ t('docs.agentSetup.overviewCreateRealKeyBtn') }}
                  </UButton>
                  <router-link
                    v-else
                    :to="keysActionPath"
                    data-testid="overview-step-create-key"
                    class="inline-flex h-10 shrink-0 items-center gap-1.5 rounded-xl bg-primary px-4 text-[13px] font-medium text-inverted shadow-xs transition-colors hover:bg-primary/90"
                  >
                    <UIcon name="i-kubai-key-round" class="size-3.5" aria-hidden="true" />
                    <span>{{ t('docs.agentSetup.signInForKey') }}</span>
                  </router-link>
                </template>
                <template v-else-if="activeWorkflowStep === 2">
                  <UButton
                    v-if="hasLiveKey || isAuthenticated"
                    type="button"
                    color="primary"
                    variant="solid"
                    size="md"
                    icon="i-kubai-zap"
                    data-testid="overview-step-import-ccs"
                    class="h-10 shrink-0 rounded-xl px-4 text-[13px] font-medium shadow-xs"
                    @click="triggerOverviewCcsImport"
                  >
                    {{ t('docs.agentSetup.overviewImportRealCcsBtn') }}
                  </UButton>
                  <router-link
                    v-else
                    :to="keysActionPath"
                    data-testid="overview-step-import-ccs"
                    class="inline-flex h-10 shrink-0 items-center gap-1.5 rounded-xl bg-primary px-4 text-[13px] font-medium text-inverted shadow-xs transition-colors hover:bg-primary/90"
                  >
                    <UIcon name="i-kubai-zap" class="size-3.5" aria-hidden="true" />
                    <span>{{ t('docs.agentSetup.overviewLoginImportCcsBtn') }}</span>
                  </router-link>
                </template>
                <router-link
                  v-else
                  :to="usageActionPath"
                  class="inline-flex h-10 shrink-0 items-center gap-1.5 rounded-xl border border-default bg-default px-4 text-[13px] font-medium text-highlighted transition-colors hover:bg-muted"
                >
                  <UIcon name="i-kubai-chart-bar-increasing" class="size-3.5" aria-hidden="true" />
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
            <h2 class="text-[26px] font-semibold leading-[1.18] tracking-[-0.025em] text-highlighted sm:text-[32px]">
              {{ t('docs.agentSetup.pickTitle') }}
            </h2>
            <p class="mt-2 text-[15px] leading-7 text-muted">
              {{ t('docs.agentSetup.pickDescription') }}
            </p>
          </div>
          <span class="text-sm tabular-nums text-dimmed">
            {{ t('docs.agentSetup.matchedCount', { count: filteredAgents.length, total: catalog.agents.length }) }}
          </span>
        </div>

        <!-- Filter Tabs -->
        <div class="mt-6 flex flex-wrap items-center gap-2.5" role="group" :aria-label="t('docs.agentSetup.filterByWorkflow')">
          <UButton
            v-for="filter in workflowFilters"
            :key="filter.key"
            type="button"
            :color="activeFilter === filter.key ? 'primary' : 'neutral'"
            :variant="activeFilter === filter.key ? 'solid' : 'outline'"
            size="md"
            :data-testid="`agent-filter-${filter.key}`"
            :aria-pressed="activeFilter === filter.key"
            class="h-10 gap-2 rounded-xl px-4 text-[13.5px] font-medium"
            @click="activeFilter = filter.key"
          >
            <span>{{ filter.label }}</span>
            <span class="tabular-nums opacity-75">{{ filter.count }}</span>
          </UButton>
        </div>

        <!-- Agent cards grid -->
        <div v-if="filteredAgents.length" class="mt-7 grid grid-cols-1 gap-5 sm:grid-cols-2 2xl:grid-cols-3" data-testid="agent-card-grid">
          <router-link
            v-for="agent in filteredAgents"
            :key="agent.id"
            :to="agentLocation(agent.id)"
            :data-testid="`agent-card-${agent.id}`"
            class="agent-card-interactive group flex min-w-0 flex-col justify-between rounded-2xl border border-default bg-default p-6 shadow-(--app-shadow-card) dark:border-accented/85 sm:p-7"
          >
            <div class="min-w-0">
              <div class="flex items-center justify-between gap-3">
                <div class="flex min-w-0 items-center gap-3.5">
                  <span class="flex h-11 w-11 shrink-0 items-center justify-center rounded-xl border border-default bg-muted">
                    <AgentBrandIcon :icon-key="agent.iconKey" :platform="agent.platform" size="md" />
                  </span>
                  <h3 class="truncate text-[18px] font-semibold tracking-[-0.015em] text-highlighted">
                    {{ agent.name }}
                  </h3>
                </div>
                <span
                  v-if="agent.ccSwitch.supported"
                  class="shrink-0 rounded-md bg-success/10 px-2 py-0.5 text-xs font-medium text-success"
                >
                  {{ t('docs.agentSetup.ccsImportBadge') }}
                </span>
              </div>

              <p class="mt-4 text-[15px] leading-7 text-muted">
                {{ agent.summary }}
              </p>
            </div>

            <div class="mt-5 flex items-center justify-between gap-3">
              <span class="inline-flex items-center gap-1.5 text-[14px] font-medium text-primary">
                <span>{{ t('docs.agentSetup.viewGuide') }}</span>
                <UIcon name="i-kubai-arrow-right" class="size-3.5 transition-transform group-hover:translate-x-0.5" aria-hidden="true" />
              </span>
            </div>
          </router-link>
        </div>

        <div v-else class="mt-7 rounded-2xl border border-dashed border-accented p-10 text-center">
          <p class="text-[15px] text-muted">{{ t('docs.agentSetup.noMatchingAgents') }}</p>
          <UButton
            type="button"
            color="neutral"
            variant="outline"
            size="md"
            data-testid="agent-clear-filter"
            class="mt-4 h-10 rounded-xl px-5 text-[14px] font-medium"
            @click="activeFilter = 'all'"
          >
            {{ t('docs.agentSetup.clearFilter') }}
          </UButton>
        </div>
      </section>

      <!-- Section 3: Collapsible Reference Table & FAQ -->
      <section id="troubleshooting" class="mb-6 scroll-mt-36">
        <h2 class="mb-6 text-[26px] font-semibold leading-[1.18] tracking-[-0.025em] text-highlighted sm:text-[32px]">
          {{ t('docs.agentSetup.troubleshootingTitle') }}
        </h2>

        <div class="space-y-3">
          <!-- Collapsible Quick-Reference Compare Table -->
          <details class="agent-details group rounded-2xl border border-default bg-default">
            <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-6 py-4.5 text-[16px] font-medium text-highlighted">
              <span>{{ t('docs.agentSetup.compareTitle') }}</span>
              <UIcon name="i-kubai-chevron-down" class="size-4 shrink-0 text-dimmed transition-transform group-open:rotate-180" aria-hidden="true" />
            </summary>
            <div class="overflow-x-auto border-t border-default">
              <table class="w-full min-w-[760px] border-collapse text-left text-[14px]" data-testid="agent-compare-table">
                <thead class="bg-muted text-xs text-muted">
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
                    class="border-t border-default transition-colors hover:bg-muted/70"
                  >
                    <td class="whitespace-nowrap px-6 py-4 font-medium">
                      <router-link :to="agentLocation(agent.id)" class="inline-flex items-center gap-2.5 whitespace-nowrap text-primary hover:underline">
                        <AgentBrandIcon :icon-key="agent.iconKey" :platform="agent.platform" size="sm" />
                        <span>{{ agent.name }}</span>
                      </router-link>
                    </td>
                    <td class="whitespace-nowrap px-6 py-4 text-muted">
                      {{ agent.siteGroupAdvice }}
                    </td>
                    <td class="whitespace-nowrap px-6 py-4 text-[13px]">
                      <span
                        v-if="agent.ccSwitch.supported"
                        class="inline-flex items-center gap-1 whitespace-nowrap font-medium text-success"
                      >
                        <UIcon name="i-kubai-zap" class="size-3.5" aria-hidden="true" />
                        {{ agent.ccSwitch.appIds.join(', ') }}
                      </span>
                      <span v-else class="whitespace-nowrap text-dimmed">{{ t('docs.agentSetup.inAppSettings') }}</span>
                    </td>
                    <td class="whitespace-nowrap px-6 py-4">
                      <code class="whitespace-nowrap font-mono text-[13px] text-toned">{{ agent.baseUrl }}</code>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </details>

          <details
            v-for="item in catalog.globalTroubleshooting"
            :key="item.question"
            class="agent-details group rounded-2xl border border-default bg-default"
          >
            <summary class="flex cursor-pointer list-none items-center justify-between gap-4 px-6 py-4.5 text-[16px] font-medium text-highlighted">
              <span>{{ item.question }}</span>
              <UIcon name="i-kubai-chevron-down" class="size-4 shrink-0 text-dimmed transition-transform group-open:rotate-180" aria-hidden="true" />
            </summary>
            <div class="border-t border-default px-6 py-4 text-[15px] leading-7 text-muted">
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
import { computed, defineAsyncComponent, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import AgentBrandIcon from '@/components/docs/AgentBrandIcon.vue'
import AgentMobileProtocolMatrix from '@/components/docs/AgentMobileProtocolMatrix.vue'
import DocsApiKeyBar from '@/components/docs/DocsApiKeyBar.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'

const CcSwitchInteractiveDemo = defineAsyncComponent(
  () => import('@/components/docs/CcSwitchInteractiveDemo.vue'),
)
import { useClipboard } from '@/composables/useClipboard'
import { getActivePinia } from 'pinia'
import { useAppStore } from '@/stores/app'
import { isTenantIsolatedUser } from '@/utils/tenantProfile'
import type { User } from '@/types'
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
  rankAgentLiveModels,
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
const isSubsite = computed(() => {
  if (Boolean(appStore?.isSubsite) || (appStore?.subsiteId ?? 0) > 0) return true
  const pinia = getActivePinia()
  const authState = pinia?.state.value?.auth as { user?: User | null } | undefined
  return isTenantIsolatedUser(authState?.user ?? null)
})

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
const autoFilledDesktopModel = ref('')
const autoFilledMobileModel = ref('')
const plazaGroups = ref<ModelPlazaGroup[]>([])
let plazaAbort: AbortController | null = null
let isUnmounted = false
const liveKeyPlatform = ref<GroupPlatform | undefined>(undefined)
const importedToCcs = ref(false)
const pendingCcsImportAfterKey = ref<{ defaultApp?: CcSwitchApp; allowedApps?: CcSwitchApp[] } | null>(null)
const verifyRunning = ref(false)
const verifyResult = ref<{ ok: boolean; message: string } | null>(null)
let verifyRequestId = 0
let verifyAbort: AbortController | null = null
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

const siteDefaultModels = computed(() => {
  const base = resolveSiteDefaultModelsFromPlaza(plazaGroups.value)
  if (hasLiveKey.value) {
    return {
      ...base,
      geminiUsesAntigravity: liveKeyPlatform.value === 'antigravity',
    }
  }
  return base
})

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
    const rawPool = source === 'v1beta' ? [...models] : models.filter((id) => /^gemini/i.test(id))
    const pool = rankAgentLiveModels(rawPool, 'gemini')
    if (!pool.length) return []
    const preferred = pool.includes(proto.defaultModel) ? proto.defaultModel : pool[0]
    return [preferred, ...pool.filter((id) => id !== preferred)]
  }
  const targetPlatform = proto.id === 'claude' ? 'anthropic' : 'openai'
  const ranked = rankAgentLiveModels(models, targetPlatform)
  const matcher = proto.id === 'claude' ? /^claude/i : null
  const pool = matcher ? ranked.filter((id) => matcher.test(id)) : ranked
  const candidates = pool.length > 0 ? pool : ranked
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

function cancelBrowserConnectivityTest() {
  verifyRequestId += 1
  verifyAbort?.abort()
  verifyAbort = null
  verifyRunning.value = false
  verifyResult.value = null
}

function selectMobileProtocol(proto: MobileProtocolId) {
  if (selectedMobileProtocol.value === proto) return
  selectedMobileProtocol.value = proto
  customModel.value = ''
  autoFilledMobileModel.value = ''
  cancelBrowserConnectivityTest()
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
    const ranked = rankAgentLiveModels(liveModels.value, activeAgent.value.platform)
    const preferred = pickCcSwitchModel(
      activeAgent.value.defaultModel,
      ranked,
      activeAgent.value.ccSwitch.appIds[0],
    )
    const rest = ranked.filter((id) => id !== preferred)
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
    if (autoFilledDesktopModel.value && customModel.value === autoFilledDesktopModel.value) {
      customModel.value = ''
    }
    autoFilledDesktopModel.value = ''
    if (autoFilledMobileModel.value && customModel.value === autoFilledMobileModel.value) {
      customModel.value = ''
    }
    autoFilledMobileModel.value = ''
    return
  }
  if (activeAgent.value) {
    const current = customModel.value.trim()
    if (current && current !== autoFilledDesktopModel.value) return
    const ranked = rankAgentLiveModels(models, activeAgent.value.platform)
    const matched = pickCcSwitchModel(
      activeAgent.value.defaultModel,
      ranked,
      activeAgent.value.ccSwitch.appIds[0],
    )
    if (matched) {
      customModel.value = matched
      autoFilledDesktopModel.value = matched
    }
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
  verifyAbort?.abort()
  const controller = new AbortController()
  verifyAbort = controller
  const reqId = ++verifyRequestId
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
    const resp = await fetch(url, { headers, signal: controller.signal })
    if (isUnmounted || reqId !== verifyRequestId) return
    const elapsedMs = Math.max(1, Math.round(performance.now() - started))
    if (resp.ok) {
      const payload = await resp.json().catch(() => ({}))
      if (isUnmounted || reqId !== verifyRequestId) return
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
    if (isUnmounted || reqId !== verifyRequestId) return
    const detail = err instanceof Error ? err.message : 'Network error'
    verifyResult.value = {
      ok: false,
      message: t('docs.agentSetup.verifyBrowserTestErrOther', { detail }),
    }
  } finally {
    if (reqId === verifyRequestId) {
      verifyRunning.value = false
      verifyAbort = null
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
    cancelBrowserConnectivityTest()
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
    cancelBrowserConnectivityTest()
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
    autoFilledDesktopModel.value = ''
    cancelBrowserConnectivityTest()
    ccsImportFeedback.value = ''
    magpieFallback.value = null
    clearMagpieFallbackWatch()
    setupMode.value = 'manual'
    if (liveModels.value.length > 0 && activeAgent.value) {
      const ranked = rankAgentLiveModels(liveModels.value, activeAgent.value.platform)
      const matched = pickCcSwitchModel(
        activeAgent.value.defaultModel,
        ranked,
        activeAgent.value.ccSwitch.appIds[0],
      )
      if (matched) {
        customModel.value = matched
        autoFilledDesktopModel.value = matched
      }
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
  verifyAbort?.abort()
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
    border-color: color-mix(in oklab, var(--ui-primary) 50%, transparent);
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
