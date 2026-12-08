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
      title: 'Self-Service Application Rules',
      description: 'Configure main-site subsite self-application toggle, instant auto-approval, onboarding thresholds, and minimum subsite commission withdrawal amount.',
      enabledLabel: 'Allow Self-Application',
      autoApproveLabel: 'Auto-Approve on Submit',
      autoApproveOnBadge: 'Auto-Approve · Instant',
      autoApproveOffBadge: 'Manual Review',
      minTotalRechargedLabel: 'Free Threshold (Cumulative Recharge $)',
      balanceFeeLabel: 'Fallback Balance Fee ($)',
      minWithdrawalAmountLabel: 'Min Withdrawal Amount ($)',
      save: 'Save Rules',
      saveSuccess: 'Self-application rules updated',
      validationError: 'Threshold and balance fee must be numbers between 0 and 1,000,000,000',
      minWithdrawalValidationError: 'Minimum withdrawal amount must be a number between 1 and 100,000'
    },
    cnameConfig: {
      title: 'CNAME Target',
      unconfigured: 'Unconfigured',
      placeholder: 'e.g. edge.example.com (empty clears DB override)',
      unsetWarning: 'CNAME target is unset. Subsite owners cannot complete CNAME setup until configured.',
      currentHint: 'Active: {target}',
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
    kpi: {
      totalSubsites: 'Total',
      activeSubsites: 'Active (Page)',
      pendingSubsites: 'Pending (Page)',
      activeDomains: 'Active Domains (Page)',
      awaitingDomains: 'Awaiting Activation',
      pageScopeHint: 'Current page'
    },
    actions: {
      create: 'Create Subsite',
      approve: 'Approve',
      policy: 'Edit',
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
      maxMarkupLabel: 'Max Markup Ratio',
      freezeDaysLabel: 'Freeze Days',
      save: 'Save',
      success: 'Subsite updated',
      validationError: 'Site name is required, ratio must be 1–20, and freeze days 0–90'
    },
    domainsDialog: {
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
        ref: 'Ref',
        user: 'User',
        group: 'Group',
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
      empty: 'No subsite withdrawal requests yet.',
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
        searchPlaceholder: 'Search request no, subsite, owner email, or address...',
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
        copyReference: 'Copy Reference',
        copySha256: 'Copy SHA-256',
        copied: 'Copied',
        downloadQr: 'Download Original',
        retryQr: 'Retry'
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
        usdtAddressLabel: 'Destination Wallet Address',
        usdtLabelField: 'Wallet Label',
        alipayRecipientLabel: 'Recipient Name / Note',
        alipayRecipientFallback: 'No recipient name provided',
        alipayShaLabel: 'Original SHA-256 Fingerprint',
        alipayScanHint: 'Scan the QR code above with Alipay to complete the manual transfer, then record the reference number and mark as paid.',
        alipayQrAlt: 'Alipay payout QR snapshot',
        alipayQrMissing: 'No Alipay QR image snapshot attached to this request',
        alipayQrLoadError: 'Failed to load QR image. Please retry.',
        ownerNoteLabel: 'Owner Note',
        actionSectionTitle: 'Review & Payout Actions',
        modePayPending: 'Approve & Mark Paid',
        modePayApproved: 'Confirm Manual Payout',
        modeApproveOnly: 'Approve Only (Pay Later)',
        modeReject: 'Reject & Refund Commission',
        modePayPendingDesc: 'One-step completion after sending funds manually: approves the request, marks it paid, and moves frozen funds to total withdrawn.',
        modePayApprovedDesc: 'Confirm manual transfer completion and record the transaction hash or transfer reference.',
        modeApproveOnlyDesc: 'Moves the request to the Awaiting Payout queue so the owner cannot cancel while finance prepares the transfer.',
        rejectWarning: 'Rejecting immediately refunds the frozen withdrawal amount back to the subsite available commission (offsetting any debt balance first).',
        payoutReferenceLabel: 'Payout Reference / On-Chain TxHash (Recommended)',
        payoutReferencePlaceholder: 'e.g. On-chain TxHash or Alipay transfer reference for owner reconciliation',
        adminNoteLabel: 'Internal Admin Note (Optional)',
        adminNotePlaceholder: 'Internal note visible only to administrators',
        rejectReasonLabel: 'Rejection Reason (Required, Visible to Owner)',
        rejectReasonPlaceholder: 'Explain why this withdrawal is rejected (e.g. unreadable QR image or address mismatch)',
        rejectReasonRequired: 'Please enter a rejection reason before submitting',
        confirmApproveAndPay: 'Approve & Mark Paid',
        confirmMarkPaid: 'Confirm Paid',
        confirmApproveOnly: 'Confirm Approval',
        confirmReject: 'Reject & Refund',
        auditTitle: 'Review & Settlement Trail',
        reviewedBy: 'Reviewed By',
        reviewedAt: 'Reviewed At',
        paidBy: 'Paid Confirmed By',
        paidAt: 'Paid At',
        payoutReferenceValue: 'Payout Reference / TxHash',
        adminNoteValue: 'Admin Note',
        rejectReasonValue: 'Rejection Reason',
        noReference: 'No reference recorded',
        approveSuccess: 'Withdrawal approved and queued for manual payout',
        approveAndPaySuccess: 'Withdrawal approved and marked as paid',
        markPaidSuccess: 'Withdrawal marked as paid',
        rejectSuccess: 'Withdrawal rejected and commission refunded to subsite wallet'
      }
    }
  }
}
