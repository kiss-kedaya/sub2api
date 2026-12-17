<template>
  <AppLayout>
    <section class="tickets-page" :class="{ 'tickets-detail-open': selectedID }">
      <header class="tickets-heading">
        <div class="tickets-heading-title">
          <span class="tickets-heading-icon"><Icon :name="admin ? 'inbox' : 'chat'" size="lg" /></span>
          <div class="min-w-0"><h1>{{ t(admin ? 'tickets.adminTitle' : 'tickets.title') }}</h1><p class="tabular-nums">{{ t('tickets.count', { count: stats.total }) }}<span v-if="stats.unread" class="tickets-unread-summary">{{ t('tickets.unread') }} {{ stats.unread }}</span></p></div>
        </div>
        <div class="tickets-heading-actions">
          <span v-if="syncFailed" class="tickets-sync tickets-sync-error" role="status"><span></span>{{ t('tickets.syncFailed') }}</span>
          <button class="ticket-icon-button" type="button" :disabled="refreshing" :title="t('tickets.refresh')" :aria-label="t('tickets.refresh')" @click="refresh(true)"><Icon name="refresh" size="sm" :class="{ 'animate-spin motion-reduce:animate-none': refreshing }" /></button>
          <button v-if="!admin" class="ticket-button ticket-button-primary" type="button" data-testid="tickets-new-button" :disabled="!canCreateTicket || loading" @click="openNewTicket"><Icon name="plus" size="sm" />{{ t('tickets.newTicket') }}</button>
          <button v-if="admin" class="ticket-button ticket-button-primary" type="button" @click="openProactive"><Icon name="plus" size="sm" />{{ t('tickets.proactiveNew') }}</button>
        </div>
      </header>

      <div v-if="admin" class="tickets-scope-bar" data-testid="tickets-scope-bar">
        <div
          role="tablist"
          :aria-label="t('tickets.adminTitle')"
          class="inline-flex w-fit items-center gap-1 rounded-xl bg-elevated/80 p-1 ring-1 ring-inset ring-default"
        >
          <button
            type="button"
            role="tab"
            :aria-selected="activeScope === 'main'"
            data-testid="tickets-scope-main"
            class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-3 py-1.5 text-sm font-medium transition-colors"
            :class="activeScope === 'main'
              ? 'bg-default text-highlighted shadow-xs ring-1 ring-inset ring-default/70'
              : 'text-muted hover:text-highlighted'"
            @click="setAdminScope('main')"
          >
            <Icon name="home" size="xs" :class="activeScope === 'main' ? 'text-primary' : 'text-muted'" />
            <span>{{ t('admin.tickets.scopeTabs.main') }}</span>
          </button>
          <button
            type="button"
            role="tab"
            :aria-selected="activeScope === 'subsite'"
            data-testid="tickets-scope-subsite"
            class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-3 py-1.5 text-sm font-medium transition-colors"
            :class="activeScope === 'subsite'
              ? 'bg-default text-highlighted shadow-xs ring-1 ring-inset ring-default/70'
              : 'text-muted hover:text-highlighted'"
            @click="setAdminScope('subsite')"
          >
            <Icon name="globe" size="xs" :class="activeScope === 'subsite' ? 'text-amber-500' : 'text-muted'" />
            <span>{{ t('admin.tickets.scopeTabs.subsite') }}</span>
          </button>
        </div>
        <div class="tickets-scope-hint">
          <Icon
            :name="activeScope === 'main' ? 'shield' : 'exclamationTriangle'"
            size="xs"
            :class="activeScope === 'main' ? 'text-emerald-500' : 'text-amber-500'"
          />
          <span>{{ activeScope === 'main' ? t('admin.tickets.scopeHintMain') : t('admin.tickets.scopeHintSubsite') }}</span>
        </div>
      </div>

      <div v-if="!admin && isBalanceInsufficient" class="tickets-quota tickets-quota-balance" data-testid="tickets-balance-notice" role="status">
        <div class="tickets-quota-balance-body">
          <Icon name="wallet" size="sm" />
          <span class="tickets-quota-balance-text">
            {{ balanceInsufficientMessage }}
            <span v-if="currentBalanceNotice" class="tickets-quota-balance-meta"> · {{ currentBalanceNotice }}</span>
          </span>
        </div>
        <router-link v-if="rechargeRoute" :to="rechargeRoute" class="ticket-text-button tickets-quota-action" data-testid="tickets-recharge-link">
          {{ t('tickets.goRecharge') }}<Icon name="arrowRight" size="xs" />
        </router-link>
      </div>
      <div v-else-if="!admin && hasDailyTicketLimit" class="tickets-quota" :class="{ 'tickets-quota-used': isDailyLimitReached }" data-testid="tickets-daily-quota">
        <Icon :name="isDailyLimitReached ? 'clock' : 'infoCircle'" size="sm" />
        <span>{{ dailyQuotaMessage }}</span>
        <time v-if="isDailyLimitReached && stats.next_create_at">{{ t('tickets.nextCreate', { time: quotaTime(stats.next_create_at) }) }}</time>
      </div>

      <nav class="tickets-status-tabs" :aria-label="t('tickets.status')">
        <button v-for="status in statusTabs" :key="status || 'all'" type="button" :aria-pressed="filters.status === status" :class="{ active: filters.status === status }" @click="filters.status = status">
          {{ t(statusTabLabel(status)) }}<span :class="{ 'tab-badge-unread': status === 'unread' && stats.unread > 0 }">{{ statusTabCount(status) }}</span>
        </button>
      </nav>

      <div class="tickets-workspace">
        <aside class="tickets-inbox" :aria-label="t(admin ? 'tickets.adminTitle' : 'tickets.title')">
          <div class="tickets-list-tools">
            <label class="tickets-search"><Icon name="search" size="sm" /><input v-model="filters.search" type="search" maxlength="160" :aria-label="t('tickets.search')" :placeholder="t(admin ? 'tickets.adminSearch' : 'tickets.search')" /></label>
            <div class="tickets-list-filters">
              <Select v-model="filters.category" :options="categoryOptions" :aria-label="t('tickets.category')" size="sm" class="min-w-28 max-sm:[&_button]:min-h-[42px]" />
              <Select
                v-if="admin && activeScope === 'subsite'"
                v-model="subsiteFilterValue"
                :options="subsiteFilterOptions"
                searchable
                :search-placeholder="t('admin.tickets.searchSubsitePlaceholder')"
                :aria-label="t('admin.tickets.subsiteOwnerLabel')"
                size="sm"
                class="min-w-36 flex-1 max-sm:[&_button]:min-h-[42px]"
                data-testid="tickets-subsite-filter"
              />
            </div>
          </div>

          <div class="tickets-list" :aria-busy="loading">
            <div v-if="showListSkeleton" class="tickets-list-skeleton" role="status" :aria-label="t('tickets.loading')"><div v-for="i in 4" :key="i"><span></span><span></span><span></span></div></div>
            <div v-else-if="loading && !items.length && !hasLoadedTicketsOnce" class="min-h-40" />
            <div v-else-if="listError" class="tickets-empty" role="alert"><Icon name="exclamationCircle" size="lg" /><p>{{ listError }}</p><button type="button" class="ticket-text-button" @click="refresh(true)">{{ t('tickets.retry') }}</button></div>
            <div v-else-if="!items.length" class="tickets-empty"><Icon name="inbox" size="xl" /><p>{{ t(emptyMessageKey) }}</p><button v-if="hasFilters" type="button" class="ticket-text-button" @click="resetFilters">{{ t('tickets.resetFilters') }}</button><button v-else-if="!admin && canCreateTicket" type="button" class="ticket-text-button" @click="openNewTicket">{{ t('tickets.newTicket') }}</button><router-link v-else-if="!admin && isBalanceInsufficient && rechargeRoute" :to="rechargeRoute" class="ticket-text-button">{{ t('tickets.goRecharge') }}</router-link></div>
            <template v-else>
              <button v-for="item in items" :key="item.id" type="button" class="ticket-list-item" :class="{ selected: selectedID === item.id, unread: item.unread_count > 0 }" :aria-current="selectedID === item.id ? 'true' : undefined" @click="select(item.id)">
                <span class="ticket-item-top">
                  <span class="ticket-item-id-group">
                    <span class="ticket-number">#{{ item.id }}</span>
                    <span
                      v-if="admin && item.subsite_id && item.subsite_id > 0"
                      class="ticket-subsite-pill"
                      data-testid="ticket-list-subsite-badge"
                      :title="formatTicketSubsiteLabel(item)"
                    >
                      <span>{{ t('admin.tickets.subsiteBadgePrefix') }} · {{ formatTicketSubsiteShort(item) }}</span>
                    </span>
                  </span>
                  <time :datetime="item.last_message_at" :title="formatDate(item.last_message_at)">{{ shortDate(item.last_message_at) }}</time>
                </span>
                <span class="ticket-item-subject"><strong>{{ item.subject }}</strong><span v-if="item.unread_count" class="ticket-unread" :aria-label="t('tickets.unread')">{{ item.unread_count > 99 ? '99+' : item.unread_count }}</span></span>
                <span class="ticket-item-preview">{{ formatMessagePreview(item.last_message_preview) }}</span>
                <span class="ticket-item-bottom"><TicketStatusBadge :status="item.status" /><span class="ticket-item-category">{{ admin ? item.user_name || item.user_email : t(`tickets.categories.${item.category}`) }}</span></span>
              </button>
            </template>
          </div>

          <footer class="tickets-pagination">
            <span>{{ t('tickets.page', { page: filters.page, pages }) }}</span>
            <div><button type="button" class="ticket-icon-button" :disabled="filters.page <= 1 || loading" :title="t('tickets.previous')" :aria-label="t('tickets.previous')" @click="changePage(filters.page - 1)"><Icon name="chevronLeft" size="sm" /></button><button type="button" class="ticket-icon-button" :disabled="filters.page >= pages || loading" :title="t('tickets.next')" :aria-label="t('tickets.next')" @click="changePage(filters.page + 1)"><Icon name="chevronRight" size="sm" /></button></div>
          </footer>
        </aside>

        <section class="tickets-detail" :aria-label="t('tickets.selectDetail')" :aria-busy="detailLoading">
          <div v-if="!selectedID" class="tickets-welcome"><Icon name="chat" size="xl" /><h2>{{ t('tickets.selectTicket') }}</h2></div>
          <div v-else-if="showDetailLoading" class="tickets-empty" role="status"><Icon name="refresh" size="lg" class="animate-spin motion-reduce:animate-none" /><p>{{ t('tickets.loading') }}</p></div>
          <div v-else-if="detailLoading && !detail" class="min-h-40" />
          <div v-else-if="!detail" class="tickets-empty" role="alert"><Icon name="exclamationCircle" size="lg" /><p>{{ detailError || t('tickets.loadFailed') }}</p><button type="button" class="ticket-text-button" @click="refresh(true)">{{ t('tickets.retry') }}</button><button type="button" class="ticket-text-button" @click="back">{{ t('tickets.back') }}</button></div>
          <template v-else>
            <header class="ticket-detail-header">
              <div class="ticket-detail-title-row">
                <button type="button" class="ticket-icon-button tickets-mobile-back" :title="t('tickets.back')" :aria-label="t('tickets.back')" @click="back"><Icon name="arrowLeft" size="sm" /></button>
                <div class="ticket-detail-title">
                  <div>
                    <span class="ticket-number">#{{ detail.ticket.id }}</span>
                    <TicketStatusBadge :status="detail.ticket.status" />
                    <span
                      v-if="isSubsiteTicket"
                      class="ticket-subsite-pill ticket-subsite-pill-detail"
                      data-testid="ticket-detail-subsite-badge"
                      :title="currentTicketSubsiteLabel"
                    >
                      <Icon name="globe" size="xs" />
                      <span>{{ t('admin.tickets.subsiteBadgePrefix') }} · {{ currentTicketSubsiteLabel }}</span>
                    </span>
                  </div>
                  <h2>{{ detail.ticket.subject }}</h2>
                </div>
                <button v-if="detail.ticket.status !== 'closed'" type="button" class="ticket-icon-button" :disabled="mutating" :title="t('tickets.close')" :aria-label="t('tickets.close')" @click="closeDialogOpen = true"><Icon name="xCircle" size="md" /></button>
              </div>
              <div class="ticket-detail-meta"><span>{{ t(`tickets.categories.${detail.ticket.category}`) }}</span><time :datetime="detail.ticket.created_at">{{ formatDate(detail.ticket.created_at) }}</time></div>
              <template v-if="admin && detail.requester">
              <button
                type="button"
                class="ticket-requester-summary-toggle"
                :aria-expanded="requesterExpanded"
                data-testid="ticket-requester-toggle"
                @click="requesterExpanded = !requesterExpanded"
              >
                <span class="ticket-requester-summary-main">
                  <strong>{{ detail.requester.username || detail.ticket.user_name || '#' + detail.requester.id }}</strong>
                  <span class="ticket-requester-id ticket-requester-summary-extra">#{{ detail.requester.id }}</span>
                  <span class="ticket-requester-summary-sep" aria-hidden="true">·</span>
                  <span class="ticket-user-balance">{{ formatCurrency(detail.requester.balance) }}</span>
                  <template v-if="detail.requester.usage_stats_available">
                    <span class="ticket-requester-summary-sep ticket-requester-summary-extra" aria-hidden="true">·</span>
                    <span class="ticket-requester-summary-extra">{{ t('tickets.todayCost') }} <strong class="ticket-user-balance">{{ formatCurrency(detail.requester.today_cost ?? 0) }}</strong></span>
                  </template>
                  <template v-if="detail.requester.recharge_stats_available">
                    <span class="ticket-requester-summary-sep ticket-requester-summary-extra" aria-hidden="true">·</span>
                    <span class="ticket-requester-summary-extra">{{ t('tickets.recharged14d') }} <strong class="ticket-user-balance">{{ formatCurrency(detail.requester.recharged_14d ?? 0) }}</strong></span>
                  </template>
                  <span class="ticket-requester-summary-sep" aria-hidden="true">·</span>
                  <span>{{ detail.requester.status === 'active' ? t('tickets.active') : detail.requester.status === 'disabled' ? t('tickets.disabled') : detail.requester.status }}</span>
                </span>
                <span class="ticket-requester-summary-action">
                  <span>{{ t(requesterExpanded ? 'tickets.hideDetails' : 'tickets.requesterDetails') }}</span>
                  <Icon :name="requesterExpanded ? 'chevronUp' : 'chevronDown'" size="xs" />
                </span>
              </button>
              <div class="ticket-requester-panel" :class="{ 'is-expanded': requesterExpanded }">
              <dl class="ticket-requester-stats">
                <div><dt>{{ t('tickets.todayTokens') }}</dt><dd :title="detail.requester.usage_stats_available ? undefined : t('tickets.statsUnavailable')">{{ detail.requester.usage_stats_available ? formatTokensK(detail.requester.today_tokens ?? 0) : '—' }}</dd></div>
                <div><dt>{{ t('tickets.todayCost') }}</dt><dd class="ticket-user-balance" :title="detail.requester.usage_stats_available ? undefined : t('tickets.statsUnavailable')">{{ detail.requester.usage_stats_available ? formatCurrency(detail.requester.today_cost ?? 0) : '—' }}</dd></div>
                <div><dt :title="t('tickets.rechargeStatsHint')">{{ t('tickets.recharged14d') }}</dt><dd class="ticket-user-balance" :title="detail.requester.recharge_stats_available ? undefined : t('tickets.statsUnavailable')">{{ detail.requester.recharge_stats_available ? formatCurrency(detail.requester.recharged_14d ?? 0) : '—' }}</dd></div>
              </dl>
              <dl class="ticket-requester-info">
                <div><dt>{{ t('tickets.requester') }}</dt><dd>{{ detail.requester.username || detail.ticket.user_name || '#' + detail.requester.id }}<span class="ticket-requester-id">#{{ detail.requester.id }}</span></dd></div>
                <div><dt>{{ t('tickets.balance') }}</dt><dd class="ticket-user-balance">{{ formatCurrency(detail.requester.balance) }}</dd></div>
                <div><dt>{{ t('tickets.contact') }}</dt><dd>{{ detail.ticket.contact || t('tickets.noContact') }}</dd></div>
                <div><dt>{{ t('tickets.accountStatus') }}</dt><dd>{{ detail.requester.status === 'active' ? t('tickets.active') : detail.requester.status === 'disabled' ? t('tickets.disabled') : detail.requester.status }}</dd></div>
                <div class="ticket-requester-email"><dt>{{ t('common.email') }}</dt><dd>{{ detail.requester.email }}</dd></div>
                <div class="ticket-requester-registered"><dt>{{ t('tickets.registered') }}</dt><dd>{{ shortDate(detail.requester.created_at) }}</dd></div>
                <div v-if="isSubsiteTicket" class="ticket-requester-subsite"><dt>{{ t('admin.tickets.subsiteOwnerLabel') }}</dt><dd>{{ currentTicketSubsiteLabel }}</dd></div>
              </dl>
              </div>
              </template>
              <div v-else-if="!admin && detail.ticket.contact" class="ticket-user-contact"><Icon name="userCircle" size="sm" /><span>{{ t('tickets.contact') }}: {{ detail.ticket.contact }}</span></div>
            </header>

            <div v-if="isSubsiteTicket" class="ticket-subsite-banner" data-testid="ticket-subsite-warning" role="alert">
              <Icon name="exclamationTriangle" size="sm" />
              <div class="ticket-subsite-banner-body">
                <strong>{{ t('admin.tickets.subsiteBannerTitle', { name: currentTicketSubsiteLabel }) }}</strong>
                <p>{{ t('admin.tickets.subsiteBannerDesc') }}</p>
              </div>
            </div>
            <div v-if="detailError" class="ticket-inline-error" role="alert">{{ detailError }}<button type="button" class="ticket-text-button" @click="refresh(true)">{{ t('tickets.retry') }}</button></div>
            <TicketTimeline ref="timeline" :messages="detail.messages" :admin="admin" :has-more="detail.has_more" :loading-older="loadingOlder" @older="loadOlder" @bottom="onBottom" />
            <div v-if="!atBottom && hasNewMessages" class="ticket-new-message-bar"><button type="button" class="ticket-button" @click="jumpToLatest"><Icon name="arrowDown" size="sm" />{{ t('tickets.newMessages') }}</button></div>

            <footer v-if="detail.ticket.status === 'closed'" class="ticket-closed-bar"><span><Icon name="lock" size="sm" />{{ t('tickets.closed') }}</span><button type="button" class="ticket-button" :disabled="mutating" @click="reopenTicket"><Icon name="refresh" size="sm" />{{ t('tickets.reopen') }}</button></footer>
            <footer v-else-if="isSubsiteReplyLocked" class="ticket-subsite-lock-bar" data-testid="ticket-subsite-reply-lock">
              <div class="ticket-subsite-lock-copy">
                <Icon name="lock" size="sm" />
                <div class="min-w-0">
                  <strong>{{ t('admin.tickets.subsiteReplyLockedTitle') }}</strong>
                  <p>{{ t('admin.tickets.subsiteReplyLockedDesc') }}</p>
                </div>
              </div>
              <button
                type="button"
                class="ticket-button ticket-subsite-unlock-button"
                data-testid="ticket-subsite-unlock-btn"
                @click="unlockSubsiteReply"
              >
                <Icon name="exclamationTriangle" size="sm" />
                <span>{{ t('admin.tickets.subsiteReplyUnlock') }}</span>
              </button>
            </footer>
            <form
              v-else
              class="ticket-composer"
              :class="{ 'drag-over': composerDrop.dragging.value, 'ticket-composer-subsite': isSubsiteTicket }"
              @submit.prevent="sendReply"
              @keydown="handleComposeKey"
              @dragenter="composerDrop.onDragEnter"
              @dragover="composerDrop.onDragOver"
              @dragleave="composerDrop.onDragLeave"
              @drop="composerDrop.onDrop"
            >
              <div v-if="isSubsiteTicket" class="ticket-subsite-unlocked-bar" data-testid="ticket-subsite-unlocked-bar">
                <span class="ticket-subsite-unlocked-text">
                  <Icon name="exclamationTriangle" size="xs" />
                  <span>{{ t('admin.tickets.subsiteReplyUnlockedNotice', { name: currentTicketSubsiteLabel }) }}</span>
                </span>
                <button
                  type="button"
                  class="ticket-text-button ticket-subsite-relock-button"
                  data-testid="ticket-subsite-relock-btn"
                  @click="lockSubsiteReply"
                >
                  {{ t('admin.tickets.subsiteReplyRelock') }}
                </button>
              </div>
              <div v-if="composerDrop.dragging.value" class="ticket-composer-drop-hint">{{ t('tickets.imageDropHint') }}</div>
              <TicketImagePicker
                ref="replyImagePicker"
                :items="draftAttachments"
                :disabled="mutating"
                :show-trigger="false"
                @select="addDraftImages"
                @remove="removeDraftImage"
              />
              <label class="sr-only" for="ticket-reply">{{ t('tickets.reply') }}</label>
              <textarea id="ticket-reply" ref="replyInput" v-model="draft" maxlength="10000" :disabled="mutating" :placeholder="t('tickets.replyPlaceholder')" rows="2" @paste="composerDrop.onPaste"></textarea>
              <div class="ticket-composer-actions">
                <div class="ticket-composer-tools">
                  <button
                    type="button"
                    class="ticket-icon-button ticket-attach-button"
                    :disabled="mutating || draftAttachments.length >= TICKET_IMAGE_MAX_COUNT"
                    :title="t('tickets.imageHint')"
                    :aria-label="t('tickets.addImage')"
                    @click="replyImagePicker?.openPicker()"
                  >
                    <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.5" aria-hidden="true">
                      <path stroke-linecap="round" stroke-linejoin="round" d="M2.25 15.75l5.159-5.159a2.25 2.25 0 013.182 0l5.159 5.159m-1.5-1.5l1.409-1.409a2.25 2.25 0 013.182 0l2.909 2.909M3.75 19.5h16.5A2.25 2.25 0 0022.5 17.25V6.75A2.25 2.25 0 0020.25 4.5H3.75A2.25 2.25 0 001.5 6.75v10.5A2.25 2.25 0 003.75 19.5zm10.5-11.25h.008v.008h-.008V8.25zm.375 0a.375.375 0 11-.75 0 .375.375 0 01.75 0z" />
                    </svg>
                  </button>
                  <span class="ticket-character-count" aria-live="off">{{ draft.length ? draft.length + ' / 10000' : '' }}</span>
                </div>
                <button type="submit" class="ticket-button ticket-button-primary" :disabled="!canSend"><Icon :name="mutating || uploadingImages ? 'refresh' : 'arrowUp'" size="sm" :class="{ 'animate-spin motion-reduce:animate-none': mutating || uploadingImages }" />{{ t('tickets.send') }}</button>
              </div>
            </form>
          </template>
        </section>
      </div>
    </section>

    <BaseDialog :show="newTicketOpen" :title="t('tickets.newTicket')" width="normal" :close-on-escape="!mutating" :show-close-button="!mutating" @close="closeNewTicket">
      <form
        id="new-ticket-form"
        class="ticket-create-form"
        :class="{ 'drag-over': newTicketUpload.dragging.value }"
        @submit.prevent="submitTicket"
        @dragenter="newTicketUpload.onDragEnter"
        @dragover="newTicketUpload.onDragOver"
        @dragleave="newTicketUpload.onDragLeave"
        @drop="newTicketUpload.onDrop"
      >
        <div v-if="newTicketUpload.dragging.value" class="ticket-composer-drop-hint">{{ t('tickets.imageDropHint') }}</div>
        <div
          v-if="!admin"
          class="relative flex flex-col gap-2 overflow-hidden rounded-xl border px-3.5 py-2.5 text-xs sm:flex-row sm:items-center sm:justify-between"
          :class="
            vendorActiveIncidents.length > 0
              ? vendorWorstSeverity === 'outage'
                ? 'border-rose-500/30 bg-default text-highlighted dark:border-rose-400/25'
                : 'border-amber-500/30 bg-default text-highlighted dark:border-amber-400/25'
              : 'border-default bg-muted/45 text-muted'
          "
          data-testid="tickets-vendor-status-hint"
          role="status"
        >
          <span
            v-if="vendorActiveIncidents.length > 0"
            class="pointer-events-none absolute inset-y-0 left-0 w-[3px]"
            :class="vendorWorstSeverity === 'outage' ? 'bg-rose-500' : 'bg-amber-500'"
            aria-hidden="true"
          />
          <div class="flex min-w-0 flex-1 items-start gap-2 sm:items-center">
            <span
              v-if="vendorActiveIncidents.length > 0"
              class="relative mt-1 flex size-2 shrink-0 sm:mt-0"
              aria-hidden="true"
            >
              <span
                class="absolute inline-flex size-full animate-ping rounded-full opacity-60 motion-reduce:animate-none"
                :class="vendorWorstSeverity === 'outage' ? 'bg-rose-500' : 'bg-amber-500'"
              />
              <span
                class="relative inline-flex size-2 rounded-full"
                :class="vendorWorstSeverity === 'outage' ? 'bg-rose-500' : 'bg-amber-500'"
              />
            </span>
            <Icon v-else name="infoCircle" size="sm" class="mt-0.5 shrink-0 sm:mt-0" />
            <span class="min-w-0 leading-relaxed break-words">
              {{
                vendorActiveIncidents.length > 0
                  ? t('tickets.vendorStatusIncidentHint', { vendors: vendorIncidentNamesText })
                  : t('tickets.vendorStatusHint')
              }}
            </span>
          </div>
          <button
            type="button"
            class="inline-flex min-h-8 w-full shrink-0 items-center justify-center gap-1 rounded-lg border border-default bg-muted/50 px-2.5 py-1 text-xs font-medium text-primary transition-colors hover:border-primary/40 hover:bg-primary/10 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary sm:min-h-7 sm:w-auto"
            data-testid="tickets-open-vendor-status"
            @click="openVendorStatusDrawer"
          >
            <span>{{ t('tickets.vendorStatusAction') }}</span>
            <Icon name="arrowRight" size="xs" />
          </button>
        </div>
        <div v-if="isBalanceInsufficient" class="ticket-create-note ticket-create-note-warning" data-testid="tickets-modal-balance-notice" role="status">
          <div class="tickets-quota-balance-body">
            <Icon name="wallet" size="sm" />
            <span class="tickets-quota-balance-text">
              {{ balanceInsufficientMessage }}
              <span v-if="currentBalanceNotice" class="tickets-quota-balance-meta"> · {{ currentBalanceNotice }}</span>
            </span>
          </div>
          <router-link v-if="rechargeRoute" :to="rechargeRoute" class="ticket-text-button tickets-quota-action" @click="closeNewTicket">
            {{ t('tickets.goRecharge') }}<Icon name="arrowRight" size="xs" />
          </router-link>
        </div>
        <div v-else-if="hasDailyTicketLimit && isDailyLimitReached" class="ticket-create-note tickets-quota-used"><Icon name="clock" size="sm" />{{ dailyQuotaMessage }}</div>
        <div v-else-if="hasDailyTicketLimit" class="ticket-create-note"><Icon name="clock" size="sm" />{{ dailyQuotaMessage }}</div>
        <label for="ticket-subject">{{ t('tickets.subject') }}<input id="ticket-subject" v-model="newTicket.subject" class="input" maxlength="160" required :placeholder="t('tickets.subjectPlaceholder')" :disabled="mutating" /></label>
        <label for="ticket-category">{{ t('tickets.category') }}<Select id="ticket-category" v-model="newTicket.category" :options="newTicketCategoryOptions" :disabled="mutating" /></label>
        <label for="ticket-contact">{{ t('tickets.contact') }}<input id="ticket-contact" v-model="newTicket.contact" class="input" maxlength="200" :placeholder="t('tickets.contactPlaceholder')" :disabled="mutating" autocomplete="off" /></label>
        <label for="ticket-content">{{ t('tickets.content') }}<textarea id="ticket-content" v-model="newTicket.content" class="input" rows="6" maxlength="10000" :required="newTicketUpload.images.length === 0" :placeholder="t('tickets.contentPlaceholder')" :disabled="mutating" @paste="newTicketUpload.onPaste"></textarea></label>
        <div class="ticket-modal-attachments">
          <span class="ticket-modal-attachments-label">{{ t('tickets.imagesLabel', { max: TICKET_IMAGE_MAX_COUNT }) }}</span>
          <TicketImagePicker :items="newTicketUpload.images" :disabled="mutating" :upload-disabled="!canCreateTicket" @select="newTicketUpload.uploadFiles" @remove="newTicketUpload.removeImage" />
        </div>
        <span class="ticket-character-count">{{ newTicket.content.length }} / 10000</span>
      </form>
      <template #footer><button class="btn btn-secondary" type="button" :disabled="mutating" @click="closeNewTicket">{{ t('tickets.cancel') }}</button><button class="btn btn-primary" type="submit" form="new-ticket-form" :disabled="mutating || !canSubmitNewTicket || !canCreateTicket"><Icon :name="mutating ? 'refresh' : 'plus'" size="sm" :class="{ 'animate-spin motion-reduce:animate-none': mutating }" />{{ t('tickets.create') }}</button></template>
    </BaseDialog>
    <BaseDialog :show="proactiveOpen" :title="t('tickets.proactiveTitle')" width="normal" :close-on-escape="!proactiveSending" :show-close-button="!proactiveSending" @close="closeProactive">
      <form
        id="proactive-ticket-form"
        class="ticket-create-form"
        :class="{ 'drag-over': proactiveUpload.dragging.value }"
        @submit.prevent="submitProactiveTicket"
        @dragenter="proactiveUpload.onDragEnter"
        @dragover="proactiveUpload.onDragOver"
        @dragleave="proactiveUpload.onDragLeave"
        @drop="proactiveUpload.onDrop"
      >
        <div v-if="proactiveUpload.dragging.value" class="ticket-composer-drop-hint">{{ t('tickets.imageDropHint') }}</div>
        <div class="ticket-create-note"><Icon name="infoCircle" size="sm" />{{ t('tickets.proactiveHint') }}</div>
        <label for="proactive-user">{{ t('tickets.proactiveUser') }}<input id="proactive-user" v-model="proactiveUserSearch" class="input" maxlength="120" :placeholder="t('tickets.proactiveUserPlaceholder')" :disabled="proactiveSending" autocomplete="off" @input="onProactiveSearchInput" /></label>
        <div v-if="proactiveSearching" class="px-3 py-2 text-sm text-muted">{{ t('tickets.proactiveSearching') }}</div>
        <div v-else-if="proactiveUsers.length" class="max-h-56 overflow-y-auto overscroll-contain rounded-lg border border-default bg-default divide-y divide-default shadow-(--app-shadow-popover)">
          <button v-for="candidate in proactiveUsers" :key="candidate.id" type="button" class="flex min-h-11 w-full items-center justify-between gap-3 px-3 py-2 text-left text-sm transition-colors hover:bg-elevated active:bg-elevated focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-primary" @click="pickProactiveUser(candidate)">
            <span class="min-w-0 flex-1"><strong class="block truncate text-highlighted">{{ candidate.username || '#' + candidate.id }}</strong><span class="block truncate text-xs text-muted">{{ candidate.email }}</span></span>
            <span class="flex shrink-0 items-center gap-1.5">
              <span v-if="candidate.subsite_id && candidate.subsite_id > 0" class="ticket-subsite-pill">{{ t('admin.tickets.proactiveSubsiteBadge', { id: candidate.subsite_id }) }}</span>
              <span class="text-xs tabular-nums text-dimmed">#{{ candidate.id }}</span>
            </span>
          </button>
        </div>
        <p v-else-if="proactiveSearched && proactiveUserSearch.trim()" class="px-3 text-sm text-muted">{{ t('tickets.proactiveNoUsers') }}</p>
        <p v-if="proactiveUser" class="text-sm text-success">{{ t('tickets.proactiveSelected', { user: proactiveUser.username || '#' + proactiveUser.id, email: proactiveUser.email }) }}</p>
        <div
          v-if="proactiveUser && proactiveUser.subsite_id && proactiveUser.subsite_id > 0"
          class="ticket-create-note ticket-create-note-warning"
          data-testid="proactive-subsite-warning"
          role="alert"
        >
          <Icon name="exclamationTriangle" size="sm" />
          <span>{{ t('admin.tickets.proactiveSubsiteWarning', { id: proactiveUser.subsite_id }) }}</span>
        </div>
        <label for="proactive-subject">{{ t('tickets.proactiveSubject') }}<input id="proactive-subject" v-model="proactiveSubject" class="input" maxlength="160" :placeholder="t('tickets.proactiveSubjectPlaceholder')" :disabled="proactiveSending" /></label>
        <label for="proactive-content">{{ t('tickets.proactiveContent') }}<textarea id="proactive-content" v-model="proactiveContent" class="input" rows="6" maxlength="10000" :required="proactiveUpload.images.length === 0" :placeholder="t('tickets.proactiveContentPlaceholder')" :disabled="proactiveSending" @paste="proactiveUpload.onPaste"></textarea></label>
        <div class="ticket-modal-attachments">
          <span class="ticket-modal-attachments-label">{{ t('tickets.imagesLabel', { max: TICKET_IMAGE_MAX_COUNT }) }}</span>
          <TicketImagePicker :items="proactiveUpload.images" :disabled="proactiveSending" @select="proactiveUpload.uploadFiles" @remove="proactiveUpload.removeImage" />
        </div>
        <span class="ticket-character-count">{{ proactiveContent.length }} / 10000</span>
      </form>
      <template #footer><button class="btn btn-secondary" type="button" :disabled="proactiveSending" @click="closeProactive">{{ t('tickets.cancel') }}</button><button class="btn btn-primary" type="submit" form="proactive-ticket-form" :disabled="proactiveSending || !canSubmitProactive"><Icon :name="proactiveSending ? 'refresh' : 'arrowUp'" size="sm" :class="{ 'animate-spin motion-reduce:animate-none': proactiveSending }" />{{ t('tickets.proactiveSend') }}</button></template>
    </BaseDialog>
    <ConfirmDialog :show="closeDialogOpen" :title="t('tickets.closeTitle')" :message="t('tickets.closeMessage')" :confirm-text="t('tickets.close')" @cancel="closeDialogOpen = false" @confirm="closeTicket" />
    <VendorStatusDrawer v-if="!admin && vendorStatusDrawerMounted" :open="vendorStatusDrawerOpen" @close="vendorStatusDrawerOpen = false" />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, toRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import Select from '@/components/common/Select.vue'
import TicketImagePicker from '@/components/tickets/TicketImagePicker.vue'
import TicketStatusBadge from '@/components/tickets/TicketStatusBadge.vue'
import TicketTimeline from '@/components/tickets/TicketTimeline.vue'
import VendorStatusDrawer from '@/components/user/monitor/VendorStatusDrawer.vue'
import { useVendorStatus } from '@/composables/useVendorStatus'
import { TICKET_IMAGE_MAX_COUNT } from '@/components/tickets/ticketImages'
import { useTicketImageDropZone, useTicketImageUpload } from '@/composables/useTicketImageUpload'
import { useTicketWorkspace } from '@/composables/useTicketWorkspace'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import {
  getViewCache,
  invalidateViewCache,
  isViewCacheGenerationCurrent,
  setViewCache,
} from '@/utils/viewCache'
import { newClientID, ticketsAPI, ticketCategories, type AdminTicketScope, type CreateTicket, type Ticket, type TicketStats } from '@/api/tickets'
import type { AdminSubsiteItem } from '@/api/admin/subsites'
import { usersAPI } from '@/api/admin/users'
import type { AdminUser } from '@/types'
import {
  TICKET_MIN_BALANCE_REQUIRED,
  extractApiErrorCode,
  extractI18nErrorMessage,
  formatTicketBalanceAmount
} from '@/utils/apiError'
import { FeatureFlags, isFeatureFlagEnabled } from '@/utils/featureFlags'
import { formatCurrency, formatTokensK } from '@/utils/format'
import { isComposerSendKey } from '@/utils/ticketComposer'
import { stripTicketMarkdownPreview } from '@/utils/ticketMarkdown'
import '@/styles/tickets.css'

const props = defineProps<{ admin: boolean }>()
const { t, locale } = useI18n()
const app = useAppStore()
function tryUseAuthStore() {
  try {
    return useAuthStore()
  } catch {
    return null
  }
}
const auth = tryUseAuthStore()
const { filters, items, total, pages, stats, detail, selectedID, loading, detailLoading, loadingOlder, refreshing, mutating,
  listError, lastLoadedListMeta, detailError, syncFailed, revision, draft, draftAttachments, uploadingImages, canSend,
  refresh, older, markRead, addDraftImages, removeDraftImage, send, update, create, resetFilters, select, back, changePage,
  syncBalanceGateFromError } = useTicketWorkspace(toRef(props, 'admin'))

const USER_TICKETS_CACHE_KEY = 'user:tickets:init'
interface CachedTicketsInit {
  items: Ticket[]
  total: number
  page_size: number
  stats: TicketStats
}
const cachedUserTickets = !props.admin ? getViewCache<CachedTicketsInit>(USER_TICKETS_CACHE_KEY) : undefined
if (cachedUserTickets) {
  items.value = cachedUserTickets.items
  total.value = cachedUserTickets.total
  if (cachedUserTickets.page_size > 0) filters.page_size = cachedUserTickets.page_size
  stats.value = cachedUserTickets.stats
  loading.value = false
}
const hasLoadedTicketsOnce = ref(Boolean(cachedUserTickets))
const showListSkeleton = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => items.value.length > 0 || hasLoadedTicketsOnce.value,
})
const showDetailLoading = useDelayedLoading(detailLoading, {
  delayMs: 180,
  hasData: () => detail.value !== null && detail.value.ticket.id === selectedID.value,
})

watch(lastLoadedListMeta, (meta) => {
  if (!meta || listError.value || !isViewCacheGenerationCurrent(meta.cacheGen)) return
  hasLoadedTicketsOnce.value = true
  if (
    !meta.admin &&
    meta.page === 1 &&
    !meta.search &&
    !meta.status &&
    !meta.category &&
    !meta.priority
  ) {
    setViewCache(
      USER_TICKETS_CACHE_KEY,
      {
        items: items.value,
        total: total.value,
        page_size: meta.page_size,
        stats: stats.value,
      },
      { generation: meta.cacheGen },
    )
  }
}, { flush: 'sync' })

const minCreateBalance = computed(() => {
  const raw = stats.value.min_create_balance
  return typeof raw === 'number' && Number.isFinite(raw) && raw > 0 ? raw : 0
})
const effectiveUserBalance = computed<number | null>(() => {
  if (typeof stats.value.current_balance === 'number' && Number.isFinite(stats.value.current_balance)) {
    return stats.value.current_balance
  }
  const storeBalance = auth?.user?.balance
  return typeof storeBalance === 'number' && Number.isFinite(storeBalance) ? storeBalance : null
})
const isBalanceInsufficient = computed(() => {
  if (props.admin) return false
  if (typeof stats.value.balance_insufficient === 'boolean') {
    return stats.value.balance_insufficient
  }
  if (auth?.isAdmin) return false
  if (minCreateBalance.value > 0 && effectiveUserBalance.value !== null) {
    return effectiveUserBalance.value < minCreateBalance.value
  }
  return false
})
const effectiveDailyLimit = computed(() => {
  const raw = stats.value.daily_limit
  if (typeof raw === 'number' && Number.isFinite(raw)) {
    return raw <= 0 ? 0 : Math.trunc(raw)
  }
  return 1
})
const hasDailyTicketLimit = computed(() => effectiveDailyLimit.value > 0)
const todayCreatedCount = computed(() => {
  const raw = stats.value.today_created
  return typeof raw === 'number' && Number.isFinite(raw) && raw > 0 ? Math.trunc(raw) : 0
})
const isDailyLimitReached = computed(() => {
  if (props.admin || !hasDailyTicketLimit.value) return false
  if (stats.value.next_create_at) return true
  return stats.value.can_create === false && !isBalanceInsufficient.value
})
const dailyQuotaMessage = computed(() => {
  const limit = effectiveDailyLimit.value
  const used = todayCreatedCount.value
  if (isDailyLimitReached.value) {
    return limit > 1
      ? t('tickets.dailyUsedMultiple', { limit, used: Math.max(used, limit) })
      : t('tickets.dailyUsed')
  }
  if (limit > 1) {
    return used > 0
      ? t('tickets.dailyLimitProgress', { used, limit })
      : t('tickets.dailyLimitMultiple', { limit })
  }
  return t('tickets.dailyLimit')
})
const canCreateTicket = computed(() => {
  if (props.admin) return true
  return stats.value.can_create !== false && !isBalanceInsufficient.value
})
const minCreateBalanceDisplay = computed(() =>
  minCreateBalance.value > 0 ? formatTicketBalanceAmount(minCreateBalance.value) : ''
)
const currentBalanceNotice = computed(() => {
  if (effectiveUserBalance.value === null) return ''
  const formatted = formatTicketBalanceAmount(effectiveUserBalance.value)
  if (!formatted) return ''
  if (formatted.startsWith('-')) {
    return t('tickets.balanceInsufficientCurrentNegative', { current: formatted.slice(1) })
  }
  return t('tickets.balanceInsufficientCurrent', { current: formatted })
})
const balanceInsufficientMessage = computed(() =>
  minCreateBalanceDisplay.value
    ? t('tickets.balanceInsufficient', { amount: minCreateBalanceDisplay.value })
    : t('tickets.errors.TICKET_MIN_BALANCE_REQUIRED_FALLBACK')
)
const rechargeRoute = computed(() => {
  if (props.admin) return ''
  if (!auth?.isSimpleMode && isFeatureFlagEnabled(FeatureFlags.payment)) return '/purchase'
  if (isFeatureFlagEnabled(FeatureFlags.crypto)) return '/deposit'
  return ''
})
const statusTabs = ['', 'unread', 'active', 'closed'] as const
const activeScope = computed<'main' | 'subsite'>(() => (filters.scope === 'subsite' ? 'subsite' : 'main'))
const adminSubsites = ref<AdminSubsiteItem[]>([])
const adminSubsitesLoaded = ref(false)
const subsiteFilterValue = computed<string>({
  get: () => (filters.subsite_id && filters.subsite_id > 0 ? String(filters.subsite_id) : ''),
  set: (value: string) => {
    const parsed = Number(value)
    filters.subsite_id = Number.isInteger(parsed) && parsed > 0 ? parsed : undefined
  },
})
const subsiteFilterOptions = computed(() => [
  { value: '', label: t('admin.tickets.allSubsites') },
  ...adminSubsites.value.map((sub) => {
    const primaryDomain =
      sub.domains?.find((d) => d.status === 'active' && d.is_primary)?.domain ||
      sub.domains?.find((d) => d.status === 'active')?.domain ||
      sub.domains?.[0]?.domain ||
      ''
    const displayName = sub.site_name?.trim() || primaryDomain || `#${sub.id}`
    return {
      value: String(sub.id),
      label: primaryDomain && sub.site_name?.trim() ? `#${sub.id} ${displayName} · ${primaryDomain}` : `#${sub.id} ${displayName}`,
    }
  }),
])
async function ensureAdminSubsitesLoaded() {
  if (!props.admin || adminSubsitesLoaded.value) return
  try {
    const { listSubsites } = await import('@/api/admin/subsites')
    const collected: AdminSubsiteItem[] = []
    const pageSize = 100
    for (let page = 1; page <= 5; page += 1) {
      const res = await listSubsites({ page, page_size: pageSize })
      const pageItems = res.items || []
      collected.push(...pageItems)
      if (pageItems.length < pageSize || (res.pages && page >= res.pages)) break
    }
    adminSubsites.value = collected
    adminSubsitesLoaded.value = true
  } catch (error) {
    console.error('Failed to load subsites for ticket scope filter:', error)
  }
}
function formatTicketSubsiteLabel(ticket: Pick<Ticket, 'subsite_id' | 'subsite_name' | 'subsite_domain'>): string {
  const sid = Number(ticket.subsite_id || 0)
  if (sid <= 0) return ''
  const name = (ticket.subsite_name || '').trim()
  const domain = (ticket.subsite_domain || '').trim()
  if (name && domain) return `#${sid} ${name} (${domain})`
  if (name) return `#${sid} ${name}`
  if (domain) return `#${sid} ${domain}`
  return `#${sid}`
}
function formatTicketSubsiteShort(ticket: Pick<Ticket, 'subsite_id' | 'subsite_name' | 'subsite_domain'>): string {
  const sid = Number(ticket.subsite_id || 0)
  if (sid <= 0) return ''
  const name = (ticket.subsite_name || '').trim()
  const domain = (ticket.subsite_domain || '').trim()
  if (name) return `#${sid} ${name}`
  if (domain) return `#${sid} ${domain}`
  return `#${sid}`
}
const isSubsiteTicket = computed(() => props.admin && Number(detail.value?.ticket.subsite_id || 0) > 0)
const currentTicketSubsiteLabel = computed(() => (detail.value ? formatTicketSubsiteLabel(detail.value.ticket) : ''))
const subsiteReplyUnlocked = ref(false)
const isSubsiteReplyLocked = computed(() => isSubsiteTicket.value && !subsiteReplyUnlocked.value)
function unlockSubsiteReply() {
  subsiteReplyUnlocked.value = true
  void nextTick(() => replyInput.value?.focus())
}
function lockSubsiteReply() {
  subsiteReplyUnlocked.value = false
}
function setAdminScope(scope: AdminTicketScope) {
  if (!props.admin) return
  const normalized: 'main' | 'subsite' = scope === 'subsite' ? 'subsite' : 'main'
  if (activeScope.value === normalized) return
  subsiteReplyUnlocked.value = false
  filters.scope = normalized
  if (normalized === 'main') {
    filters.subsite_id = undefined
  } else {
    void ensureAdminSubsitesLoaded()
  }
  const currentIsSubsite = Number(detail.value?.ticket.subsite_id || 0) > 0
  if (selectedID.value && ((normalized === 'main' && currentIsSubsite) || (normalized === 'subsite' && !currentIsSubsite))) {
    void back()
  }
}
const hasFilters = computed(() => !!(filters.search || filters.status || filters.category || (props.admin && activeScope.value === 'subsite' && filters.subsite_id)))
const emptyMessageKey = computed(() => {
  if (filters.status === 'unread' && !filters.search && !filters.category) return 'tickets.emptyUnread'
  if (hasFilters.value) return 'tickets.emptyFiltered'
  if (props.admin && activeScope.value === 'subsite') return 'admin.tickets.emptySubsite'
  return 'tickets.empty'
})
function statusTabLabel(status: typeof statusTabs[number]) {
  if (status === 'unread') return 'tickets.unreadTab'
  if (status === 'active') return 'tickets.notClosed'
  return status ? `tickets.statuses.${status}` : 'tickets.all'
}
function statusTabCount(status: typeof statusTabs[number]) {
  if (status === 'active') return Math.max(0, stats.value.total - stats.value.closed)
  if (status === 'unread') return stats.value.unread
  return status ? stats.value[status] : stats.value.total
}
const categoryOptions = computed(() => [
  { value: '', label: t('tickets.allCategories') },
  ...ticketCategories.map((category) => ({ value: category, label: t(`tickets.categories.${category}`) }))
])
const newTicketCategoryOptions = computed(() =>
  ticketCategories.map((category) => ({ value: category, label: t(`tickets.categories.${category}`) }))
)
const newTicketOpen = ref(false)
const vendorStatusDrawerMounted = ref(false)
const vendorStatusDrawerOpen = ref(false)
function openVendorStatusDrawer() {
  vendorStatusDrawerMounted.value = true
  vendorStatusDrawerOpen.value = true
}
const {
  activeIncidents: vendorActiveIncidents,
  worstIncidentSeverity: vendorWorstSeverity,
  load: loadVendorStatus,
} = useVendorStatus()
const vendorIncidentNamesText = computed(() => {
  const isZh = (locale.value || 'zh').toLowerCase().startsWith('zh')
  return vendorActiveIncidents.value
    .map((item) => (isZh ? item.name_zh : item.name_en))
    .join(isZh ? '、' : ', ')
})
const ticketAPI = computed(() => ticketsAPI(props.admin))
const proactiveOpen = ref(false)
const proactiveUserSearch = ref('')
const proactiveUsers = ref<AdminUser[]>([])
const proactiveSearched = ref(false)
const proactiveSearching = ref(false)
const proactiveUser = ref<AdminUser | null>(null)
const proactiveSubject = ref('')
const proactiveContent = ref('')
const proactiveSending = ref(false)
let proactiveSearchTimer: number | undefined
const closeDialogOpen = ref(false)
const requesterExpanded = ref(false)
const formatMessagePreview = (preview: string) => stripTicketMarkdownPreview(preview)
const replyInput = ref<HTMLTextAreaElement | null>(null)
const replyImagePicker = ref<InstanceType<typeof TicketImagePicker> | null>(null)
const timeline = ref<InstanceType<typeof TicketTimeline> | null>(null)
const atBottom = ref(true)
const hasNewMessages = ref(false)
const newTicket = reactive<CreateTicket>({ subject: '', content: '', contact: '', category: 'api', priority: 'normal', client_id: newClientID() })
let lastTicketID = 0
let lastMessageID = 0
let createFingerprint = ''

const composerDrop = useTicketImageDropZone({
  isDisabled: () => mutating.value || isSubsiteReplyLocked.value,
  onFiles: (files) => addDraftImages(files),
})

const modalUploadAdapterBase = {
  upload: (file: File, signal: AbortSignal) => ticketAPI.value.uploadAttachment(file, signal),
  deletePending: (id: number) => ticketAPI.value.deletePendingAttachment?.(id) ?? Promise.resolve(),
  t: (key: string, params?: Record<string, unknown>) => (params ? t(key, params) : t(key)),
  onError: (message: string) => app.showError(message),
  formatError: (error: unknown, fallback: string) => extractI18nErrorMessage(error, t, 'tickets.errors', fallback),
  onUploadError: (error: unknown, pending: { error?: string }, batchState: { notified: boolean }) => {
    const isMinBalanceErr = !props.admin && extractApiErrorCode(error) === TICKET_MIN_BALANCE_REQUIRED
    if (isMinBalanceErr) {
      if (!batchState.notified) {
        batchState.notified = true
        syncBalanceGateFromError(error)
        if (pending.error) app.showError(pending.error)
      }
      return true
    }
    return false
  },
}

const newTicketUpload = useTicketImageUpload({
  ...modalUploadAdapterBase,
  isDisabled: () => mutating.value || !canCreateTicket.value,
  beforeUpload: () => {
    if (!canCreateTicket.value) {
      if (isBalanceInsufficient.value) app.showError(balanceInsufficientMessage.value)
      return false
    }
    return true
  },
})

const proactiveUpload = useTicketImageUpload({
  ...modalUploadAdapterBase,
  isDisabled: () => proactiveSending.value,
})

const canSubmitNewTicket = computed(() =>
  !newTicketUpload.hasUploading.value &&
  !newTicketUpload.hasErrored.value &&
  Boolean(newTicket.subject.trim()) &&
  (Boolean(newTicket.content.trim()) || newTicketUpload.readyIds.value.length > 0)
)
const canSubmitProactive = computed(() =>
  !proactiveUpload.hasUploading.value &&
  !proactiveUpload.hasErrored.value &&
  Boolean(proactiveUser.value) &&
  (Boolean(proactiveContent.value.trim()) || proactiveUpload.readyIds.value.length > 0)
)

const dateLocale = computed(() => locale.value === 'zh' ? 'zh-CN' : 'en-GB')
const formatDate = (value: string) => {
  const d = new Date(value)
  return Number.isNaN(d.getTime()) ? '—' : new Intl.DateTimeFormat(dateLocale.value, { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }).format(d)
}
const shortDate = (value: string) => {
  const d = new Date(value)
  return Number.isNaN(d.getTime()) ? '—' : new Intl.DateTimeFormat(dateLocale.value, { month: '2-digit', day: '2-digit' }).format(d)
}
const quotaTime = (value: string) => {
  const d = new Date(value)
  return Number.isNaN(d.getTime()) ? '—' : new Intl.DateTimeFormat(dateLocale.value, { timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }).format(d)
}

watch(revision, async () => {
  if (!detail.value) return
  const id = detail.value.ticket.id
  const messageID = detail.value.messages.at(-1)?.id || 0
  const initial = lastTicketID !== id
  const shouldScroll = initial || atBottom.value
  if (!initial && messageID > lastMessageID && !atBottom.value) hasNewMessages.value = true
  lastTicketID = id
  lastMessageID = messageID
  await nextTick()
  if (shouldScroll) { await timeline.value?.scrollToBottom(); void markRead() }
})
watch(selectedID, () => {
  closeDialogOpen.value = false
  requesterExpanded.value = false
  subsiteReplyUnlocked.value = false
  atBottom.value = true
  hasNewMessages.value = false
  composerDrop.resetDrag()
})

function onBottom(bottom: boolean) {
  atBottom.value = bottom
  if (bottom) { hasNewMessages.value = false; void markRead() }
}
async function jumpToLatest() { await timeline.value?.scrollToBottom(true); void markRead() }
async function loadOlder() {
  const id = selectedID.value
  const position = timeline.value?.capturePosition()
  await older()
  if (id === selectedID.value && position) await timeline.value?.restorePosition(position)
}
async function sendReply() {
  if (isSubsiteReplyLocked.value) return
  const id = selectedID.value
  if (await send()) {
    if (!props.admin) invalidateViewCache('user:tickets')
    if (id === selectedID.value) { await timeline.value?.scrollToBottom(true); replyInput.value?.focus() }
  }
}
function handleComposeKey(event: KeyboardEvent) {
  if (!isComposerSendKey(event)) return
  event.preventDefault()
  if (isSubsiteReplyLocked.value || !canSend.value) return
  void sendReply()
}
function openNewTicket() {
  if (!canCreateTicket.value || loading.value) return
  newTicketOpen.value = true
  void loadVendorStatus()
}
function closeNewTicket() {
  if (mutating.value) return
  newTicketOpen.value = false
  newTicketUpload.resetDrag()
}
function openProactive() {
  proactiveOpen.value = true
  proactiveUsers.value = []
  proactiveSearched.value = false
}
function closeProactive() {
  if (!proactiveSending.value) {
    proactiveOpen.value = false
    proactiveUpload.resetDrag()
  }
}
function onProactiveSearchInput() {
  proactiveUser.value = null
  window.clearTimeout(proactiveSearchTimer)
  proactiveSearchTimer = window.setTimeout(() => void searchProactiveUsers(), 300)
}
async function searchProactiveUsers() {
  const query = proactiveUserSearch.value.trim()
  proactiveSearched.value = false
  if (!query) {
    proactiveUsers.value = []
    return
  }
  proactiveSearching.value = true
  try {
    const result = await usersAPI.list(1, 10, { search: query })
    proactiveUsers.value = result.items || []
    proactiveSearched.value = true
  } catch {
    proactiveUsers.value = []
  } finally {
    proactiveSearching.value = false
  }
}
function pickProactiveUser(user: AdminUser) {
  proactiveUser.value = user
  proactiveUserSearch.value = `${user.username || '#' + user.id}${user.email ? ' · ' + user.email : ''}`
  proactiveUsers.value = []
  proactiveSearched.value = false
}
async function submitProactiveTicket() {
  if (!proactiveUser.value) {
    app.showError(t('tickets.proactiveSelectUser'))
    return
  }
  if (proactiveUpload.hasUploading.value) {
    app.showError(t('tickets.imageUploadingWait'))
    return
  }
  if (proactiveUpload.hasErrored.value) {
    app.showError(t('tickets.imageRemoveFailedFirst'))
    return
  }
  const attachmentIDs = proactiveUpload.readyIds.value
  if (!proactiveContent.value.trim() && attachmentIDs.length === 0) {
    app.showError(t('tickets.proactiveContentRequired'))
    return
  }
  proactiveSending.value = true
  try {
    const created = await ticketAPI.value.proactiveCreate({
      user_id: proactiveUser.value.id,
      subject: proactiveSubject.value.trim(),
      content: proactiveContent.value.trim(),
      ...(attachmentIDs.length ? { attachment_ids: attachmentIDs } : {})
    })
    proactiveOpen.value = false
    proactiveUser.value = null
    proactiveUserSearch.value = ''
    proactiveUsers.value = []
    proactiveSubject.value = ''
    proactiveContent.value = ''
    proactiveUpload.discardAll(false)
    if (created?.ticket?.subsite_id && created.ticket.subsite_id > 0) {
      filters.scope = 'subsite'
      void ensureAdminSubsitesLoaded()
    } else if (activeScope.value === 'subsite') {
      filters.scope = 'main'
      filters.subsite_id = undefined
    }
    await refresh(true)
    if (created?.ticket?.id) select(created.ticket.id)
    app.showSuccess(t('tickets.proactiveCreated'))
  } catch (error) {
    app.showError(extractI18nErrorMessage(error, t, 'tickets.errors', t('tickets.failed')))
  } finally {
    proactiveSending.value = false
  }
}
async function closeTicket() {
  closeDialogOpen.value = false
  if (await update({ status: 'closed' }) && !props.admin) {
    invalidateViewCache('user:tickets')
  }
}
async function reopenTicket() {
  if (await update({ status: 'open' }) && !props.admin) {
    invalidateViewCache('user:tickets')
  }
}
async function submitTicket() {
  if (!canCreateTicket.value) {
    if (isBalanceInsufficient.value) {
      app.showError(balanceInsufficientMessage.value)
    }
    return
  }
  if (newTicketUpload.hasUploading.value) {
    app.showError(t('tickets.imageUploadingWait'))
    return
  }
  if (newTicketUpload.hasErrored.value) {
    app.showError(t('tickets.imageRemoveFailedFirst'))
    return
  }
  const attachmentIDs = newTicketUpload.readyIds.value
  if (!newTicket.subject.trim() || (!newTicket.content.trim() && attachmentIDs.length === 0)) {
    app.showError(t('tickets.required'))
    return
  }
  const fingerprint = JSON.stringify([newTicket.subject, newTicket.content, newTicket.contact, newTicket.category, newTicket.priority, attachmentIDs])
  if (fingerprint !== createFingerprint) { newTicket.client_id = newClientID(); createFingerprint = fingerprint }
  const payload: CreateTicket = {
    ...newTicket,
    subject: newTicket.subject.trim(),
    content: newTicket.content.trim(),
    contact: newTicket.contact.trim(),
    ...(attachmentIDs.length ? { attachment_ids: attachmentIDs } : {})
  }
  if (await create(payload)) {
    invalidateViewCache('user:tickets')
    newTicketOpen.value = false
    Object.assign(newTicket, { subject: '', content: '', contact: '', category: 'api', priority: 'normal', client_id: newClientID() })
    newTicketUpload.discardAll(false)
    createFingerprint = ''
  }
}
onBeforeUnmount(() => {
  window.clearTimeout(proactiveSearchTimer)
})
</script>

<style scoped>
@media (pointer: coarse), (max-width: 767px) {
  .tickets-search input,
  .ticket-composer textarea {
    font-size: 16px;
  }
}
</style>
