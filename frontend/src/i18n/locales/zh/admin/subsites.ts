export default {
  subsites: {
    title: '分站管理',
    description: '审核与管控分站资格、自定义域名证书、分销分组底价、全站分润总账与分站长操作审计',
    tabs: {
      subsites: '分站与域名审核',
      groups: '分销分组与底价',
      ledger: '全站分润总账',
      audit: '分站审计日志'
    },
    kpi: {
      totalSubsites: '分站总数',
      activeSubsites: '运行中分站',
      pendingSubsites: '待审核分站',
      activeDomains: '已生效域名'
    },
    actions: {
      create: '新建分站',
      approve: '审核通过',
      policy: '分润策略',
      domains: '域名管理',
      suspend: '暂停冻结',
      resume: '恢复运行',
      close: '永久关闭',
      activateDomain: '激活域名',
      disableDomain: '停用域名',
      deleteDomain: '删除域名'
    },
    filters: {
      searchPlaceholder: '搜索分站名、站长邮箱、域名或 ID...',
      statusAll: '全部状态',
      subsiteIdPlaceholder: '分站 ID（可选）',
      ledgerStatusAll: '全部状态',
      auditActionPlaceholder: '筛选操作类型...'
    },
    columns: {
      subsite: '分站',
      owner: '分站长',
      status: '状态',
      domains: '绑定域名与证书',
      policy: '策略护栏',
      wallet: '分润钱包',
      users: '下级数',
      actions: '操作'
    },
    createDialog: {
      title: '新建分站',
      ownerUserIdLabel: '分站长用户 ID',
      ownerUserIdPlaceholder: '输入已有用户的数字 ID',
      siteNameLabel: '分站名称',
      siteNamePlaceholder: '例如：星河 AI 分站',
      initialDomainLabel: '初始域名（可选）',
      initialDomainPlaceholder: '例如：sub.partner.example.com',
      rebateModeLabel: '分润模式',
      maxMarkupLabel: '最高允许加价倍数（相对平台底价）',
      freezeDaysLabel: '分润冻结解冻周期（天）',
      submit: '创建分站',
      success: '分站创建成功',
      validationError: '请填写有效的分站长用户 ID、站名与合法策略参数'
    },
    policyDialog: {
      title: '分润与风控策略：{name}',
      rebateModeLabel: '返利 / 分润模式',
      maxMarkupLabel: '加价上限倍数（底价 × N）',
      freezeDaysLabel: '分润冻结周期（天）',
      autoApproveDomainsLabel: 'DNS 核验通过后自动激活域名签发证书',
      save: '保存策略',
      success: '分站策略已更新',
      validationError: '加价上限倍数须在 1–20 之间，冻结周期须为 0–90 之间的整数天数'
    },
    domainsDialog: {
      title: '分站域名审核与管控：{name}',
      empty: '该分站暂未提交自定义域名。',
      verifyToken: '验证令牌',
      activateSuccess: '域名已激活，边缘网关可自动签发 TLS 证书',
      disableSuccess: '域名已停用',
      deleteConfirm: '确定永久删除分站域名 {domain}？',
      deleteSuccess: '域名已删除'
    },
    suspendDialog: {
      title: '暂停冻结分站：{name}',
      hint: '暂停后，访问该分站域名将返回中性停服页，分站长将无法执行写操作。',
      reasonLabel: '暂停原因（必填，写入审计）',
      reasonPlaceholder: '请说明冻结原因，例如：涉嫌异常引流或违规宣传',
      confirm: '确认暂停',
      success: '分站已暂停冻结'
    },
    resumeDialog: {
      title: '恢复分站运行：{name}',
      reasonLabel: '恢复说明（可选）',
      confirm: '确认恢复',
      success: '分站已恢复运行'
    },
    closeDialog: {
      title: '永久关闭清退分站：{name}',
      hint: '关闭后不可逆，请确认下级用户的善后策略（默认保留余额与订单并回退主站标准定价）。',
      migrationLabel: '下级用户处理策略',
      migrationPolicies: {
        fallback_main_standard: '保留下级余额与历史订单，回退主站标准计费',
        keep_disabled: '停用分站并保持已有下级只读冻结'
      },
      reasonLabel: '清退原因（必填）',
      confirm: '确认永久关闭',
      success: '分站已永久关闭'
    },
    approveSuccess: '已审核通过并激活分站',
    ownerUserFallback: '用户 #{id}',
    empty: '暂无分站记录，可点击右上角「新建分站」开通首个合作分站。',
    groups: {
      description: '控制哪些分组对分站开放分销以及平台底价倍率（留空则沿用分组基础倍率）。',
      empty: '暂无平台分组数据。',
      columns: {
        group: '分组',
        platform: '平台',
        baseRate: '基础倍率',
        distributable: '开放分销',
        floorRate: '平台分销底价倍率',
        effectiveFloor: '生效底价',
        actions: '操作'
      },
      floorPlaceholder: '留空沿用基础倍率',
      save: '保存',
      saveSuccess: '分组分销底价配置已更新',
      invalidFloor: '底价倍率必须为大于 0 的数值'
    },
    ledger: {
      empty: '暂无全站分站分润流水。',
      columns: {
        time: '时间',
        subsite: '所属分站',
        ref: '来源单号',
        user: '下级用户',
        group: '分组',
        billed: '对外标价',
        platformCost: '平台底价',
        spread: '差额分润',
        status: '状态',
        thawAt: '解冻时间'
      }
    },
    audit: {
      empty: '暂无分站相关审计日志。',
      columns: {
        time: '时间',
        subsite: '所属分站',
        actor: '操作人',
        action: '操作类型',
        target: '对象',
        ip: 'IP',
        detail: '详情'
      }
    }
  }
}
