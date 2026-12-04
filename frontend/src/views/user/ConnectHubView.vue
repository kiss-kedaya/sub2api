<template>
  <AppLayout>
    <div
      class="connect-hub mx-auto flex w-full max-w-3xl min-w-0 flex-col gap-7 pb-10 pt-1 sm:gap-8"
      data-testid="connect-hub-view"
    >
      <!-- ==================== MAGPIE HUB (/connect/magpie) ==================== -->
      <template v-if="viewMode === 'magpie'">
        <header class="space-y-2.5">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <div class="flex min-w-0 items-center gap-3">
              <span class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-default bg-elevated/80">
                <AgentBrandIcon icon-key="magpie" size="md" />
              </span>
              <h1 class="min-w-0 text-[26px] font-semibold leading-tight tracking-[-0.025em] text-highlighted sm:text-[28px]">
                {{ t('connectHub.magpie.title') }}
              </h1>
            </div>
            <a
              :href="MAGPIE_DOWNLOAD_URL"
              target="_blank"
              rel="noopener noreferrer"
              data-testid="connect-magpie-official"
              class="inline-flex min-h-10 shrink-0 items-center gap-1.5 rounded-full px-3 text-[13.5px] font-medium text-muted transition-colors hover:bg-elevated hover:text-highlighted"
            >
              <span>{{ t('connectHub.officialWebsite') }}</span>
              <UIcon name="i-lucide-arrow-up-right" class="size-3.5" aria-hidden="true" />
            </a>
          </div>
          <p class="max-w-2xl text-[14.5px] leading-7 text-muted">
            {{ t('connectHub.magpie.subtitle', { siteName }) }}
          </p>
        </header>

        <ConnectLowBalanceBanner :target="t('connectHub.magpie.title')" />

        <!-- Primary One-Click Magpie Import Card -->
        <section
          data-testid="connect-magpie-card"
          class="overflow-hidden rounded-2xl border border-default bg-default p-5 shadow-(--app-shadow-card) sm:p-6"
        >
          <div class="flex flex-col gap-4" :class="hasLiveKey ? 'sm:flex-row sm:items-center sm:justify-between' : ''">
            <div class="min-w-0 flex-1 break-words">
              <div class="flex flex-wrap items-center gap-2.5">
                <AgentBrandIcon icon-key="magpie" size="sm" />
                <h2 class="text-[16px] font-semibold text-highlighted">
                  {{ t('connectHub.magpie.cardTitle') }}
                </h2>
                <UBadge
                  v-if="hasLiveKey"
                  color="success"
                  variant="subtle"
                  size="xs"
                  data-testid="connect-magpie-key-ready"
                >
                  {{ activeKeyName || t('connectHub.agent.keyStatusReady') }}
                </UBadge>
              </div>
              <p class="mt-2 text-[13.5px] leading-6 text-muted">
                {{ t('connectHub.magpie.cardDesc', { siteName }) }}
              </p>
            </div>

            <div class="flex shrink-0 flex-wrap items-center gap-2.5">
              <a
                v-if="hasLiveKey && magpieAppDeeplink"
                :href="magpieAppDeeplink"
                data-testid="connect-magpie-import-link"
                class="inline-flex min-h-10 items-center justify-center gap-2 rounded-full bg-inverted px-5 text-[13.5px] font-medium text-inverted transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
                @click="onExternalDeeplinkClick('magpie', magpieAppDeeplink)"
              >
                <span>{{ t('connectHub.magpie.importBtn') }}</span>
              </a>
              <template v-else>
                <UButton
                  color="neutral"
                  variant="solid"
                  size="md"
                  class="min-h-10 rounded-full px-5 font-medium"
                  data-testid="connect-magpie-create-key"
                  @click="startCreateOrUnlock('magpie')"
                >
                  {{ hasSealedSelectableKey ? t('connectHub.magpie.unlockAndImportBtn') : t('connectHub.magpie.createAndImportBtn') }}
                </UButton>
                <a
                  v-if="magpieAppDeeplinkNoKey"
                  :href="magpieAppDeeplinkNoKey"
                  data-testid="connect-magpie-import-nokey"
                  class="inline-flex min-h-10 items-center justify-center rounded-full border border-default bg-elevated/60 px-4 text-[13px] font-medium text-toned transition-colors hover:bg-elevated hover:text-highlighted"
                  @click="onExternalDeeplinkClick('magpie', magpieAppDeeplinkNoKey)"
                >
                  {{ t('connectHub.magpie.importWithoutKeyBtn') }}
                </a>
              </template>
            </div>
          </div>

          <!-- Inline Key Controls when user already has keys or wants to switch -->
          <div
            v-if="userKeys.length > 0 || hasLiveKey"
            class="mt-4 flex flex-wrap items-center gap-2 border-t border-default/70 pt-3.5 text-xs"
          >
            <div v-if="userKeys.length > 0" class="min-w-[180px] max-w-xs flex-1">
              <Select
                :model-value="selectedKeyId"
                :options="userKeySelectOptions"
                :placeholder="t('connectHub.agent.selectKeyBtn')"
                :aria-label="t('connectHub.agent.selectKeyBtn')"
                data-testid="connect-key-select"
                @change="onSelectKeyPicked"
              />
            </div>
            <UButton
              v-if="hasLiveKey && selectedUserKey?.has_sealed_secret && !isSelectedKeyUnlocked"
              color="neutral"
              variant="outline"
              size="sm"
              icon="i-lucide-lock-open"
              class="rounded-xl"
              data-testid="connect-unlock-key-btn"
              @click="openUnlockDialog"
            >
              {{ t('connectHub.agent.unlockKeyBtn') }}
            </UButton>
            <UButton
              color="neutral"
              variant="ghost"
              size="sm"
              icon="i-lucide-plus"
              class="rounded-xl"
              data-testid="connect-create-key-secondary"
              @click="openCreateModal"
            >
              {{ t('connectHub.agent.createKeyBtn') }}
            </UButton>
          </div>

          <p class="mt-3.5 text-[12.5px] leading-5 text-dimmed">
            <span>{{ t('connectHub.magpie.browserPromptPrefix') }}</span>
            {{ ' ' }}
            <a
              :href="MAGPIE_DOWNLOAD_URL"
              target="_blank"
              rel="noopener noreferrer"
              class="font-medium text-toned underline decoration-default underline-offset-4 transition-colors hover:text-highlighted"
            >
              {{ t('connectHub.magpie.downloadLink') }}
            </a>
          </p>

          <!-- Calm fallback notice when magpie:// did not trigger focus loss -->
          <div
            v-if="fallbackNotice?.tool === 'magpie' && fallbackNotice.deeplink"
            data-testid="connect-magpie-fallback"
            class="mt-4 space-y-2.5 rounded-xl border border-primary/25 bg-primary/8 p-3.5 text-xs text-default"
          >
            <p class="leading-5 text-toned">{{ t('connectHub.magpie.fallbackHint') }}</p>
            <div class="flex flex-wrap items-center gap-2">
              <a
                :href="fallbackNotice.deeplink"
                data-testid="connect-magpie-retry"
                class="inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-default bg-default px-3 text-xs font-medium text-highlighted transition-colors hover:bg-elevated"
                @click="onExternalDeeplinkClick('magpie', fallbackNotice.deeplink)"
              >
                <UIcon name="i-lucide-rotate-cw" class="size-3" aria-hidden="true" />
                <span>{{ t('connectHub.magpie.retryOpen') }}</span>
              </a>
              <UButton
                color="neutral"
                variant="soft"
                size="xs"
                :icon="copiedId === 'magpie-deeplink' ? 'i-lucide-check' : 'i-lucide-copy'"
                @click="copyText('magpie-deeplink', fallbackNotice.deeplink)"
              >
                {{ copiedId === 'magpie-deeplink' ? t('connectHub.magpie.deeplinkCopied') : t('connectHub.magpie.copyDeeplink') }}
              </UButton>
              <a
                v-if="magpieWebFallbackUrl"
                :href="magpieWebFallbackUrl"
                target="_blank"
                rel="noopener noreferrer"
                data-testid="connect-magpie-web-fallback"
                class="inline-flex min-h-8 items-center gap-1 rounded-lg border border-default bg-default px-3 text-xs font-medium text-toned transition-colors hover:bg-elevated hover:text-highlighted"
              >
                <span>{{ t('connectHub.magpie.openWebImport') }}</span>
                <UIcon name="i-lucide-external-link" class="size-3" aria-hidden="true" />
              </a>
            </div>
          </div>
        </section>

        <!-- Agent Grid -->
        <section class="space-y-4">
          <div>
            <h2 class="text-[17px] font-semibold tracking-[-0.015em] text-highlighted">
              {{ t('connectHub.magpie.agentsSectionTitle') }}
            </h2>
            <p class="mt-1 text-[13.5px] leading-6 text-muted">
              {{ t('connectHub.magpie.agentsSectionDesc') }}
            </p>
          </div>
          <ConnectAgentGrid :items="agentCards" preferred-tool="magpie" />
        </section>
      </template>

      <!-- ==================== CC SWITCH HUB (/connect/cc-switch) ==================== -->
      <template v-else-if="viewMode === 'cc-switch'">
        <header class="space-y-2.5">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <div class="flex min-w-0 items-center gap-3">
              <span class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-default bg-elevated/80">
                <AgentBrandIcon icon-key="ccswitch" size="md" />
              </span>
              <h1 class="min-w-0 text-[26px] font-semibold leading-tight tracking-[-0.025em] text-highlighted sm:text-[28px]">
                {{ t('connectHub.ccSwitch.title') }}
              </h1>
            </div>
            <a
              :href="ccSwitchDownloadUrl"
              target="_blank"
              rel="noopener noreferrer"
              data-testid="connect-ccs-official"
              class="inline-flex min-h-10 shrink-0 items-center gap-1.5 rounded-full px-3 text-[13.5px] font-medium text-muted transition-colors hover:bg-elevated hover:text-highlighted"
            >
              <span>{{ t('connectHub.officialWebsite') }}</span>
              <UIcon name="i-lucide-arrow-up-right" class="size-3.5" aria-hidden="true" />
            </a>
          </div>
          <p class="max-w-2xl text-[14.5px] leading-7 text-muted">
            {{ t('connectHub.ccSwitch.subtitle') }}
          </p>
        </header>

        <ConnectLowBalanceBanner :target="t('connectHub.ccSwitch.title')" />

        <section class="space-y-4">
          <div>
            <h2 class="text-[17px] font-semibold tracking-[-0.015em] text-highlighted">
              {{ t('connectHub.ccSwitch.selectAgentTitle') }}
            </h2>
            <p class="mt-1 text-[13.5px] leading-6 text-muted">
              {{ t('connectHub.ccSwitch.selectAgentDesc') }}
            </p>
          </div>
          <ConnectAgentGrid :items="agentCards" preferred-tool="cc-switch" />
        </section>
      </template>

      <!-- ==================== AGENT STEP-BY-STEP GUIDE (/connect/:agent) ==================== -->
      <template v-else-if="activeAgent">
        <header class="space-y-3.5">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <div class="flex min-w-0 items-center gap-3">
              <span class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-default bg-elevated/80">
                <AgentBrandIcon :icon-key="activeAgent.iconKey" :platform="activeAgent.platform" size="md" />
              </span>
              <h1 class="min-w-0 text-[24px] font-semibold leading-tight tracking-[-0.025em] text-highlighted sm:text-[28px]">
                {{ activeAgent.name }}
              </h1>
            </div>
            <a
              :href="activeAgent.officialDocsUrl"
              target="_blank"
              rel="noopener noreferrer"
              class="inline-flex min-h-9 shrink-0 items-center gap-1.5 rounded-full px-3 text-[13.5px] font-medium text-muted transition-colors hover:bg-elevated hover:text-highlighted"
            >
              <span>{{ t('connectHub.officialWebsite') }}</span>
              <UIcon name="i-lucide-arrow-up-right" class="size-3.5" aria-hidden="true" />
            </a>
          </div>
          <p class="max-w-2xl text-[14.5px] leading-7 text-muted">
            {{ activeAgent.description }}
          </p>

          <!-- Optional Variant Toggle (e.g. Claude Code | Claude Desktop) -->
          <div
            v-if="activeAgent.variants && activeAgent.variants.length > 1"
            role="tablist"
            :aria-label="activeAgent.name"
            class="inline-flex flex-wrap items-center gap-1 rounded-full border border-default bg-muted/70 p-1"
            data-testid="connect-variant-tabs"
          >
            <button
              v-for="variant in activeAgent.variants"
              :key="variant.id"
              type="button"
              role="tab"
              :data-testid="`connect-variant-${variant.id}`"
              :aria-selected="activeVariantId === variant.id"
              class="min-h-8 rounded-full px-3.5 text-[13px] font-medium transition-colors"
              :class="activeVariantId === variant.id
                ? 'bg-default text-highlighted shadow-2xs ring-1 ring-inset ring-default'
                : 'text-muted hover:text-highlighted'"
              @click="selectVariant(variant.id)"
            >
              {{ variant.label }}
            </button>
          </div>
        </header>

        <ConnectLowBalanceBanner :target="activeVariantLabel" />

        <!-- 3-Step Vertical Numbered Walkthrough -->
        <ol class="space-y-8" data-testid="connect-agent-steps">
          <!-- Step 1: Install -->
          <li class="grid grid-cols-1 gap-3 sm:grid-cols-[2rem_minmax(0,1fr)] sm:gap-4">
            <span
              class="flex h-7 w-7 shrink-0 items-center justify-center rounded-full border border-default bg-elevated font-mono text-xs font-semibold tabular-nums text-toned"
              aria-hidden="true"
            >
              1
            </span>
            <div class="min-w-0 space-y-3">
              <div>
                <h2 class="text-[16px] font-semibold text-highlighted">
                  {{ t('connectHub.agent.step1Title', { name: activeVariantLabel }) }}
                </h2>
                <p class="mt-1 text-[13.5px] leading-6 text-muted">
                  {{ t('connectHub.agent.step1Desc') }}
                </p>
              </div>

              <div class="overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-card)">
                <div class="flex items-center justify-between gap-2 border-b border-default bg-muted/50 px-3 py-2">
                  <div class="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto scrollbar-hide" role="tablist">
                    <button
                      v-for="tab in activeInstallTabs"
                      :key="tab.id"
                      type="button"
                      role="tab"
                      :data-testid="`connect-install-tab-${tab.id}`"
                      :aria-selected="activeInstallTab.id === tab.id"
                      class="shrink-0 whitespace-nowrap rounded-full px-3 py-1 text-xs font-medium transition-colors"
                      :class="activeInstallTab.id === tab.id
                        ? 'bg-elevated text-highlighted ring-1 ring-inset ring-default'
                        : 'text-muted hover:text-highlighted'"
                      @click="activeInstallTabId = tab.id"
                    >
                      {{ tab.label }}
                    </button>
                  </div>
                  <UButton
                    color="neutral"
                    variant="ghost"
                    size="xs"
                    class="shrink-0"
                    :icon="copiedId === 'install-cmd' ? 'i-lucide-check' : 'i-lucide-copy'"
                    :aria-label="copiedId === 'install-cmd' ? t('common.copied') : t('common.copy')"
                    data-testid="connect-copy-install"
                    @click="copyText('install-cmd', activeInstallTab.command)"
                  >
                    <span class="hidden sm:inline">{{ copiedId === 'install-cmd' ? t('common.copied') : t('common.copy') }}</span>
                  </UButton>
                </div>
                <pre class="overflow-x-auto px-4 py-3.5 font-mono text-[13px] leading-6 text-highlighted"><code>{{ activeInstallTab.command }}</code></pre>
              </div>
              <p v-if="activeInstallHint" class="text-xs leading-5 text-muted">
                {{ activeInstallHint }}
              </p>
            </div>
          </li>

          <!-- Step 2: Connect via CC Switch / magpie OR Manual -->
          <li class="grid grid-cols-1 gap-3 sm:grid-cols-[2rem_minmax(0,1fr)] sm:gap-4">
            <span
              class="flex h-7 w-7 shrink-0 items-center justify-center rounded-full border border-default bg-elevated font-mono text-xs font-semibold tabular-nums text-toned"
              aria-hidden="true"
            >
              2
            </span>
            <div class="min-w-0 space-y-4">
              <div>
                <h2 class="text-[16px] font-semibold text-highlighted">
                  {{ t('connectHub.agent.step2Title', { name: activeVariantLabel, siteName }) }}
                </h2>
                <p class="mt-1 text-[13.5px] leading-6 text-muted">
                  <span>{{ t('connectHub.agent.step2Desc', { name: activeVariantLabel }) }}</span>
                  {{ ' ' }}
                  <router-link
                    to="/keys"
                    class="font-medium text-highlighted underline decoration-default underline-offset-4 transition-colors hover:text-primary"
                  >
                    {{ t('connectHub.manageInApiKeys') }}
                  </router-link>
                </p>
              </div>

              <!-- Tool Toggle: CC Switch | magpie -->
              <div
                role="tablist"
                class="inline-flex items-center gap-1 rounded-full border border-default bg-muted/70 p-1"
                data-testid="connect-tool-tabs"
              >
                <button
                  type="button"
                  role="tab"
                  data-testid="connect-tool-cc-switch"
                  :aria-selected="activeTool === 'cc-switch'"
                  class="min-h-8 rounded-full px-3.5 text-[13px] font-medium transition-colors"
                  :class="activeTool === 'cc-switch'
                    ? 'bg-default text-highlighted shadow-2xs ring-1 ring-inset ring-default'
                    : 'text-muted hover:text-highlighted'"
                  @click="activeTool = 'cc-switch'"
                >
                  CC Switch
                </button>
                <button
                  type="button"
                  role="tab"
                  data-testid="connect-tool-magpie"
                  :aria-selected="activeTool === 'magpie'"
                  class="min-h-8 rounded-full px-3.5 text-[13px] font-medium transition-colors"
                  :class="activeTool === 'magpie'
                    ? 'bg-default text-highlighted shadow-2xs ring-1 ring-inset ring-default'
                    : 'text-muted hover:text-highlighted'"
                  @click="activeTool = 'magpie'"
                >
                  magpie
                </button>
              </div>

              <!-- One-Click Tool Card -->
              <div
                data-testid="connect-tool-card"
                class="rounded-2xl border border-default bg-default p-5 shadow-(--app-shadow-card)"
              >
                <template v-if="activeTool === 'cc-switch'">
                  <div class="flex flex-col justify-between gap-4 sm:flex-row sm:items-center">
                    <div class="min-w-0 flex-1">
                      <div class="flex items-center gap-2.5">
                        <AgentBrandIcon icon-key="ccswitch" size="sm" />
                        <h3 class="text-[15px] font-semibold text-highlighted">
                          {{ t('connectHub.ccSwitch.cardTitle') }}
                        </h3>
                      </div>
                      <p class="mt-2 text-[13.5px] leading-6 text-muted">
                        {{ t('connectHub.ccSwitch.cardDesc', { siteName, agent: activeVariantLabel }) }}
                      </p>
                    </div>
                    <div class="flex shrink-0 flex-wrap items-center gap-2">
                      <a
                        v-if="hasLiveKey && directCcSwitchDeeplink && !activeRequiresModelInCcs"
                        :href="directCcSwitchDeeplink"
                        data-testid="connect-ccs-import-link"
                        class="inline-flex min-h-10 items-center justify-center rounded-full bg-inverted px-5 text-[13.5px] font-medium text-inverted transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
                        @click="onExternalDeeplinkClick('cc-switch', directCcSwitchDeeplink)"
                      >
                        {{ t('connectHub.ccSwitch.importToAgentBtn', { agent: activeVariantLabel }) }}
                      </a>
                      <UButton
                        v-else-if="hasLiveKey"
                        color="neutral"
                        variant="solid"
                        size="md"
                        class="min-h-10 rounded-full px-5 font-medium"
                        data-testid="connect-ccs-open-modal"
                        @click="openCcsImportModal"
                      >
                        {{ t('connectHub.ccSwitch.importToAgentBtn', { agent: activeVariantLabel }) }}
                      </UButton>
                      <UButton
                        v-else
                        color="neutral"
                        variant="solid"
                        size="md"
                        class="min-h-10 rounded-full px-5 font-medium"
                        data-testid="connect-ccs-create-key"
                        @click="startCreateOrUnlock('cc-switch')"
                      >
                        {{ hasSealedSelectableKey ? t('connectHub.agent.unlockKeyBtn') : t('connectHub.ccSwitch.createAndImportBtn') }}
                      </UButton>
                      <UButton
                        v-if="hasLiveKey && !activeRequiresModelInCcs"
                        color="neutral"
                        variant="ghost"
                        size="sm"
                        class="rounded-full"
                        data-testid="connect-ccs-pick-model"
                        @click="openCcsImportModal"
                      >
                        {{ t('connectHub.ccSwitch.chooseModelBtn') }}
                      </UButton>
                    </div>
                  </div>

                  <p class="mt-3.5 text-[12.5px] leading-5 text-dimmed">
                    <span>{{ t('connectHub.ccSwitch.browserPromptPrefix') }}</span>
                    {{ ' ' }}
                    <a
                      :href="ccSwitchDownloadUrl"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="font-medium text-toned underline decoration-default underline-offset-4 transition-colors hover:text-highlighted"
                    >
                      {{ t('connectHub.ccSwitch.downloadLink') }}
                    </a>
                  </p>

                  <div
                    v-if="fallbackNotice?.tool === 'cc-switch' && fallbackNotice.deeplink"
                    data-testid="connect-ccs-fallback"
                    class="mt-4 space-y-2.5 rounded-xl border border-primary/25 bg-primary/8 p-3.5 text-xs text-default"
                  >
                    <p class="leading-5 text-toned">{{ t('connectHub.ccSwitch.fallbackHint') }}</p>
                    <div class="flex flex-wrap items-center gap-2">
                      <a
                        :href="fallbackNotice.deeplink"
                        class="inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-default bg-default px-3 text-xs font-medium text-highlighted transition-colors hover:bg-elevated"
                        @click="onExternalDeeplinkClick('cc-switch', fallbackNotice.deeplink)"
                      >
                        <UIcon name="i-lucide-rotate-cw" class="size-3" aria-hidden="true" />
                        <span>{{ t('connectHub.ccSwitch.retryOpen') }}</span>
                      </a>
                      <UButton
                        color="neutral"
                        variant="soft"
                        size="xs"
                        :icon="copiedId === 'ccs-deeplink' ? 'i-lucide-check' : 'i-lucide-copy'"
                        @click="copyText('ccs-deeplink', fallbackNotice.deeplink)"
                      >
                        {{ copiedId === 'ccs-deeplink' ? t('connectHub.ccSwitch.deeplinkCopied') : t('connectHub.ccSwitch.copyDeeplink') }}
                      </UButton>
                    </div>
                  </div>
                </template>

                <template v-else>
                  <div class="flex flex-col gap-4" :class="hasLiveKey ? 'sm:flex-row sm:items-center sm:justify-between' : ''">
                    <div class="min-w-0 flex-1 break-words">
                      <div class="flex items-center gap-2.5">
                        <AgentBrandIcon icon-key="magpie" size="sm" />
                        <h3 class="text-[15px] font-semibold text-highlighted">
                          {{ t('connectHub.magpie.cardTitle') }}
                        </h3>
                      </div>
                      <p class="mt-2 text-[13.5px] leading-6 text-muted">
                        {{ t('connectHub.magpie.cardDesc', { siteName }) }}
                      </p>
                    </div>
                    <div class="flex shrink-0 flex-wrap items-center gap-2.5">
                      <a
                        v-if="hasLiveKey && magpieAppDeeplink"
                        :href="magpieAppDeeplink"
                        data-testid="connect-agent-magpie-link"
                        class="inline-flex min-h-10 items-center justify-center rounded-full bg-inverted px-5 text-[13.5px] font-medium text-inverted transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
                        @click="onExternalDeeplinkClick('magpie', magpieAppDeeplink)"
                      >
                        {{ t('connectHub.magpie.importBtn') }}
                      </a>
                      <template v-else>
                        <UButton
                          color="neutral"
                          variant="solid"
                          size="md"
                          class="min-h-10 rounded-full px-5 font-medium"
                          data-testid="connect-agent-magpie-create"
                          @click="startCreateOrUnlock('magpie')"
                        >
                          {{ hasSealedSelectableKey ? t('connectHub.magpie.unlockAndImportBtn') : t('connectHub.magpie.createAndImportBtn') }}
                        </UButton>
                        <a
                          v-if="magpieAppDeeplinkNoKey"
                          :href="magpieAppDeeplinkNoKey"
                          class="inline-flex min-h-10 items-center justify-center rounded-full border border-default bg-elevated/60 px-4 text-[13px] font-medium text-toned transition-colors hover:bg-elevated hover:text-highlighted"
                          @click="onExternalDeeplinkClick('magpie', magpieAppDeeplinkNoKey)"
                        >
                          {{ t('connectHub.magpie.importWithoutKeyBtn') }}
                        </a>
                      </template>
                    </div>
                  </div>
                  <p class="mt-3.5 text-[12.5px] leading-5 text-dimmed">
                    <span>{{ t('connectHub.magpie.browserPromptPrefix') }}</span>
                    {{ ' ' }}
                    <a
                      :href="MAGPIE_DOWNLOAD_URL"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="font-medium text-toned underline decoration-default underline-offset-4 transition-colors hover:text-highlighted"
                    >
                      {{ t('connectHub.magpie.downloadLink') }}
                    </a>
                  </p>
                  <div
                    v-if="fallbackNotice?.tool === 'magpie' && fallbackNotice.deeplink"
                    data-testid="connect-agent-magpie-fallback"
                    class="mt-4 space-y-2.5 rounded-xl border border-primary/25 bg-primary/8 p-3.5 text-xs text-default"
                  >
                    <p class="leading-5 text-toned">{{ t('connectHub.magpie.fallbackHint') }}</p>
                    <div class="flex flex-wrap items-center gap-2">
                      <a
                        :href="fallbackNotice.deeplink"
                        class="inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-default bg-default px-3 text-xs font-medium text-highlighted transition-colors hover:bg-elevated"
                        @click="onExternalDeeplinkClick('magpie', fallbackNotice.deeplink)"
                      >
                        <UIcon name="i-lucide-rotate-cw" class="size-3" aria-hidden="true" />
                        <span>{{ t('connectHub.magpie.retryOpen') }}</span>
                      </a>
                      <UButton
                        color="neutral"
                        variant="soft"
                        size="xs"
                        :icon="copiedId === 'magpie-deeplink' ? 'i-lucide-check' : 'i-lucide-copy'"
                        @click="copyText('magpie-deeplink', fallbackNotice.deeplink)"
                      >
                        {{ copiedId === 'magpie-deeplink' ? t('connectHub.magpie.deeplinkCopied') : t('connectHub.magpie.copyDeeplink') }}
                      </UButton>
                      <a
                        v-if="magpieWebFallbackUrl"
                        :href="magpieWebFallbackUrl"
                        target="_blank"
                        rel="noopener noreferrer"
                        class="inline-flex min-h-8 items-center gap-1 rounded-lg border border-default bg-default px-3 text-xs font-medium text-toned transition-colors hover:bg-elevated hover:text-highlighted"
                      >
                        <span>{{ t('connectHub.magpie.openWebImport') }}</span>
                        <UIcon name="i-lucide-external-link" class="size-3" aria-hidden="true" />
                      </a>
                    </div>
                  </div>
                </template>
              </div>

              <!-- Manual Config Block with inline key status & one-click Create Key -->
              <div class="space-y-3 pt-1">
                <div>
                  <h3 class="text-[14.5px] font-semibold text-highlighted">
                    {{ t('connectHub.agent.orManualConfig') }}
                  </h3>
                  <p class="mt-1 text-[13.5px] leading-6 text-muted">
                    {{ activeManualDescription }}
                  </p>
                </div>

                <div
                  data-testid="connect-manual-card"
                  class="overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-card)"
                >
                  <div class="flex flex-wrap items-center justify-between gap-2 border-b border-default bg-muted/50 px-3.5 py-2">
                    <div class="flex min-w-0 items-center gap-1 overflow-x-auto scrollbar-hide" role="tablist">
                      <button
                        v-for="tab in activeManualTabs"
                        :key="tab.id"
                        type="button"
                        role="tab"
                        :data-testid="`connect-manual-tab-${tab.id}`"
                        :aria-selected="activeManualTab.id === tab.id"
                        class="shrink-0 whitespace-nowrap rounded-full px-2.5 py-1 text-xs font-medium transition-colors"
                        :class="activeManualTab.id === tab.id
                          ? 'bg-elevated text-highlighted ring-1 ring-inset ring-default'
                          : 'text-muted hover:text-highlighted'"
                        @click="activeManualTabId = tab.id"
                      >
                        {{ tab.label }}
                      </button>
                    </div>

                    <div class="flex flex-wrap items-center gap-2">
                      <template v-if="hasLiveKey">
                        <span class="inline-flex items-center gap-1.5 text-xs font-medium text-success">
                          <span class="h-1.5 w-1.5 rounded-full bg-success" aria-hidden="true" />
                          <span>{{ activeKeyName || t('connectHub.agent.keyStatusReady') }}</span>
                        </span>
                        <UButton
                          color="neutral"
                          variant="ghost"
                          size="xs"
                          :icon="maskKey ? 'i-lucide-eye' : 'i-lucide-eye-off'"
                          @click="maskKey = !maskKey"
                        >
                          {{ maskKey ? t('connectHub.agent.showPlainKey') : t('connectHub.agent.hidePlainKey') }}
                        </UButton>
                        <UButton
                          color="neutral"
                          variant="soft"
                          size="xs"
                          :icon="copiedId === 'manual-snippet' ? 'i-lucide-check' : 'i-lucide-copy'"
                          data-testid="connect-copy-manual"
                          @click="copyText('manual-snippet', activeManualRawCode)"
                        >
                          {{ copiedId === 'manual-snippet' ? t('common.copied') : t('common.copy') }}
                        </UButton>
                      </template>
                      <template v-else>
                        <span class="text-xs text-dimmed" data-testid="connect-manual-key-status">
                          {{ userKeys.length > 0 ? t('connectHub.agent.keyStatusLocked') : t('connectHub.agent.keyStatusUncreated') }}
                        </span>
                        <UButton
                          v-if="hasSealedSelectableKey"
                          color="neutral"
                          variant="outline"
                          size="xs"
                          class="rounded-full"
                          data-testid="connect-manual-unlock-key"
                          @click="openUnlockDialog"
                        >
                          {{ t('connectHub.agent.unlockKeyBtn') }}
                        </UButton>
                        <UButton
                          color="neutral"
                          variant="solid"
                          size="xs"
                          class="rounded-full px-3 font-medium"
                          data-testid="connect-manual-create-key"
                          @click="openCreateModal"
                        >
                          {{ t('connectHub.agent.createKeyBtn') }}
                        </UButton>
                      </template>
                    </div>
                  </div>
                  <pre
                    data-testid="connect-manual-code"
                    class="overflow-x-auto px-4 py-3.5 font-mono text-[13px] leading-6 text-highlighted"
                  ><code>{{ activeManualDisplayCode }}</code></pre>
                </div>

                <ul v-if="activeManualNotes.length" class="space-y-1.5 pl-4 text-[13px] leading-6 text-muted list-disc">
                  <li v-for="note in activeManualNotes" :key="note" class="wrap-anywhere">{{ note }}</li>
                </ul>
              </div>
            </div>
          </li>

          <!-- Step 3: Launch -->
          <li class="grid grid-cols-1 gap-3 sm:grid-cols-[2rem_minmax(0,1fr)] sm:gap-4">
            <span
              class="flex h-7 w-7 shrink-0 items-center justify-center rounded-full border border-default bg-elevated font-mono text-xs font-semibold tabular-nums text-toned"
              aria-hidden="true"
            >
              3
            </span>
            <div class="min-w-0 space-y-3">
              <div>
                <h2 class="text-[16px] font-semibold text-highlighted">
                  {{ activeLaunchTitle }}
                </h2>
                <p class="mt-1 text-[13.5px] leading-6 text-muted">
                  {{ activeLaunchDescription }}
                </p>
              </div>

              <div class="overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-card)">
                <div class="flex items-center justify-between gap-2 border-b border-default bg-muted/50 px-4 py-2">
                  <span class="font-mono text-xs text-muted">{{ activeLaunchLabel }}</span>
                  <UButton
                    color="neutral"
                    variant="ghost"
                    size="xs"
                    :icon="copiedId === 'launch-cmd' ? 'i-lucide-check' : 'i-lucide-copy'"
                    data-testid="connect-copy-launch"
                    @click="copyText('launch-cmd', activeLaunchCommand)"
                  >
                    {{ copiedId === 'launch-cmd' ? t('common.copied') : t('common.copy') }}
                  </UButton>
                </div>
                <pre class="overflow-x-auto px-4 py-3.5 font-mono text-[13px] leading-6 text-highlighted"><code>{{ activeLaunchCommand }}</code></pre>
              </div>

              <p class="text-[13px] leading-6 text-muted">
                <span>{{ t('connectHub.agent.requestsLogHint') }}</span>
                {{ ' ' }}
                <router-link
                  to="/usage"
                  data-testid="connect-view-usage"
                  class="font-medium text-highlighted underline decoration-default underline-offset-4 transition-colors hover:text-primary"
                >
                  {{ t('connectHub.viewUsageLogs') }}
                </router-link>
              </p>
            </div>
          </li>
        </ol>
      </template>

      <!-- Fallback for unknown agent id -->
      <template v-else>
        <div class="space-y-4">
          <h1 class="text-[24px] font-semibold text-highlighted">{{ t('connectHub.agent.unknownAgentTitle') }}</h1>
          <p class="text-[14px] leading-6 text-muted">{{ t('connectHub.agent.unknownAgentDesc') }}</p>
          <ConnectAgentGrid :items="agentCards" preferred-tool="magpie" />
        </div>
      </template>

      <!-- Shared quiet footer strip linking to full docs / mobile setup -->
      <footer class="flex flex-wrap items-center justify-between gap-3 border-t border-default pt-5 text-[13px] text-muted">
        <span>{{ t('connectHub.moreAgentsDocsHint') }}</span>
        <router-link
          to="/docs?page=agent-setup"
          data-testid="connect-open-full-docs"
          class="inline-flex items-center gap-1.5 font-medium text-highlighted transition-colors hover:text-primary"
        >
          <span>{{ t('connectHub.openFullDocs') }}</span>
          <UIcon name="i-lucide-arrow-right" class="size-3.5" aria-hidden="true" />
        </router-link>
      </footer>
    </div>

    <!-- Reused Key Lifecycle & CC Switch Dialogs -->
    <CreateApiKeyModal
      :show="showCreateModal"
      :default-name="defaultNewKeyName"
      :preferred-platform="activeAgent?.recommendedPlatform ?? null"
      @created="onKeyCreated"
      @close="closeCreateModal"
    />

    <RevealApiKeyDialog
      :show="showRevealDialog"
      :api-key="selectedUserKey"
      :hide-ccs-import="false"
      @revealed="onKeyRevealed"
      @import-ccs="onImportCcsFromDialog"
      @use="closeRevealDialog"
      @close="closeRevealDialog"
    />

    <ApiKeySecretDialog
      :show="showSecretDialog"
      :api-key="secretRow"
      :secret="secretPlaintext"
      :hide-ccs-import="false"
      :can-seal="secretCanSeal"
      :default-seal="false"
      :auth-factor="secretAuthFactor"
      :verified-password="secretVerifiedPassword"
      @close="closeSecretDialog"
      @use="closeSecretDialog"
      @import-ccs="onImportCcsFromDialog"
      @sealed="onSecretSealed"
    />

    <CcsImportModal
      :show="showCcsImportModal"
      :api-key="liveApiKey"
      :platform="activeKeyPlatform"
      :base-url="endpointOrigin"
      :site-name="siteName"
      :default-app="activeCcSwitchApp"
      @close="showCcsImportModal = false"
    />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import AgentBrandIcon from '@/components/docs/AgentBrandIcon.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import ConnectLowBalanceBanner from '@/components/connect/ConnectLowBalanceBanner.vue'
import ConnectAgentGrid from '@/components/connect/ConnectAgentGrid.vue'
import CreateApiKeyModal, { type CreatedApiKeyPayload } from '@/components/keys/CreateApiKeyModal.vue'
import RevealApiKeyDialog from '@/components/keys/RevealApiKeyDialog.vue'
import ApiKeySecretDialog from '@/components/keys/ApiKeySecretDialog.vue'
import CcsImportModal from '@/components/keys/CcsImportModal.vue'
import { keysAPI } from '@/api'
import { useAppStore } from '@/stores'
import { useEphemeralKeyStore } from '@/stores/ephemeralKeys'
import { useClipboard } from '@/composables/useClipboard'
import { apiSiteRoot } from '@/utils/apiBaseUrl'
import { resolveEffectiveApiBaseUrl, resolveSiteDisplayName } from '@/utils/siteBrand'
import {
  buildCcSwitchImportDeeplink,
  type CcSwitchApp,
} from '@/utils/ccswitchImport'
import {
  buildMagpieAppDeeplink,
  buildMagpieWebFallbackUrl,
  MAGPIE_DOWNLOAD_URL,
} from '@/utils/magpieImport'
import { CC_SWITCH_HOME_EN, CC_SWITCH_HOME_ZH } from '@/data/agentSetupGuides'
import {
  getConnectHubAgents,
  getConnectHubCardItems,
  type ConnectToolId,
} from '@/data/connectHubGuides'
import type { ApiKey, GroupPlatform } from '@/types'

const LAUNCH_FALLBACK_DELAY_MS = 1300

const route = useRoute()
const router = useRouter()
const { t, locale } = useI18n()
const appStore = useAppStore()
const ephemeralKeys = useEphemeralKeyStore()
const { copyToClipboard } = useClipboard()

const isSubsite = computed(() => Boolean(appStore.isSubsite || (appStore.subsiteId ?? 0) > 0))
const siteName = computed(() =>
  resolveSiteDisplayName(appStore.cachedPublicSettings?.site_name || appStore.siteName, {
    isSubsite: isSubsite.value,
    subsiteDomain: appStore.subsiteDomain,
  }),
)
const siteLogo = computed(() => appStore.cachedPublicSettings?.site_logo || appStore.siteLogo || '/logo.svg')
const endpointOrigin = computed(() => {
  const configured = apiSiteRoot(
    resolveEffectiveApiBaseUrl(appStore.apiBaseUrl || appStore.cachedPublicSettings?.api_base_url, {
      isSubsite: isSubsite.value,
      subsiteDomain: appStore.subsiteDomain,
    }),
  )
  if (configured) return configured
  return typeof window !== 'undefined' ? window.location.origin.replace(/\/+$/, '') : 'https://api.example.com'
})
const ccSwitchDownloadUrl = computed(() =>
  locale.value.toLowerCase().startsWith('zh') ? CC_SWITCH_HOME_ZH : CC_SWITCH_HOME_EN,
)

// Route mode resolution: /connect/magpie | /connect/cc-switch | /connect/:agent
const viewMode = computed<'magpie' | 'cc-switch' | 'agent'>(() => {
  if (route.path === '/connect/magpie' || route.name === 'ConnectMagpie') return 'magpie'
  if (route.path === '/connect/cc-switch' || route.name === 'ConnectCcSwitch') return 'cc-switch'
  return 'agent'
})

const routeAgentParam = computed(() =>
  typeof route.params.agent === 'string' ? route.params.agent.trim().toLowerCase() : '',
)

// Key state (shared with ephemeralKeys so keys created/unlocked anywhere in session carry over)
const userKeys = ref<ApiKey[]>([])
const selectedKeyId = ref<number | null>(null)
const liveApiKey = ref('')
const activeKeyName = ref('')
const activeKeyPlatform = ref<GroupPlatform | null>(null)
const maskKey = ref(true)

const hasLiveKey = computed(() => liveApiKey.value.trim().length > 0)
const maskedDisplayKey = computed(() => {
  const raw = liveApiKey.value.trim()
  if (!raw) return 'sk-••••••••••••'
  if (!maskKey.value) return raw
  if (raw.length <= 12) return '••••••••••••'
  return `${raw.slice(0, 7)}••••••••${raw.slice(-4)}`
})

const selectedUserKey = computed<ApiKey | null>(() => {
  if (selectedKeyId.value == null) return userKeys.value[0] ?? null
  return userKeys.value.find((k) => k.id === selectedKeyId.value) ?? userKeys.value[0] ?? null
})
const isSelectedKeyUnlocked = computed(
  () => selectedUserKey.value != null && Boolean(ephemeralKeys.has(selectedUserKey.value.id)),
)
const hasSealedSelectableKey = computed(() =>
  Boolean(selectedUserKey.value?.has_sealed_secret && !isSelectedKeyUnlocked.value),
)

const userKeySelectOptions = computed<SelectOption[]>(() =>
  userKeys.value.map((k) => ({
    value: k.id,
    label: `${k.name} (${k.key_masked})`,
  })),
)

// Catalog & active agent
const catalogOptionsRaw = computed(() => ({
  siteName: siteName.value,
  origin: endpointOrigin.value,
  apiKey: hasLiveKey.value ? liveApiKey.value.trim() : undefined,
  isSubsite: isSubsite.value,
}))
const catalogOptionsDisplay = computed(() => ({
  siteName: siteName.value,
  origin: endpointOrigin.value,
  apiKey: hasLiveKey.value ? maskedDisplayKey.value : undefined,
  isSubsite: isSubsite.value,
}))

const agentsRaw = computed(() => getConnectHubAgents(locale.value, catalogOptionsRaw.value))
const agentsDisplay = computed(() => getConnectHubAgents(locale.value, catalogOptionsDisplay.value))
const agentCards = computed(() => getConnectHubCardItems(locale.value, catalogOptionsDisplay.value))

const activeAgent = computed(() => {
  const id = routeAgentParam.value
  if (id === 'claude-desktop') {
    return agentsDisplay.value.find((a) => a.id === 'claude-code') ?? null
  }
  return agentsDisplay.value.find((a) => a.id === id) ?? null
})
const activeAgentRaw = computed(() => {
  const id = routeAgentParam.value
  if (id === 'claude-desktop') {
    return agentsRaw.value.find((a) => a.id === 'claude-code') ?? null
  }
  return agentsRaw.value.find((a) => a.id === id) ?? null
})

const activeAgentId = computed(() => activeAgent.value?.id ?? '')

// Variant / tool / tab state
const activeVariantId = ref('')
const activeTool = ref<ConnectToolId>('cc-switch')
const activeInstallTabId = ref('')
const activeManualTabId = ref('')

const activeVariant = computed(() => {
  const variants = activeAgent.value?.variants
  if (!variants?.length) return null
  return variants.find((v) => v.id === activeVariantId.value) ?? variants[0]
})
const activeVariantRaw = computed(() => {
  const variants = activeAgentRaw.value?.variants
  if (!variants?.length) return null
  return variants.find((v) => v.id === activeVariantId.value) ?? variants[0]
})

const activeVariantLabel = computed(
  () => activeVariant.value?.label || activeAgent.value?.cardName || activeAgent.value?.name || '',
)
const activeCcSwitchApp = computed<CcSwitchApp>(
  () => activeVariant.value?.ccSwitchApp ?? activeAgent.value?.ccSwitchApp ?? 'claude',
)
const activeRequiresModelInCcs = computed(() =>
  Boolean(activeVariant.value?.requiresModelInCcs ?? activeAgent.value?.requiresModelInCcs),
)
const activeInstallTabs = computed(
  () => activeVariant.value?.installTabs ?? activeAgent.value?.installTabs ?? [],
)
const activeInstallTab = computed(
  () => activeInstallTabs.value.find((t) => t.id === activeInstallTabId.value) ?? activeInstallTabs.value[0] ?? { id: '', label: '', command: '' },
)
const activeInstallHint = computed(
  () => activeVariant.value?.installHint ?? activeAgent.value?.installHint ?? '',
)
const activeManualDescription = computed(
  () => activeVariant.value?.manualDescription ?? activeAgent.value?.manualDescription ?? '',
)
const activeManualTabs = computed(
  () => activeVariant.value?.manualTabs ?? activeAgent.value?.manualTabs ?? [],
)
const activeManualTabsRaw = computed(
  () => activeVariantRaw.value?.manualTabs ?? activeAgentRaw.value?.manualTabs ?? [],
)
const activeManualTab = computed(
  () => activeManualTabs.value.find((t) => t.id === activeManualTabId.value) ?? activeManualTabs.value[0] ?? { id: '', label: '', code: '' },
)
const activeManualDisplayCode = computed(() => activeManualTab.value.code)
const activeManualRawCode = computed(() => {
  const match = activeManualTabsRaw.value.find((t) => t.id === activeManualTab.value.id)
  return match?.code ?? activeManualTab.value.code
})
const activeManualNotes = computed(
  () => activeVariant.value?.manualNotes ?? activeAgent.value?.manualNotes ?? [],
)
const activeLaunchTitle = computed(
  () => activeVariant.value?.launchTitle ?? activeAgent.value?.launchTitle ?? '',
)
const activeLaunchDescription = computed(
  () => activeVariant.value?.launchDescription ?? activeAgent.value?.launchDescription ?? '',
)
const activeLaunchLabel = computed(
  () => activeVariant.value?.launchLabel ?? activeAgent.value?.launchLabel ?? '',
)
const activeLaunchCommand = computed(
  () => activeVariant.value?.launchCommand ?? activeAgent.value?.launchCommand ?? '',
)

const defaultNewKeyName = computed(() => {
  if (viewMode.value === 'magpie') return 'magpie'
  if (activeVariantLabel.value) return activeVariantLabel.value
  return 'Agent Key'
})

// Official Magpie & CC Switch Deeplinks
const magpieAppDeeplink = computed(() =>
  buildMagpieAppDeeplink({
    baseUrl: endpointOrigin.value,
    providerName: siteName.value,
    apiKey: liveApiKey.value.trim() || undefined,
    iconUrl: siteLogo.value,
    isSubsite: isSubsite.value,
  }),
)
const magpieAppDeeplinkNoKey = computed(() =>
  buildMagpieAppDeeplink({
    baseUrl: endpointOrigin.value,
    providerName: siteName.value,
    iconUrl: siteLogo.value,
    isSubsite: isSubsite.value,
  }),
)
const magpieWebFallbackUrl = computed(() =>
  buildMagpieWebFallbackUrl({
    baseUrl: endpointOrigin.value,
    providerName: siteName.value,
    apiKey: liveApiKey.value.trim() || undefined,
    iconUrl: siteLogo.value,
    isSubsite: isSubsite.value,
  }),
)

const directCcSwitchDeeplink = computed(() => {
  const key = liveApiKey.value.trim()
  if (!key) return ''
  const usageScript = `({
    request: {
      url: "{{baseUrl}}".replace(/\\/+$/, "").replace(/\\/v1$/, "") + "/v1/usage",
      method: "GET",
      headers: { "Authorization": "Bearer {{apiKey}}" }
    },
    extractor: function(response) {
      const remaining = response?.remaining ?? response?.quota?.remaining ?? response?.balance;
      const unit = response?.unit ?? response?.quota?.unit ?? "USD";
      return {
        isValid: response?.is_active ?? response?.isValid ?? true,
        remaining,
        unit
      };
    }
  })`
  return buildCcSwitchImportDeeplink({
    baseUrl: endpointOrigin.value,
    platform: activeKeyPlatform.value ?? activeAgent.value?.recommendedPlatform ?? 'anthropic',
    providerName: siteName.value,
    apiKey: key,
    usageScript,
    app: activeCcSwitchApp.value,
  })
})

// Calm fallback detection (blur/visibilitychange, never red toast or 100ms timer)
const fallbackNotice = ref<{ tool: ConnectToolId; deeplink: string } | null>(null)
let fallbackTimer: ReturnType<typeof setTimeout> | null = null
let fallbackCleanup: (() => void) | null = null

function clearFallbackWatch() {
  if (fallbackTimer) {
    clearTimeout(fallbackTimer)
    fallbackTimer = null
  }
  if (fallbackCleanup) {
    fallbackCleanup()
    fallbackCleanup = null
  }
}

function onExternalDeeplinkClick(tool: ConnectToolId, deeplink: string) {
  clearFallbackWatch()
  if (!deeplink || typeof window === 'undefined') return
  let left = false
  const markLeft = () => {
    left = true
    clearFallbackWatch()
  }
  const onVis = () => {
    if (document.hidden) markLeft()
  }
  window.addEventListener('blur', markLeft, { once: true })
  document.addEventListener('visibilitychange', onVis)
  fallbackCleanup = () => {
    window.removeEventListener('blur', markLeft)
    document.removeEventListener('visibilitychange', onVis)
  }
  fallbackTimer = setTimeout(() => {
    clearFallbackWatch()
    if (!left) {
      fallbackNotice.value = { tool, deeplink }
    }
  }, LAUNCH_FALLBACK_DELAY_MS)
}

// Clipboard helper
const copiedId = ref('')
let copiedTimer: ReturnType<typeof setTimeout> | null = null

async function copyText(id: string, value: string) {
  if (!value) return
  const ok = await copyToClipboard(value, t('common.copied'))
  if (!ok) return
  copiedId.value = id
  if (copiedTimer) clearTimeout(copiedTimer)
  copiedTimer = setTimeout(() => {
    copiedId.value = ''
    copiedTimer = null
  }, 2000)
}

// Modals & key creation / unlock flows
const showCreateModal = ref(false)
const showRevealDialog = ref(false)
const showSecretDialog = ref(false)
const showCcsImportModal = ref(false)
const secretRow = ref<ApiKey | null>(null)
const secretPlaintext = ref('')
const secretCanSeal = ref(false)
const secretAuthFactor = ref('')
const secretVerifiedPassword = ref('')
const pendingAction = ref<ConnectToolId | null>(null)

function selectVariant(id: string) {
  activeVariantId.value = id
  void router.replace({
    query: {
      ...route.query,
      variant: id === activeAgent.value?.id ? undefined : id,
    },
  })
}

function applyKey(item: ApiKey, secret: string) {
  selectedKeyId.value = item.id
  liveApiKey.value = secret
  activeKeyName.value = item.name
  activeKeyPlatform.value = item.group?.platform ?? null
}

async function hydrateFromEphemeralStore() {
  const latest = ephemeralKeys.recallLatest()
  if (latest) {
    let matched = userKeys.value.find((k) => k.id === latest.id)
    if (!matched && typeof keysAPI.getById === 'function') {
      try {
        const fetched = await keysAPI.getById(latest.id)
        if (fetched && fetched.id === latest.id && (!fetched.status || fetched.status === 'active')) {
          userKeys.value = [fetched, ...userKeys.value.filter((k) => k.id !== fetched.id)]
          matched = fetched
        }
      } catch {
        // Leave secret unset if metadata cannot be fetched so we never pair a secret with another key row.
        return
      }
    }
    if (matched) {
      applyKey(matched, latest.secret)
    }
    return
  }
  if (ephemeralKeys.pastedPlaintext && userKeys.value.length === 0) {
    liveApiKey.value = ephemeralKeys.pastedPlaintext
  }
}

async function loadUserKeys() {
  try {
    const res = await keysAPI.list(1, 20, { status: 'active' })
    const items = Array.isArray(res?.items) ? res.items : []
    userKeys.value = items
    await hydrateFromEphemeralStore()
    if (selectedKeyId.value == null && items.length > 0) {
      const sealed = items.find((k) => k.has_sealed_secret)
      selectedKeyId.value = sealed?.id ?? items[0].id
    }
  } catch {
    await hydrateFromEphemeralStore()
  }
}

function onSelectKeyPicked(value: string | number | boolean | null) {
  const nextId = typeof value === 'number' ? value : Number(value)
  if (!Number.isFinite(nextId)) return
  selectedKeyId.value = nextId
  const remembered = ephemeralKeys.recall(nextId)
  const item = userKeys.value.find((k) => k.id === nextId)
  if (remembered && item) {
    ephemeralKeys.setActiveKey(nextId)
    applyKey(item, remembered)
  } else {
    liveApiKey.value = ''
    activeKeyName.value = ''
    activeKeyPlatform.value = item?.group?.platform ?? null
  }
}

function startCreateOrUnlock(tool: ConnectToolId) {
  pendingAction.value = tool
  if (hasSealedSelectableKey.value) {
    openUnlockDialog()
  } else {
    openCreateModal()
  }
}

function openCreateModal() {
  showCreateModal.value = true
}

function closeCreateModal() {
  showCreateModal.value = false
  if (!showSecretDialog.value) {
    pendingAction.value = null
  }
}

function openUnlockDialog() {
  if (!selectedUserKey.value) return
  showRevealDialog.value = true
}

function closeRevealDialog() {
  showRevealDialog.value = false
  if (hasLiveKey.value && pendingAction.value === 'cc-switch' && activeRequiresModelInCcs.value) {
    pendingAction.value = null
    showCcsImportModal.value = true
    return
  }
  pendingAction.value = null
}

function onKeyCreated(payload: CreatedApiKeyPayload) {
  if (!userKeys.value.some((k) => k.id === payload.key.id)) {
    userKeys.value = [payload.key, ...userKeys.value]
  }
  ephemeralKeys.remember(payload.key.id, payload.secret)
  applyKey(payload.key, payload.secret)
  secretRow.value = payload.key
  secretPlaintext.value = payload.secret
  secretCanSeal.value = payload.canSeal
  secretAuthFactor.value = payload.authFactor
  secretVerifiedPassword.value = payload.verifiedPassword
  showSecretDialog.value = true
}

function onKeyRevealed(secret: string) {
  const trimmed = secret.trim()
  if (!trimmed || !selectedUserKey.value) return
  ephemeralKeys.remember(selectedUserKey.value.id, trimmed)
  applyKey(selectedUserKey.value, trimmed)
}

function onSecretSealed() {
  const id = secretRow.value?.id
  if (!id) return
  userKeys.value = userKeys.value.map((k) => (k.id === id ? { ...k, has_sealed_secret: true } : k))
}

function closeSecretDialog() {
  showSecretDialog.value = false
  secretPlaintext.value = ''
  secretRow.value = null
  secretAuthFactor.value = ''
  secretVerifiedPassword.value = ''
  if (hasLiveKey.value && pendingAction.value === 'cc-switch' && activeRequiresModelInCcs.value) {
    pendingAction.value = null
    showCcsImportModal.value = true
    return
  }
  pendingAction.value = null
}

function onImportCcsFromDialog() {
  showRevealDialog.value = false
  showSecretDialog.value = false
  showCcsImportModal.value = true
}

function openCcsImportModal() {
  if (!hasLiveKey.value) {
    startCreateOrUnlock('cc-switch')
    return
  }
  showCcsImportModal.value = true
}

// Sync route query (?tool=magpie|cc-switch, ?variant=claude-desktop) & tab defaults
watch(
  [() => route.path, () => route.query.tool, () => route.query.variant, activeAgentId],
  () => {
    fallbackNotice.value = null
    clearFallbackWatch()

    const qTool = typeof route.query.tool === 'string' ? route.query.tool.trim().toLowerCase() : ''
    if (qTool === 'magpie' || qTool === 'cc-switch') {
      activeTool.value = qTool
    }

    const qVariant = typeof route.query.variant === 'string' ? route.query.variant.trim().toLowerCase() : ''
    if (routeAgentParam.value === 'claude-desktop') {
      activeVariantId.value = 'claude-desktop'
    } else if (activeAgent.value?.variants?.some((v) => v.id === qVariant)) {
      activeVariantId.value = qVariant
    } else if (activeAgent.value?.variants?.length) {
      activeVariantId.value = activeAgent.value.variants[0].id
    } else {
      activeVariantId.value = ''
    }

    activeInstallTabId.value = activeInstallTabs.value[0]?.id ?? ''
    activeManualTabId.value = activeManualTabs.value[0]?.id ?? ''
  },
  { immediate: true },
)

watch(activeVariantId, () => {
  activeInstallTabId.value = activeInstallTabs.value[0]?.id ?? ''
  activeManualTabId.value = activeManualTabs.value[0]?.id ?? ''
})

onMounted(() => {
  void loadUserKeys()
})

onBeforeUnmount(() => {
  clearFallbackWatch()
  if (copiedTimer) clearTimeout(copiedTimer)
})
</script>
