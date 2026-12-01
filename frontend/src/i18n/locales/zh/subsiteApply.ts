export default {
  title: '开通分站',
  description: '申请独立品牌分站，自定义域名、定价与用户体系',
  status: {
    pending: '审核中',
    approved: '已通过',
    rejected: '已驳回',
    closed: '已关闭'
  },
  qualification: {
    cumulative_recharge: '累充达标免开通费',
    balance_fee: '余额付费开通'
  },
  mainOnly: {
    title: '仅限主站普通用户申请',
    description: '分站域名及分站下级账号暂不支持自助申请开通分站，请返回控制台首页。'
  },
  ownsSubsite: {
    title: '您已拥有分站',
    description: '可直接前往分站工作台管理域名、品牌、分组定价、用户与分润账本。'
  },
  pending: {
    title: '分站开通申请审核中',
    description: '您的申请已提交至平台管理员审核，通过后将自动为您开通分站工作台。',
    submittedAt: '提交于 {time}',
    qualificationLabel: '资格方式',
    feePaid: '已预扣开通费 {fee}',
    feeWaived: '免开通费（累充已达标）',
    refundGuarantee: '若申请被驳回或关闭，已扣除的 {fee} 将原子全额退回您的账户余额。'
  },
  prior: {
    rejectedTitle: '上一次申请未通过审核',
    closedTitle: '上一次申请已关闭',
    siteNameLabel: '申请分站名称',
    reviewNoteLabel: '审核说明',
    feeRefundedBadge: '已全额退回 {fee}',
    reapplyHint: '您可以根据审核说明调整内容后重新提交申请。'
  },
  threshold: {
    title: '开通资格与费用说明（二选一）',
    subtitle: '系统将自动优先匹配累计充值免开通费条件',
    autoApproveBadge: '自动审核 · 立即开通',
    autoApproveSubtitle: '满足任一条件提交后系统自动审核，无需人工等待，立即开通分站工作台',
    spendableBalance: '当前可用余额',
    freeTitle: '累计充值达标免开通费',
    freeDesc: '主站历史累计充值满 {threshold} 即自动免除开通费，审核通过直接开通。',
    currentRecharge: '当前累计充值',
    matchedBadge: '已达标（免开通费）',
    notMatchedBadge: '未达标',
    feeTitle: '未达标扣除余额 {fee}',
    feeDesc: '未达累充门槛时，提交申请将原子扣除账户余额 {fee}；若人工驳回或关闭将全额原路退回。',
    activeModeBadge: '本次适用',
    backupModeBadge: '备用方式',
    payableNow: '本次提交需扣除余额'
  },
  form: {
    title: '填写分站申请信息',
    subtitle: '请填写真实、清晰的分站名称与开通理由，便于平台快速审核。',
    autoApproveSubtitle: '请填写清晰的分站名称与开通说明，提交后将自动审核并立即开通分站工作台。',
    freeSubmitNote: '您已满足累计充值免开通费条件，本次提交不会扣减账户余额。',
    freeSubmitAutoNote: '您已满足累计充值免开通费条件，本次提交免扣费且自动审核立即开通。',
    feeSubmitNote: '点击提交后将从可用余额中扣除 {fee} 开通费，若未通过将全额退回。',
    feeSubmitAutoNote: '点击提交将从可用余额扣除 {fee} 开通费，并自动审核立即开通分站工作台。'
  },
  fields: {
    siteName: '分站名称',
    siteNamePlaceholder: '例如：星河 AI 开放平台（最多 120 字）',
    applyReason: '申请理由',
    applyReasonPlaceholder: '请简要说明您的业务场景、预计用户规模或运营计划（最多 1000 字）'
  },
  actions: {
    backToDashboard: '返回仪表盘',
    goSubsiteConsole: '进入分站工作台',
    goRecharge: '前往充值',
    submitFree: '提交开通申请（免开通费）',
    submitFreeInstant: '立即免费开通分站',
    submitWithFee: '支付 {fee} 并提交申请',
    submitWithFeeInstant: '支付 {fee} 并立即开通'
  },
  alerts: {
    loadFailed: '加载分站申请状态失败，请重试',
    submitSuccess: '分站开通申请已提交，请等待管理员审核',
    submitAutoApproved: '分站已自动审核开通！立即前往分站工作台绑定域名与定价',
    disabled: '平台暂未开放分站自助开通申请，请联系管理员咨询。',
    userInactive: '当前账号状态不可用，无法提交申请。',
    insufficientBalance: '当前可用余额为 {balance}，不足以支付 {fee} 开通费，请先充值后再提交。'
  }
}
