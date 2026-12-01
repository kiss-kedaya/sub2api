export default {
  upstreamMonitor: {
    balanceNote: '仅统计有效余额快照（已排除读取失败/待重试账号）；New API 优先取 Key 剩余额度（Key 不限额时取账户钱包余额），同钱包多 Key 按账号分别统计',
    pendingShort: '待重试',
    siteKind: {
      label: '站点类型',
      sub2api: 'Sub2API',
      newapi: 'New API',
      openai_compatible: 'OpenAI 账单',
      official: '官方',
      custom: '自定义',
    },
    wallet: {
      badge: '账户钱包',
      keyUnlimited: 'Key 不限额',
      keyQuota: 'Key 额度',
      accountWallet: '账户余额',
      unauthorized: '账户余额未授权',
      unlimited: '不限',
      unitAssumedShort: '默认换算',
      unitAssumedNote: '按 New API 默认比例（500,000 点 = $1）换算；若上游修改比例或币种，金额仅供参考。',
    },
    status: {
      ok: '正常',
      pending: '读取中',
      stale: '数据过期',
      failed: '读取失败',
      unsupported: '不支持',
      unknown: '未采集',
    },
  },
}
