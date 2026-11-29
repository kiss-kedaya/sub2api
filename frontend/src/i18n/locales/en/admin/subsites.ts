export default {
  subsites: {
    title: 'Subsites',
    description: 'Approve subsites, configure CNAME target, domains, floor rates, and ledgers',
    tabs: {
      subsites: 'Subsites & Domains',
      groups: 'Groups',
      ledger: 'Ledger',
      audit: 'Audit Logs'
    },
    cnameConfig: {
      title: 'CNAME Target',
      placeholder: 'e.g. edge.example.com (empty clears DB override)',
      unsetWarning: 'CNAME target is unset. Subsite owners cannot complete CNAME setup until configured.',
      currentHint: 'Active: {target}',
      envFallbackHint: 'Env default: {target}',
      save: 'Save',
      saveSuccess: 'CNAME target updated',
      invalidTarget: 'Enter a valid domain (no IP, scheme, or path)'
    },
    kpi: {
      totalSubsites: 'Total',
      activeSubsites: 'Active',
      pendingSubsites: 'Pending',
      activeDomains: 'Active Domains',
      awaitingDomains: 'Awaiting Activation'
    },
    actions: {
      create: 'Create Subsite',
      approve: 'Approve',
      policy: 'Policy',
      domains: 'Domains',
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
      ownerUserIdLabel: 'Owner User ID',
      ownerUserIdPlaceholder: 'User ID',
      siteNameLabel: 'Site Name',
      siteNamePlaceholder: 'e.g. Partner AI',
      initialDomainLabel: 'Initial Domain (optional)',
      initialDomainPlaceholder: 'e.g. sub.partner.example.com',
      rebateModeLabel: 'Rebate Mode',
      maxMarkupLabel: 'Max Markup Ratio',
      freezeDaysLabel: 'Freeze Days',
      submit: 'Create',
      success: 'Subsite created',
      validationError: 'Enter valid user ID, site name, and policy values'
    },
    policyDialog: {
      title: 'Subsite Policy: {name}',
      rebateModeLabel: 'Rebate Mode',
      maxMarkupLabel: 'Max Markup Ratio',
      freezeDaysLabel: 'Freeze Days',
      autoApproveDomainsLabel: 'Auto-activate domains after TXT verification',
      save: 'Save',
      success: 'Policy updated',
      validationError: 'Ratio must be 1–20 and freeze days 0–90'
    },
    domainsDialog: {
      title: 'Domains: {name}',
      empty: 'No custom domains submitted.',
      verifyToken: 'TXT Token',
      awaitingHighlight: 'TXT verified · ready to activate',
      txtRequiredHint: 'TXT verification required first',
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
    empty: 'No subsites yet.',
    groups: {
      description: 'Manage distributable groups and floor multipliers.',
      empty: 'No groups available.',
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
        floorPercent: 'Markup base rate (%)',
        floorFixedDelta: 'Add to base rate (+x)',
        floorUniform: 'Uniform floor rate (x)',
        percentPlaceholder: 'e.g. 10',
        deltaPlaceholder: 'e.g. 0.05',
        uniformPlaceholder: 'e.g. 0.5',
        applyButton: 'Apply to All ({count})',
        saveDirtyButton: 'Save Modified ({count})',
        nothingToApply: 'Select at least one change to apply',
        invalidPercent: 'Markup percent must be >= 0',
        invalidDelta: 'Rate delta must be >= 0',
        invalidUniform: 'Uniform floor rate must be > 0',
        batchSuccess: 'Updated {count} groups'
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
    }
  }
}
