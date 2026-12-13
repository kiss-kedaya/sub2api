const zh = {
  fallback: 'OAuth 额度优先与 API 后备', fallbackHint: '只在相同分组、优先级与协议层内优先使用质量合格、额度新鲜且有容量的 OAuth。缺失证据时沿用原序；API 账号继续作为后备。', minimumQuality: '最低质量通过率（0～1）', minimumQuota: '最低剩余额度（%）', maximumLoad: '最大负载（%）', admission: '新 OAuth 先检测再放行', admissionHint: '仅影响之后新建的 OAuth 账号。创建时先保持不可调度，随机题检测通过后才解除自己的准入暂停。失败或不确定不放行。', admissionPlatforms: '平台（英文逗号分隔）', admissionModel: '准入检测模型',
  title: '账号自动化', description: '按需启用新账号模板、成功升并发和组内排序。', refresh: '刷新', enabled: '启用',
  oauth: 'OAuth 新账号默认模板', oauthHint: '只影响新建的 OAuth 账号。倍率、模型映射和凭据沿用原设置。',
  platform: '平台', concurrency: '初始并发', priority: '优先级', loadFactor: '负载因子', groups: '分组',
  ramp: '真实成功后逐步升并发', rampHint: '仅完整成功的对话累计。取消、断流、错误会进入冷却；人工修改并发会重置累计。',
  successes: '每步成功次数', step: '每步增加并发', maximum: '并发上限', cooldown: '冷却时间（秒）', advanced: '高级设置',
  ranking: '组内候选排序', rankingHint: '保留当前分组顺序、会话归属、协议优先和利润控制。样本不足沿用原顺序；请求链路不查询数据库。',
  mode: '偏好', experience: '体验优先', balanced: '均衡', cost: '成本优先', custom: '自定义', window: '统计窗口（分钟）',
  samples: '最少样本', quality_weight: '质量权重', latency_weight: '延迟权重', cost_weight: '成本权重', save: '保存',
  rampSuspended: '升并发因队列或存储异常已安全暂停。排除异常后重新保存设置才会恢复。',
  saved: '已完成', failedMessage: '操作失败，请刷新后重试。'
}
const en: typeof zh = {
  fallback: 'OAuth quota preference and API fallback', fallbackHint: 'Prefer quality-verified OAuth accounts with fresh quota and available capacity only within the existing group, priority and protocol stratum. Missing evidence preserves the original order. API accounts remain fallback candidates.', minimumQuality: 'Minimum quality pass ratio (0–1)', minimumQuota: 'Minimum remaining quota (%)', maximumLoad: 'Maximum load (%)', admission: 'Test new OAuth accounts before admission', admissionHint: 'Applies only to subsequently created OAuth accounts. New accounts stay unschedulable until a randomized check passes. Failed or inconclusive checks never release the admission hold.', admissionPlatforms: 'Platforms (comma separated)', admissionModel: 'Admission test model',
  title: 'Account automation', description: 'Opt in to new-account defaults, success ramping and within-group ranking.', refresh: 'Refresh', enabled: 'Enabled',
  oauth: 'New OAuth account defaults', oauthHint: 'Applies only to new OAuth accounts. Existing rates, mappings and credentials are preserved.',
  platform: 'Platform', concurrency: 'Initial concurrency', priority: 'Priority', loadFactor: 'Load factor', groups: 'Groups',
  ramp: 'Raise concurrency after genuine success', rampHint: 'Only complete successful conversations count. Cancellations, stream failures and errors trigger cooldown. Manual changes reset progress.',
  successes: 'Successes per step', step: 'Concurrency step', maximum: 'Maximum concurrency', cooldown: 'Cooldown (seconds)', advanced: 'Advanced settings',
  ranking: 'Within-group candidate ranking', rankingHint: 'Preserves group order, continuity, protocol preference and profit gates. Insufficient samples keep the existing order. Requests never query the database.',
  mode: 'Preference', experience: 'Experience', balanced: 'Balanced', cost: 'Cost', custom: 'Custom', window: 'Window (minutes)',
  samples: 'Minimum samples', quality_weight: 'Quality weight', latency_weight: 'Latency weight', cost_weight: 'Cost weight', save: 'Save',
  rampSuspended: 'Concurrency promotion paused after a queue or storage failure. Resolve the failure and explicitly save settings to resume.',
  saved: 'Completed', failedMessage: 'Operation failed. Refresh and retry.'
}
export const opsAutomationMessages = { zh: { opsAutomation: zh }, en: { opsAutomation: en } }
