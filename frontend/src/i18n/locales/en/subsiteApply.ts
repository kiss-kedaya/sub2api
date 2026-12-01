export default {
  title: 'Open Subsite',
  description: 'Apply for a white-label subsite with custom domain, pricing, and users',
  status: {
    pending: 'Pending Review',
    approved: 'Approved',
    rejected: 'Rejected',
    closed: 'Closed'
  },
  qualification: {
    cumulative_recharge: 'Fee Waived (Recharge)',
    balance_fee: 'Balance Fee'
  },
  mainOnly: {
    title: 'Main-Site Users Only',
    description: 'Subsite domains and downstream subsite accounts cannot apply for a subsite. Return to your dashboard.'
  },
  ownsSubsite: {
    title: 'You Already Own a Subsite',
    description: 'Open your Subsite Console to manage custom domains, branding, group pricing, users, and commission.'
  },
  pending: {
    title: 'Application Under Review',
    description: 'Your application has been submitted to the platform administrator. Your Subsite Console will unlock upon approval.',
    submittedAt: 'Submitted {time}',
    qualificationLabel: 'Qualification',
    feePaid: 'Fee held: {fee}',
    feeWaived: 'Fee waived (recharge threshold met)',
    refundGuarantee: 'If rejected or closed, the held {fee} fee will be atomically refunded in full to your balance.'
  },
  prior: {
    rejectedTitle: 'Previous Application Rejected',
    closedTitle: 'Previous Application Closed',
    siteNameLabel: 'Site Name',
    reviewNoteLabel: 'Review Note',
    feeRefundedBadge: 'Refunded {fee}',
    reapplyHint: 'You can update your details below and submit a new application.'
  },
  threshold: {
    title: 'Eligibility & Fee Rules (Either Option)',
    subtitle: 'Cumulative recharge waiver is automatically applied whenever eligible',
    autoApproveBadge: 'Auto-Approve · Instant',
    autoApproveSubtitle: 'Auto-approved immediately upon submission once either option is met — no manual wait',
    spendableBalance: 'Spendable Balance',
    freeTitle: 'Fee Waived via Cumulative Recharge',
    freeDesc: 'Reach {threshold} in cumulative main-site recharges to waive the opening fee completely.',
    currentRecharge: 'Cumulative Recharge',
    matchedBadge: 'Qualified (Free)',
    notMatchedBadge: 'Not Met',
    feeTitle: 'Balance Opening Fee ({fee})',
    feeDesc: 'If below the recharge threshold, {fee} is atomically deducted from spendable balance and refunded in full if manually rejected or closed.',
    activeModeBadge: 'Active Tier',
    backupModeBadge: 'Fallback',
    payableNow: 'Due on Submit'
  },
  form: {
    title: 'Application Details',
    subtitle: 'Provide a clear subsite name and operating reason for faster review.',
    autoApproveSubtitle: 'Provide a clear subsite name and operating note — your subsite activates immediately upon submission.',
    freeSubmitNote: 'Your cumulative recharge meets the waiver threshold — $0.00 will be deducted.',
    freeSubmitAutoNote: 'Your cumulative recharge meets the waiver threshold — $0.00 fee and instant auto-approval.',
    feeSubmitNote: 'Submitting will deduct {fee} from your spendable balance (fully refunded if not approved).',
    feeSubmitAutoNote: 'Submitting deducts {fee} from your spendable balance and immediately activates your Subsite Console.'
  },
  fields: {
    siteName: 'Subsite Name',
    siteNamePlaceholder: 'e.g. Nebula AI Studio (max 120 chars)',
    applyReason: 'Application Reason',
    applyReasonPlaceholder: 'Briefly describe your use case, target users, or operating plan (max 1000 chars)'
  },
  actions: {
    backToDashboard: 'Back to Dashboard',
    goSubsiteConsole: 'Open Subsite Console',
    goRecharge: 'Go to Recharge',
    submitFree: 'Submit Application (Free)',
    submitFreeInstant: 'Open Subsite Instantly (Free)',
    submitWithFee: 'Pay {fee} & Submit',
    submitWithFeeInstant: 'Pay {fee} & Open Instantly'
  },
  alerts: {
    loadFailed: 'Failed to load subsite application status. Please retry.',
    submitSuccess: 'Application submitted. Awaiting administrator review.',
    submitAutoApproved: 'Subsite auto-approved and active! Open your Subsite Console to bind domains and set pricing.',
    disabled: 'Self-service subsite applications are currently disabled.',
    userInactive: 'Your account status cannot submit an application.',
    insufficientBalance: 'Your spendable balance ({balance}) is below the {fee} opening fee. Please recharge first.'
  }
}
