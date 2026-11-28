export default {
  subsites: {
    title: 'Subsite Management',
    description: 'Approve subsites & custom domains, configure distributable group floor rates, inspect global spread ledgers and owner audit logs',
    tabs: {
      subsites: 'Subsites & Domains',
      groups: 'Distributable Groups',
      ledger: 'Global Ledger',
      audit: 'Audit Logs'
    },
    kpi: {
      totalSubsites: 'Total Subsites',
      activeSubsites: 'Active Subsites',
      pendingSubsites: 'Pending Approval',
      activeDomains: 'Active Domains'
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
      disableDomain: 'Disable',
      deleteDomain: 'Delete'
    },
    filters: {
      searchPlaceholder: 'Search site name, owner email, domain, or ID...',
      statusAll: 'All Statuses',
      subsiteIdPlaceholder: 'Subsite ID (optional)',
      ledgerStatusAll: 'All Statuses',
      auditActionPlaceholder: 'Filter action...'
    },
    columns: {
      subsite: 'Subsite',
      owner: 'Owner',
      status: 'Status',
      domains: 'Domains & TLS',
      policy: 'Guardrails',
      wallet: 'Commission Wallet',
      users: 'Users',
      actions: 'Actions'
    },
    createDialog: {
      title: 'Create Subsite',
      ownerUserIdLabel: 'Owner User ID',
      ownerUserIdPlaceholder: 'Numeric ID of an existing user',
      siteNameLabel: 'Site Name',
      siteNamePlaceholder: 'e.g. Partner AI Cloud',
      initialDomainLabel: 'Initial Domain (optional)',
      initialDomainPlaceholder: 'e.g. sub.partner.example.com',
      rebateModeLabel: 'Rebate Mode',
      maxMarkupLabel: 'Max Markup Ratio (vs platform floor)',
      freezeDaysLabel: 'Commission Freeze Window (days)',
      submit: 'Create Subsite',
      success: 'Subsite created successfully',
      validationError: 'Provide a valid owner user ID, site name, and guardrail values'
    },
    policyDialog: {
      title: 'Subsite Policy & Guardrails: {name}',
      rebateModeLabel: 'Rebate / Spread Mode',
      maxMarkupLabel: 'Max Markup Ratio (floor × N)',
      freezeDaysLabel: 'Commission Freeze Window (days)',
      autoApproveDomainsLabel: 'Auto-activate domains after DNS verification passes',
      save: 'Save Policy',
      success: 'Subsite policy updated',
      validationError: 'Max markup ratio must be between 1 and 20, and freeze window must be an integer between 0 and 90 days'
    },
    domainsDialog: {
      title: 'Subsite Domain Approval & Controls: {name}',
      empty: 'No custom domains submitted for this subsite yet.',
      verifyToken: 'TXT Token',
      activateSuccess: 'Domain activated; edge gateway can now issue Auto-TLS',
      disableSuccess: 'Domain disabled',
      deleteConfirm: 'Permanently delete domain {domain}?',
      deleteSuccess: 'Domain deleted'
    },
    suspendDialog: {
      title: 'Suspend Subsite: {name}',
      hint: 'Suspended domains return a neutral maintenance notice and block owner write operations.',
      reasonLabel: 'Suspension Reason (required, audit logged)',
      reasonPlaceholder: 'Explain why this subsite is being suspended',
      confirm: 'Suspend Subsite',
      success: 'Subsite suspended'
    },
    resumeDialog: {
      title: 'Resume Subsite: {name}',
      reasonLabel: 'Resume Note (optional)',
      confirm: 'Resume Subsite',
      success: 'Subsite resumed'
    },
    closeDialog: {
      title: 'Permanently Close Subsite: {name}',
      hint: 'Closing a subsite is permanent. Choose how bound downstream users are handled (default preserves balances & orders under main-site standard rates).',
      migrationLabel: 'Downstream User Policy',
      migrationPolicies: {
        fallback_main_standard: 'Preserve balances & orders; fall back to main-site standard pricing',
        keep_disabled: 'Close subsite and freeze bound downstream accounts'
      },
      reasonLabel: 'Closure Reason (required)',
      confirm: 'Close Permanently',
      success: 'Subsite permanently closed'
    },
    approveSuccess: 'Subsite approved and activated',
    ownerUserFallback: 'User #{id}',
    empty: 'No subsites yet. Click "Create Subsite" to onboard your first partner subsite.',
    groups: {
      description: 'Control which platform groups are distributable to subsites and enforce floor rate multipliers (empty inherits base group rate).',
      empty: 'No platform groups available.',
      columns: {
        group: 'Group',
        platform: 'Platform',
        baseRate: 'Base Rate',
        distributable: 'Distributable',
        floorRate: 'Floor Rate Override',
        effectiveFloor: 'Effective Floor',
        actions: 'Actions'
      },
      floorPlaceholder: 'Empty = inherit base rate',
      save: 'Save',
      saveSuccess: 'Distributable group floor rate updated',
      invalidFloor: 'Floor rate multiplier must be greater than 0'
    },
    ledger: {
      empty: 'No global subsite commission ledger entries yet.',
      columns: {
        time: 'Time',
        subsite: 'Subsite',
        ref: 'Source Ref',
        user: 'User',
        group: 'Group',
        billed: 'Billed',
        platformCost: 'Platform Floor',
        spread: 'Spread',
        status: 'Status',
        thawAt: 'Thaw Date'
      }
    },
    audit: {
      empty: 'No subsite audit logs recorded yet.',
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
