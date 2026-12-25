export default {
  subsites: {
    title: 'Subsites',
    description: 'Approve subsites, configure CNAME target, domains, floor rates, and ledgers',
    tabs: {
      subsites: 'Subsites & Domains',
      applications: 'Applications',
      withdrawals: 'Withdrawals',
      groups: 'Groups',
      selfOperated: 'Self-Operated',
      ledger: 'Ledger',
      audit: 'Audit Logs'
    },
    selfApplyConfig: {
      title: 'Self-Service & New Subsite Defaults',
      description: 'Configure main-site self-application toggle, instant auto-approval, onboarding thresholds, minimum withdrawal amount, and default rebate mode and freeze days for newly created subsites.',
      enabledLabel: 'Allow Self-Application',
      autoApproveLabel: 'Auto-Approve on Submit',
      autoApproveOnBadge: 'Auto-Approve · Instant',
      autoApproveOffBadge: 'Manual Review',
      minTotalRechargedLabel: 'Free Threshold (Cumulative Recharge $)',
      balanceFeeLabel: 'Fallback Balance Fee ($)',
      minWithdrawalAmountLabel: 'Min Withdrawal Amount ($)',
      withdrawalAutoApproveLabel: 'Auto-Approve Subsite Withdrawals',
      withdrawalAutoApproveHint: 'Disabled by default. When enabled, new subsite commission withdrawals skip manual first-gate review and enter "Approved · Pending Payout" directly (frozen funds stay intact; no automatic payout is sent). Finance must still transfer manually and click Confirm Paid, with live debt checks enforced before payout.',
      defaultRebateModeLabel: 'Default Rebate Mode',
      defaultFreezeDaysLabel: 'Default Freeze Days',
      newSubsiteDefaultsHint: 'Default rebate mode and freeze days only apply to subsites created after saving (manual creation, manual approval, and auto-approval). Existing subsites are unaffected and can still be adjusted individually.',
      save: 'Save Rules',
      saveSuccess: 'Subsite defaults and application rules updated',
      validationError: 'Threshold and balance fee must be numbers between 0 and 1,000,000,000',
      minWithdrawalValidationError: 'Minimum withdrawal amount must be a number between 1 and 100,000',
      defaultRebateModeValidationError: 'Select a valid default rebate mode',
      defaultFreezeDaysValidationError: 'Default freeze days must be an integer between 0 and 365'
    },
    cnameConfig: {
      title: 'CNAME Target',
      unconfigured: 'Unconfigured',
      placeholder: 'e.g. edge.example.com (empty clears DB override)',
      unsetWarning: 'CNAME target is unset. Subsite owners cannot complete CNAME setup until configured.',
      envFallbackHint: 'Env default: {target}',
      save: 'Save',
      saveSuccess: 'CNAME target updated',
      invalidTarget: 'Enter a valid domain (no IP, scheme, or path)',
      loadError: 'Failed to load CNAME configuration. Please retry.',
      edgeSecretReady: 'Edge Secret Ready',
      edgeSecretUnconfigured: 'Edge Secret Unset',
      edgeSecretTooltip: 'Caddy On-Demand TLS edge nodes must share the SUBSITE_EDGE_SECRET env var with the main API to authorize custom domain certificates.',
      guideToggle: 'Setup Guide',
      guideHide: 'Hide Guide',
      guideTitle: '3-Step Subsite CNAME Setup',
      guideStep1: '1. Prepare the subsite edge node: run Caddy with On-Demand TLS on a dedicated public IP and set matching SUBSITE_EDGE_SECRET on both API and edge.',
      guideStep2: '2. Point DNS for your target host (e.g. edge.example.com): add an A record to that edge IP with proxy disabled (Cloudflare DNS Only / grey cloud).',
      guideStep3: '3. Enter the bare hostname here (no scheme or path) and save — it will immediately populate every subsite owner’s domain wizard.',
      clearConfirmTitle: 'Clear CNAME Target?',
      clearConfirmMessage: 'Database target "{target}" is currently active. Clearing it without an env fallback prevents subsite owners from completing CNAME setup. Continue?'
    },
    wildcardConfig: {
      title: 'Isolated Neutral Wildcard Base Domains',
      description: 'Allow subsite owners to claim an instant <prefix>.<base_domain> subdomain with zero DNS setup, while keeping full support for binding custom CNAME domains later.',
      securityWarningTitle: 'Never use the main-site domain or any subdomain sharing its root',
      securityWarningDesc: 'Domains sharing the main-site/API eTLD+1 are rejected to prevent cookie leakage; use an isolated neutral domain with *.base-domain pointed to the edge node.',
      configuredBadge: '{count} Active',
      unconfiguredBadge: 'Disabled',
      baseDomainsLabel: 'Neutral Wildcard Base Domains (comma or newline separated, no *.)',
      baseDomainsPlaceholder: 'e.g. sites.neutral-example.net',
      baseDomainsHint: 'Saving an empty list disables new wildcard subdomain claims.',
      maxPerSubsiteLabel: 'Max Wildcard Subdomains per Subsite',
      save: 'Save Wildcard Config',
      saveSuccess: 'Wildcard base domain configuration updated',
      invalidDomain: 'Invalid base domain "{domain}" (no IP, scheme, *. wildcard, or path)',
      invalidMaxPerSubsite: 'Per-subsite quota must be an integer between 1 and 10',
      reservedPrefixesTitle: 'Reserved Prefixes per Base Domain (subsite claims only)',
      reservedPrefixesHint: 'One prefix per line, exact match, case-insensitive (e.g. reserving "shop" blocks shop.<base> while allowing shop01.<base>). Does not restrict admin usage or auto-disable existing claimed domains.',
      reservedPrefixesPlaceholder: 'One prefix per line, e.g.\nshop\npay\nstatus',
      invalidReservedPrefix: 'Invalid reserved prefix "{prefix}" for "{domain}" (use 1-63 letters, digits, or hyphens with no leading/trailing hyphen)',
      conflictsTitle: 'Existing subsite domains conflict with reserved prefixes (not auto-disabled)',
      conflictsDesc: 'Review and handle these existing domains manually. The platform will not automatically disable them.',
      conflictSubsiteLabel: 'Subsite #{id}',
      conflictPrimaryBadge: 'Primary',
      conflictManageDomains: 'Manage Domains'
    },
    kpi: {
      totalSubsites: 'Total',
      activeSubsites: 'Active (Page)',
      pendingSubsites: 'Pending (Page)',
      activeDomains: 'Active Domains (Page)',
      awaitingDomains: 'Awaiting Activation',
    },
    actions: {
      create: 'Create Subsite',
      approve: 'Approve',
      policy: 'Edit',
      migrateUsers: 'Migrate Invitees',
      domains: 'Domains',
      security: 'Security',
      suspend: 'Suspend',
      resume: 'Resume',
      close: 'Close',
      activateDomain: 'Activate',
      quickActivate: 'Activate',
      disableDomain: 'Disable',
      deleteDomain: 'Delete'
    },
    filters: {
      searchPlaceholder: 'Search site, email, domain, or ID...',
      statusAll: 'All Statuses',
      awaitingDomainsOnly: 'Awaiting Activation ({count})',
      subsiteIdPlaceholder: 'Subsite ID',
      ledgerStatusAll: 'All Statuses',
      auditActionPlaceholder: 'Filter action...'
    },
    columns: {
      subsite: 'Subsite',
      owner: 'Owner',
      status: 'Status',
      domains: 'Domains',
      policy: 'Policy',
      wallet: 'Wallet',
      users: 'Users',
      actions: 'Actions'
    },
    createDialog: {
      title: 'Create Subsite',
      ownerUserIdLabel: 'Subsite Owner',
      ownerUserIdPlaceholder: 'Search by email or username (or enter user ID)',
      ownerNoMatch: 'No matching active users found',
      clearOwner: 'Clear selected user',
      ownerSelectedHint: 'Selected: {email} (#{id})',
      siteNameLabel: 'Site Name',
      siteNamePlaceholder: 'e.g. Partner AI',
      initialDomainLabel: 'Initial Domain (optional)',
      initialDomainPlaceholder: 'e.g. sub.partner.example.com',
      rebateModeLabel: 'Rebate Mode',
      maxMarkupLabel: 'Max Markup Ratio',
      freezeDaysLabel: 'Freeze Days',
      submit: 'Create',
      success: 'Subsite created',
      validationError: 'Select a valid owner user and enter site name and policy values'
    },
    policyDialog: {
      title: 'Edit Subsite: {name}',
      siteNameLabel: 'Site Name',
      siteNamePlaceholder: 'e.g. Partner AI',
      rebateModeLabel: 'Rebate Mode',
      mainSiteAffPolicyLabel: 'Main-Site Affiliate Sign-Up Policy',
      mainSiteAffPolicyHint: 'When set to Auto-Bind, new users signing up via the owner’s main-site affiliate link automatically join this subsite. Historical main-site users are unaffected.',
      mainSiteAffPolicies: {
        keep_main_site: 'Keep on Main Site (Default)',
        auto_bind_subsite: 'Auto-Bind to Subsite'
      },
      autoBindBadge: 'Auto-Bind Aff',
      allowOnlineClawbackLabel: 'Allow Reclaiming Customer Online Top-Up Balance',
      allowOnlineClawbackHint: 'Disabled by default (super-admin only). When enabled, the subsite owner may reclaim uninvoiced, confirmed self-paid online orders and confirmed USDT deposits on this subsite (offsetting owner debt first) under 2FA. Reclaimed amounts automatically reduce original order refund caps and proportionally reverse linked invite rebates; bonuses, coupons, pre-migration balances, main-site top-ups, and invoiced orders remain excluded.',
      allowOnlineClawbackBadge: 'Online Clawback',
      maxMarkupLabel: 'Max Markup Ratio',
      freezeDaysLabel: 'Freeze Days',
      save: 'Save',
      success: 'Subsite updated',
      validationError: 'Site name is required, and freeze days must be 0–365'
    },
    domainsDialog: {
      wildcardBadge: 'Wildcard Subdomain',
      title: 'Domains: {name}',
      empty: 'No custom domains submitted.',
      verifyToken: 'Legacy TXT Token',
      certErrorLabel: 'HTTPS / Certificate Error',
      awaitingHighlight: 'DNS verified · ready to activate',
      txtRequiredHint: 'DNS verification required first',
      activateSuccess: 'Domain activated',
      disableSuccess: 'Domain disabled',
      deleteConfirm: 'Delete {domain}?',
      deleteSuccess: 'Domain deleted'
    },
    suspendDialog: {
      title: 'Suspend: {name}',
      hint: 'Suspends subsite access and write actions.',
      reasonLabel: 'Reason (required)',
      reasonPlaceholder: 'Enter reason',
      confirm: 'Suspend',
      success: 'Subsite suspended'
    },
    resumeDialog: {
      title: 'Resume: {name}',
      reasonLabel: 'Note (optional)',
      confirm: 'Resume',
      success: 'Subsite resumed'
    },
    closeDialog: {
      title: 'Close Subsite: {name}',
      hint: 'Permanent action. Choose how downstream users are handled.',
      migrationLabel: 'User Policy',
      migrationPolicies: {
        fallback_main_standard: 'Keep balances & switch to main-site pricing',
        keep_disabled: 'Freeze downstream accounts'
      },
      reasonLabel: 'Reason (required)',
      confirm: 'Close Permanently',
      success: 'Subsite closed'
    },
    approveSuccess: 'Subsite approved',
    ownerUserFallback: 'User #{id}',
    policyDaysFormat: '{days}d',
    empty: 'No subsites yet.',
    groups: {
      description: 'Manage distributable groups and wholesale floor multipliers (supports discounted or marked-up floors). Newly opened groups stay hidden on subsites by default until each owner configures pricing and publishes them.',
      empty: 'No groups available.',
      filters: {
        all: 'All',
        distributable: 'Distributable',
        closed: 'Not Distributable',
        searchPlaceholder: 'Search group name or ID...',
        platformAll: 'All Platforms',
        reset: 'Reset',
        emptyFiltered: 'No groups match the current filters',
        filteredScopeHint: 'Applies only to {filtered} / {total} filtered groups'
      },
      columns: {
        group: 'Group',
        platform: 'Platform',
        baseRate: 'Base Rate',
        distributable: 'Distributable',
        floorRate: 'Floor Override',
        effectiveFloor: 'Effective Floor',
        actions: 'Actions'
      },
      floorPlaceholder: 'Inherit base rate',
      discountOffBadge: '-{pct}% off',
      save: 'Save',
      saveSuccess: 'Group updated',
      invalidFloor: 'Floor multiplier must be > 0',
      quickSetup: {
        title: 'Quick Bulk Setup',
        distributionLabel: 'Distribution',
        distributionKeep: 'Keep current',
        distributionEnableAll: 'Enable all',
        distributionDisableAll: 'Disable all',
        floorStrategyLabel: 'Floor Strategy',
        floorKeep: 'Keep current',
        floorInherit: 'Inherit base rate',
        floorDiscountRatio: 'Discount multiplier of base rate (×)',
        floorDiscountPercent: 'Discount off base rate (-%)',
        floorPercent: 'Markup base rate (%)',
        floorFixedDelta: 'Add to base rate (+x)',
        floorUniform: 'Uniform floor rate (x)',
        discountRatioPlaceholder: 'e.g. 0.8',
        discountPercentPlaceholder: 'e.g. 20',
        percentPlaceholder: 'e.g. 10',
        deltaPlaceholder: 'e.g. 0.05',
        uniformPlaceholder: 'e.g. 0.5',
        applyButton: 'Apply to All ({count})',
        applyFilteredButton: 'Apply to Filtered ({count})',
        saveDirtyButton: 'Save Modified ({count})',
        nothingToApply: 'Select at least one change to apply',
        invalidDiscountRatio: 'Discount multiplier must be > 0 and < 1 (e.g. 0.8 for 20% off)',
        invalidDiscountPercent: 'Discount percent must be > 0 and < 100',
        invalidPercent: 'Markup percent must be >= 0',
        invalidDelta: 'Rate delta must be >= 0',
        invalidUniform: 'Uniform floor rate must be > 0',
        batchSuccess: 'Updated {count} groups',
        confirmTitle: 'Confirm Bulk Group Update',
        confirmMessage: 'Update {count} groups ({summary}). Continue?',
        saveDirtyConfirmTitle: 'Confirm Saving Modified Groups',
        saveDirtyConfirmMessage: 'Save changes for {count} modified distributable groups?'
      }
    },
    ledger: {
      empty: 'No ledger entries yet.',
      columns: {
        time: 'Time',
        subsite: 'Subsite',
        sourceType: 'Source',
        ref: 'Ref',
        user: 'User',
        billed: 'Billed',
        platformCost: 'Floor',
        spread: 'Spread',
        status: 'Status',
        thawAt: 'Thaw Date'
      }
    },
    audit: {
      empty: 'No audit logs yet.',
      columns: {
        time: 'Time',
        subsite: 'Subsite',
        actor: 'Actor',
        action: 'Action',
        target: 'Target',
        ip: 'IP',
        detail: 'Details'
      }
    },
    applications: {
      empty: 'No subsite applications yet.',
      searchPlaceholder: 'Search site name, reason, email, or username...',
      inspectDetail: 'View details',
      refundedBadge: 'Refunded',
      rechargeSnapshot: 'Recharged {recharged} / Threshold {threshold}',
      refundNotice: 'Rejecting or closing will atomically refund the {fee} opening fee to the applicant balance.',
      reviewReasonLabel: 'Review Reason (required)',
      reviewReasonPlaceholder: 'Enter rejection or closure reason (visible to applicant)',
      approveSuccess: 'Application approved and subsite created',
      rejectSuccess: 'Application rejected',
      closeSuccess: 'Application closed',
      columns: {
        applicant: 'Applicant',
        siteName: 'Site Name',
        reason: 'Reason',
        qualification: 'Qualification & Fee',
        status: 'Status',
        createdAt: 'Submitted'
      },
      actions: {
        approve: 'Approve',
        reject: 'Reject',
        close: 'Close'
      },
      detailDialog: {
        title: 'Application: {name}',
        reviewNote: 'Review Note'
      },
      approveDialog: {
        title: 'Approve Application: {name}',
        noteLabel: 'Review Note (optional)',
        notePlaceholder: 'Optional note',
        confirm: 'Approve & Create Subsite'
      },
      rejectDialog: {
        title: 'Reject Application: {name}',
        confirm: 'Confirm Reject'
      },
      closeDialog: {
        title: 'Close Application: {name}',
        confirm: 'Confirm Close'
      }
    },
    securityDialog: {
      title: 'Security Isolation: {name}',
      redactedNotice: 'Secrets and passwords are encrypted at rest and never displayed. Only status flags and public fields are shown.',
      adminDisabledFlag: 'Admin Disabled',
      enabledFlag: 'Enabled',
      lastResetReason: 'Last Admin Reason: {reason}',
      captchaSection: 'Captcha Configuration',
      oauthSection: 'OAuth Providers (6)',
      smtpSection: 'Custom SMTP Configuration',
      smtpUseTls: 'TLS / STARTTLS',
      actionSection: 'Force Reset / Disable Security Config',
      scopeLabel: 'Target Scope',
      scopes: {
        all: 'All Security Configs (Captcha + OAuth + SMTP)',
        captcha: 'Captcha Only',
        oauth: 'OAuth Providers Only',
        smtp: 'Custom SMTP Only'
      },
      modeLabel: 'Action Mode',
      modes: {
        reset: 'Reset to Defaults & Wipe Secrets',
        disable: 'Force Disable & Lock Owner'
      },
      reasonLabel: 'Reason (required)',
      reasonPlaceholder: 'Enter audit reason for resetting or disabling subsite security config',
      submit: 'Execute Security Action',
      resetSuccess: 'Subsite security configuration reset',
      disableSuccess: 'Subsite security configuration disabled'
    },
    selfOperated: {
      description: 'Inspect and regulate subsite-hosted self-operated groups and upstream accounts across all subsites.',
      subtabs: {
        groups: 'Self-Operated Groups',
        accounts: 'Upstream Accounts'
      },
      filters: {
        subsiteIdPlaceholder: 'Subsite ID',
        searchPlaceholder: 'Search name or ID...',
        allPlatforms: 'All Platforms',
        allTypes: 'All Types',
        allStatuses: 'All Statuses'
      },
      groups: {
        empty: 'No self-operated groups found.',
        columns: {
          subsite: 'Subsite',
          name: 'Group Name',
          platform: 'Platform',
          fundingMode: 'Funding Mode',
          rate: 'Rate',
          accounts: 'Accounts',
          status: 'Status',
          actions: 'Actions'
        },
        fundingModes: {
          bonus_only: 'Bonus Only',
          balance_only: 'Balance Only'
        }
      },
      accounts: {
        empty: 'No self-operated upstream accounts found.',
        columns: {
          subsite: 'Subsite',
          name: 'Account Name',
          platform: 'Platform',
          type: 'Type',
          concurrency: 'Concurrency / Priority',
          schedulable: 'Schedulable',
          status: 'Status',
          actions: 'Actions'
        },
        schedulableOn: 'Schedulable',
        schedulableOff: 'Paused'
      },
      actions: {
        enable: 'Enable',
        disable: 'Disable'
      },
      statusDialog: {
        groupTitle: '{action} Self-Operated Group: {name}',
        accountTitle: '{action} Self-Operated Account: {name}',
        reasonLabel: 'Audit Reason (optional)',
        reasonPlaceholder: 'Optional note recorded in subsite audit logs',
        confirmEnable: 'Confirm Enable',
        confirmDisable: 'Confirm Disable',
        success: 'Self-operated resource status updated'
      }
    },
    withdrawals: {
      empty: 'No withdrawal requests yet.',
      debtBadge: 'Debt {amount}',
      sources: {
        label: 'Withdrawal Source',
        all: 'All',
        subsite: 'Subsite Commission',
        affiliate: 'Main-Site Invite Rebate'
      },
      kpi: {
        pending: 'Pending Review',
        approved: 'Approved · Awaiting Payout',
        obligation: 'Total Pending Obligation',
        paidTotal: 'Total Paid Out',
        pendingCount: '{count} pending',
        approvedCount: '{count} awaiting payout',
        obligationCount: '{count} awaiting manual payout',
        paidHint: 'Cumulative completed payouts'
      },
      filters: {
        statusAll: 'All Statuses',
        methodAll: 'All Payout Methods',
        subsiteIdPlaceholder: 'Subsite ID',
        userIdPlaceholder: 'User ID',
        searchPlaceholder: 'Search request no, subsite, user email, or address...',
        reset: 'Reset Filters',
        emptyFiltered: 'No withdrawal requests match the current filters'
      },
      statuses: {
        pending: 'Pending',
        approved: 'Awaiting Payout',
        paid: 'Paid',
        rejected: 'Rejected',
        cancelled: 'Cancelled'
      },
      methods: {
        usdt: 'USDT On-Chain',
        alipay: 'Alipay QR Code'
      },
      networks: {
        trc20: 'TRC20',
        erc20: 'ERC20',
        bep20: 'BEP20',
        polygon: 'Polygon',
        solana: 'Solana'
      },
      networkFullNames: {
        trc20: 'TRC20 (TRON)',
        erc20: 'ERC20 (Ethereum)',
        bep20: 'BEP20 (BNB Smart Chain)',
        polygon: 'Polygon (PoS)',
        solana: 'Solana (SPL)'
      },
      columns: {
        request: 'Request & Time',
        subsite: 'Subsite & Owner',
        applicant: 'Source & Applicant',
        amount: 'Amount',
        payout: 'Payout Snapshot',
        status: 'Status',
        actions: 'Actions'
      },
      actions: {
        reviewAndPay: 'Review / Pay',
        viewDetails: 'Details',
        scanOrView: 'Scan / View',
        copyRequestNo: 'Copy request number',
        copyAddress: 'Copy Address',
        copyUsdtAmount: 'Copy Amount',
        copyReference: 'Copy Reference',
        copySha256: 'Copy SHA-256',
        copied: 'Copied',
        downloadQr: 'Download Original',
        saveQr: 'Save Image',
        retryQr: 'Retry'
      },
      rate: {
        toolbarLabel: 'Recharge Rate',
        modeC2c: 'OKX+Binance C2C',
        modeCustom: 'Fixed Rate',
        refreshAction: 'Refresh Rate',
        loading: 'Loading live website recharge rate...',
        unavailable: 'Live recharge rate unavailable; click refresh to retry.'
      },
      modal: {
        titleReview: 'Withdrawal Review & Manual Payout',
        titleDetail: 'Withdrawal Request Details',
        amountLabel: 'Payout Amount',
        submittedAt: 'Submitted {time}',
        snapshotTitle: 'Locked Payout Snapshot',
        snapshotImmutableHint: 'Captured on submission; immune to later account edits',
        usdtChainWarningTitle: 'Verify Network Before Sending: {network}',
        usdtChainWarningDesc: 'Always verify the exact chain network before sending funds. Transfers on the wrong network are irreversible.',
        usdtActualPayoutTitle: 'Actual USDT to Send',
        usdtActualPayoutHint: 'Calculated from the live website recharge exchange rate. Click Copy Amount to copy the exact numeric amount for wallet transfer.',
        usdtPaidEstimateTitle: 'Estimated USDT (Current Rate)',
        usdtPaidEstimateHint: 'This withdrawal is already paid. The amount shown is an estimate using the current recharge rate, not the historical payout amount.',
        usdtPayoutFormula: 'Withdraw {amount} ÷ Rate {rate} = {usdt} USDT',
        usdtAddressLabel: 'Destination Wallet Address',
        usdtLabelField: 'Wallet Label',
        alipayRecipientLabel: 'Recipient Name / Note',
        alipayRecipientFallback: 'No recipient name provided',
        alipayShaLabel: 'Original SHA-256 Fingerprint',
        alipayScanHint: 'Scan the QR code above with Alipay to complete the manual transfer, then record the reference number and mark as paid.',
        alipaySaveIosHint: 'On iOS, tap "Save Image" and choose "Save Image" in the share sheet, or long-press the QR code to save it to Photos.',
        alipaySaveIosFallbackHint: 'Direct save to Photos is unavailable in this browser. Long-press the QR image above and choose "Save to Photos".',
        alipayQrAlt: 'Alipay payout QR snapshot',
        alipayQrMissing: 'No Alipay QR image snapshot attached to this request',
        alipayQrLoadError: 'Failed to load QR image. Please retry.',
        ownerNoteLabel: 'Owner Note',
        applicantNoteLabel: 'Applicant Note',
        debtWarningTitle: 'Live debt balance ({amount}) detected — approval and payout confirmation will be blocked',
        debtWarningDescSubsite: 'This subsite wallet or owner balance still carries outstanding debt. Anti-arbitrage rules block both approval and payout confirmation; wait for commissions to offset it or reject and refund to settle debt.',
        debtWarningDescAffiliate: 'This user has negative balance or closed-subsite debt. Both approval and payout confirmation are blocked by anti-arbitrage rules; reject and refund to offset debt first.',
        debtBlockedError: 'Live outstanding debt detected — action blocked. Reject and refund the frozen withdrawal first to automatically offset debt.',
        actionSectionTitle: 'Review & Payout Actions',
        modePayApproved: 'Confirm Manual Payout',
        modeApproveOnly: 'Approve & Lock for Payout',
        modeReject: 'Reject & Refund Commission',
        modeRejectAffiliate: 'Reject & Refund Rebate',
        modeRejectApproved: 'Confirm Unpaid & Refund',
        modeRejectApprovedAffiliate: 'Confirm Unpaid & Refund Rebate',
        claimedByOtherNotice: 'This withdrawal is locked by administrator {admin}. Only the claimant can confirm payout or release it as unpaid.',
        modePayApprovedDesc: 'This request is locked to you (owner cancellation disabled). After sending funds externally, record the reference/TxHash and mark as paid.',
        modePayApprovedDescAffiliate: 'This request is locked to you (user cancellation disabled). After sending funds externally, record the reference/TxHash and mark as paid.',
        modePayAutoApprovedDesc: 'This request was auto-approved by the system and is awaiting manual payout (owner cancellation disabled). Verify zero debt, send funds externally, then record the reference/TxHash and confirm payout (recording you as the handler).',
        modePayAutoApprovedDescAffiliate: 'This request was auto-approved by the system and is awaiting manual payout (user cancellation disabled). Verify zero debt, send funds externally, then record the reference/TxHash and confirm payout (recording you as the handler).',
        modeApproveOnlyDesc: 'Approve and exclusively claim this request first so the owner cannot cancel or trigger a concurrent refund while you transfer funds manually.',
        modeApproveOnlyDescAffiliate: 'Approve and exclusively claim this affiliate withdrawal first so the user cannot cancel while you execute manual payout.',
        rejectWarning: 'Rejecting immediately refunds the frozen withdrawal amount back to the subsite available commission (offsetting any debt balance first).',
        rejectWarningAffiliate: 'Rejecting refunds the frozen amount back to the user’s available rebate balance (auto-offsetting any negative balance or routing to their unified subsite wallet if applicable).',
        payoutReferenceLabel: 'Payout Reference / On-Chain TxHash (Recommended)',
        payoutReferencePlaceholder: 'e.g. On-chain TxHash or Alipay transfer reference for owner reconciliation',
        adminNoteLabel: 'Internal Admin Note (Optional)',
        adminNotePlaceholder: 'Internal note visible only to administrators',
        rejectReasonLabel: 'Rejection Reason (Required, Visible to Owner)',
        rejectReasonPlaceholder: 'Explain why this withdrawal is rejected (e.g. unreadable QR image or address mismatch)',
        rejectReasonRequired: 'Please enter a rejection reason before submitting',
        confirmMarkPaid: 'Confirm Paid',
        confirmApproveOnly: 'Approve & Lock',
        confirmReject: 'Reject & Refund',
        confirmRejectAffiliate: 'Reject & Refund Rebate',
        auditTitle: 'Review & Settlement Trail',
        reviewedBy: 'Claimed / Reviewed By',
        reviewedBySystemAuto: 'System Auto-Approved',
        reviewedAt: 'Claimed At',
        paidBy: 'Paid Confirmed By',
        paidAt: 'Paid At',
        payoutReferenceValue: 'Payout Reference / TxHash',
        adminNoteValue: 'Admin Note',
        rejectReasonValue: 'Rejection Reason',
        noReference: 'No reference recorded',
        approveSuccess: 'Withdrawal approved and locked for manual payout',
        markPaidSuccess: 'Withdrawal marked as paid',
        rejectSuccess: 'Withdrawal rejected and commission refunded to subsite wallet',
        rejectSuccessAffiliate: 'Withdrawal rejected and rebate refunded to user account'
      }
    },
    migrationModal: {
      title: 'Migrate Invited Users: {name}',
      subtitle: 'Dry-run risk bucket checks before migrating main-site direct invitees into this subsite, with full audit ledger and guarded rollback.',
      tabs: {
        preview: 'Dry-Run & Migrate',
        history: 'Ledger & Rollback'
      },
      inactiveSubsiteWarning: 'Subsite status is {status}. Read-only preview and rollback remain available, but execution requires Active status.',
      filters: {
        registeredAfter: 'Registered After (Optional)',
        registeredBefore: 'Registered Before (Optional)',
        customRatePolicy: 'Main-Site Custom Rate Policy',
        ratePolicies: {
          drop_to_subsite_l1: 'Use Subsite L1 Default Rates (Default)',
          carry_over_clamped_to_floor: 'Carry Over Custom Rates (Clamped to Floor)'
        },
        limit: 'Batch Limit (Max 100)',
        includeNegativeBalance: 'Include negative-balance users',
        includeDownstreamInviters: 'Include users with main-site invitees',
        skipIncompatibleKeyUsers: 'Skip users with incompatible API keys',
        noteLabel: 'Migration Note (Optional)',
        notePlaceholder: 'e.g. Initial direct-invitee migration wave',
        runPreview: 'Run Preview'
      },
      summary: {
        totalMatched: 'Matched',
        eligible: 'Eligible',
        excluded: 'Excluded / Skipped',
        warningUsers: 'With Warnings',
        incompatibleKeys: 'Incompatible Keys',
        preMigrationBalance: 'Protected Pre-Migration Balance'
      },
      sections: {
        exclusionBuckets: 'Exclusion & Skip Buckets',
        incompatibleKeys: 'Incompatible API Keys (Must Re-bind Group After Migration)',
        rateComparisons: 'Group Rate Comparison',
        candidates: 'Candidate Users',
        truncatedNotice: 'Candidates exceeded preview row cap; showing first {returned} of {total}.'
      },
      exclusionReasons: {
        non_standard_role: 'Non-standard role',
        owns_subsite: 'Owns a subsite',
        already_in_subsite: 'Already in a subsite',
        in_main_team: 'Active main-site team / pending invite',
        has_active_subscription: 'Active main-site subscription',
        has_frozen_balance: 'Has frozen balance',
        has_inflight_order: 'In-flight payment order',
        has_pending_refund_or_invoice: 'Pending refund / invoice / provisional credit',
        negative_balance: 'Negative balance (not opted in)',
        has_downstream_invitees: 'Has main-site invitees (not opted in)',
        has_incompatible_api_keys: 'Has incompatible API keys (skip enabled)'
      },
      keyReasons: {
        group_inactive: 'Group inactive / deleted',
        group_not_distributable: 'Group not distributable',
        group_not_enabled_on_subsite: 'Group not enabled on subsite'
      },
      warnings: {
        incompatible_api_keys: 'Incompatible Keys',
        passkey_only_no_totp: 'Passkey-Only (No TOTP)',
        has_custom_main_rates: 'Custom Main Rates',
        uninvoiced_main_orders: 'Uninvoiced Main Orders'
      },
      columns: {
        user: 'User',
        status: 'Result',
        balance: 'Balance / Recharged',
        warnings: 'Warnings / Exclusion',
        apiKey: 'API Key',
        group: 'Group',
        reason: 'Reason',
        mainRate: 'Main Rate',
        subsiteRate: 'Subsite L1',
        floorRate: 'Floor Rate',
        affectedKeys: 'Affected Keys / Users',
        snapshot: 'Pre-Migration Snapshot',
      },
      badges: {
        eligible: 'Eligible',
        hardExcluded: 'Hard Excluded',
        softSkipped: 'Skipped',
        enabled: 'Enabled',
        disabled: 'Disabled',
      },
      execute: {
        button: 'Execute Migration (Up to {count})',
        confirmTitle: 'Execute Batch User Migration?',
        confirmMessage: 'Migrate up to {count} eligible direct invitees into "{name}" (max 100 per batch). Pre-migration balances are protected and auth caches are invalidated immediately.',
        confirmButton: 'Confirm Migration',
        successTitle: 'Migration Batch #{id} Completed',
        successSummary: 'Matched {matched}, migrated {migrated}, skipped {skipped}.',
        noEligible: 'No eligible users under current filters',
        pendingAttemptTitle: 'Unconfirmed Migration Attempt Pending (Key: {key})',
        pendingAttemptDesc: 'The previous submission ended with a network/timeout error. Retry with the exact same idempotency key to safely recover the original batch, or explicitly discard it before starting a new batch.',
        retryPendingButton: 'Retry & Recover Original Batch',
        discardPendingButton: 'Discard Pending Attempt'
      },
      history: {
        empty: 'No migration batches recorded for this subsite yet.',
        refresh: 'Refresh Ledger',
        expandItems: 'Inspect Items',
        collapseItems: 'Hide Items',
        selectAllMigrated: 'Select All Rollbackable',
        rollbackBatch: 'Rollback Batch',
        rollbackSelected: 'Rollback Selected ({count})',
        prevPage: 'Previous',
        nextPage: 'Next',
        batchStatuses: {
          completed: 'Completed',
          partially_rolled_back: 'Partially Rolled Back',
          rolled_back: 'Rolled Back'
        },
        itemStatuses: {
          migrated: 'Migrated',
          skipped: 'Skipped',
          rolled_back: 'Rolled Back'
        }
      },
      rollback: {
        title: 'Rollback Migration Batch #{id}',
        scopeAll: 'Rollback all {count} currently migrated users in this batch.',
        scopeSelected: 'Rollback the {count} selected user(s) in this batch.',
        reasonLabel: 'Rollback Reason (Required)',
        reasonPlaceholder: 'Explain why this migration is being rolled back (stored in audit logs)',
        skipBlockedLabel: 'Automatically skip blocked users and rollback the rest',
        reasonRequired: 'Please provide a rollback reason',
        confirmButton: 'Confirm Rollback',
        success: 'Rolled back {count} user(s) and invalidated auth caches',
        blockedTitle: 'Rollback Blocked by Safety Guards ({count} user(s))',
        blockedHint: 'These users hold subsite bonus balance, unsettled owner funding, in-flight subsite orders, or active subsite team memberships. Settle them first or enable "Skip blocked users".',
        blockedReasons: {
          user_not_in_subsite: 'User no longer belongs to this subsite',
          membership_superseded: 'Membership was superseded by a later migration or rebinding',
          has_subsite_bonus_balance: 'Remaining subsite bonus balance',
          has_owner_net_funded: 'Unsettled owner net funding (transfer/redeem)',
          has_inflight_subsite_order: 'In-flight subsite payment order',
          in_subsite_team: 'Active subsite team membership/ownership'
        }
      }
    }
  }
}
