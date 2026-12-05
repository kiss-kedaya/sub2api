export default {
  subsites: {
    title: '分站管理',
    description: '分站审核、域名接入、分销底价与分润总账',
    tabs: {
      subsites: '分站与域名',
      applications: '开通申请',
      groups: '分销分组',
      selfOperated: '自营监管',
      ledger: '分润总账',
      audit: '操作审计'
    },
    selfApplyConfig: {
      title: '自助开通申请门槛配置',
      description: '配置主站用户自助申请开通分站的开关、提交后自动审核开关及「累充免开通费 / 余额付费开通」二选一门槛。',
      enabledLabel: '允许主站自助申请',
      autoApproveLabel: '提交后自动审核开通',
      autoApproveOnBadge: '自动审核 · 即时开通',
      autoApproveOffBadge: '需人工审核',
      minTotalRechargedLabel: '累充免开通费门槛 ($)',
      balanceFeeLabel: '未达标余额开通费 ($)',
      save: '保存门槛配置',
      saveSuccess: '自助开通配置已更新',
      validationError: '累充门槛与余额开通费须为 0 至 1000000000 之间的有效数字'
    },
    cnameConfig: {
      title: '接入 CNAME 目标',
      unconfigured: '未配置',
      placeholder: '例如：edge.example.com（留空则清除数据库配置）',
      unsetWarning: '未配置接入 CNAME 目标，分站长将无法完成域名解析。',
      currentHint: '当前生效：{target}',
      envFallbackHint: '环境默认：{target}',
      save: '保存',
      saveSuccess: 'CNAME 目标已更新',
      invalidTarget: '请输入合法的域名（禁 IP、协议或路径）',
      loadError: '加载 CNAME 配置失败，请刷新重试',
      edgeSecretReady: '边缘密钥已就绪',
      edgeSecretUnconfigured: '边缘密钥未配置',
      edgeSecretTooltip: 'Caddy On-Demand TLS 边缘网关需与主站共享 SUBSITE_EDGE_SECRET 环境变量以校验自定义域名签发权限。',
      guideToggle: '配置指引',
      guideHide: '收起指引',
      guideTitle: '3 步完成分站接入 CNAME 配置',
      guideStep1: '① 准备分站边缘网关：在独立公网 IP 上运行 Caddy（开启 On-Demand TLS），并在主站与边缘网关配置一致的 SUBSITE_EDGE_SECRET。',
      guideStep2: '② 配置目标域名 DNS：在你的 DNS 服务商为目标域名（如 edge.example.com）添加 A 记录指向该边缘 IP，并关闭代理（Cloudflare 选灰云 / 仅 DNS）。',
      guideStep3: '③ 在此处填写纯域名（不含 http:// 或路径）保存，系统会自动下发给所有分站长的域名配置向导。',
      clearConfirmTitle: '确认清除 CNAME 目标配置？',
      clearConfirmMessage: '当前数据库已配置「{target}」。清空后若无环境变量兜底，所有分站长将无法获取 CNAME 解析目标，确认清除吗？'
    },
    kpi: {
      totalSubsites: '分站总数',
      activeSubsites: '本页运行中',
      pendingSubsites: '本页待审核',
      activeDomains: '本页已生效域名',
      awaitingDomains: '待启用域名',
      pageScopeHint: '当前页统计'
    },
    actions: {
      create: '新建分站',
      approve: '通过',
      policy: '编辑',
      domains: '域名',
      security: '安全',
      suspend: '暂停',
      resume: '恢复',
      close: '关闭',
      activateDomain: '启用域名',
      quickActivate: '一键启用',
      disableDomain: '停用',
      deleteDomain: '删除'
    },
    filters: {
      searchPlaceholder: '搜索站名、邮箱、域名或 ID...',
      statusAll: '全部状态',
      awaitingDomainsOnly: '仅看待启用域名 ({count})',
      subsiteIdPlaceholder: '分站 ID',
      ledgerStatusAll: '全部状态',
      auditActionPlaceholder: '筛选操作...'
    },
    columns: {
      subsite: '分站',
      owner: '分站长',
      status: '状态',
      domains: '域名状态',
      policy: '分润规则',
      wallet: '分润钱包',
      users: '用户数',
      actions: '操作'
    },
    createDialog: {
      title: '新建分站',
      ownerUserIdLabel: '分站长用户',
      ownerUserIdPlaceholder: '输入用户邮箱或用户名搜索（也支持数字 ID）',
      ownerNoMatch: '未找到匹配的可用用户',
      clearOwner: '清除已选用户',
      ownerSelectedHint: '已选用户：{email}（#{id}）',
      siteNameLabel: '分站名称',
      siteNamePlaceholder: '例如：星河 AI',
      initialDomainLabel: '初始域名（可选）',
      initialDomainPlaceholder: '例如：sub.partner.example.com',
      rebateModeLabel: '分润模式',
      maxMarkupLabel: '加价上限倍数',
      freezeDaysLabel: '冻结周期（天）',
      submit: '创建',
      success: '分站已创建',
      validationError: '请先选择有效的分站长用户并填写站名与策略参数'
    },
    policyDialog: {
      title: '编辑分站：{name}',
      siteNameLabel: '分站名称',
      siteNamePlaceholder: '例如：星河 AI',
      rebateModeLabel: '分润模式',
      maxMarkupLabel: '加价上限倍数',
      freezeDaysLabel: '冻结周期（天）',
      save: '保存',
      success: '分站配置已更新',
      validationError: '分站名称不能为空，上限倍数须为 1–20，冻结天数须为 0–90 整数'
    },
    domainsDialog: {
      title: '域名管理：{name}',
      empty: '暂无自定义域名',
      verifyToken: '兼容 TXT 令牌',
      certErrorLabel: '证书 / HTTPS 异常',
      awaitingHighlight: 'DNS 已验证，可一键启用',
      txtRequiredHint: '需先完成 DNS 解析核验',
      activateSuccess: '域名已启用',
      disableSuccess: '域名已停用',
      deleteConfirm: '确定删除 {domain}？',
      deleteSuccess: '域名已删除'
    },
    suspendDialog: {
      title: '暂停分站：{name}',
      hint: '暂停后分站将暂停服务并限制写操作。',
      reasonLabel: '原因（必填）',
      reasonPlaceholder: '填写暂停原因',
      confirm: '确认暂停',
      success: '已暂停'
    },
    resumeDialog: {
      title: '恢复分站：{name}',
      reasonLabel: '说明（可选）',
      confirm: '确认恢复',
      success: '已恢复'
    },
    closeDialog: {
      title: '永久关闭：{name}',
      hint: '关闭后不可逆，请确认下级用户处理方式。',
      migrationLabel: '用户处理方式',
      migrationPolicies: {
        fallback_main_standard: '保留余额与订单，回退主站标准计费',
        keep_disabled: '停用分站并冻结下级账号'
      },
      reasonLabel: '原因（必填）',
      confirm: '确认关闭',
      success: '已关闭'
    },
    approveSuccess: '已审核通过',
    ownerUserFallback: '用户 #{id}',
    policyDaysFormat: '{days} 天',
    empty: '暂无分站记录',
    groups: {
      description: '配置可分销分组及平台批发底价（支持低于基础倍率的优惠底价或上浮底价）。新开放的分组在各分站侧默认隐藏，分站长手动定价上架后才会对下级用户可见。',
      empty: '暂无分组',
      filters: {
        all: '全部',
        distributable: '已开放分销',
        closed: '未开放',
        searchPlaceholder: '搜索分组名称或 ID...',
        platformAll: '全部平台',
        reset: '重置筛选',
        emptyFiltered: '当前筛选条件下没有匹配的分组',
        filteredScopeHint: '当前仅作用于筛选出的 {filtered} / {total} 个分组'
      },
      columns: {
        group: '分组',
        platform: '平台',
        baseRate: '基础倍率',
        distributable: '开放分销',
        floorRate: '底价倍率',
        effectiveFloor: '生效底价',
        actions: '操作'
      },
      floorPlaceholder: '留空沿用基础倍率',
      discountOffBadge: '优惠 -{pct}%',
      save: '保存',
      saveSuccess: '分组配置已更新',
      invalidFloor: '底价倍率须大于 0',
      quickSetup: {
        title: '一键设置',
        distributionLabel: '分销开关',
        distributionKeep: '保持当前开关',
        distributionEnableAll: '全部开放分销',
        distributionDisableAll: '全部关闭分销',
        floorStrategyLabel: '底价策略',
        floorKeep: '保持当前底价',
        floorInherit: '全部沿用基础倍率',
        floorDiscountRatio: '按基础倍率优惠倍率 (×系数)',
        floorDiscountPercent: '按基础倍率优惠下调 (%)',
        floorPercent: '按基础倍率上浮 (%)',
        floorFixedDelta: '按基础倍率加固定值 (+x)',
        floorUniform: '统一固定底价 (x)',
        discountRatioPlaceholder: '如 0.8',
        discountPercentPlaceholder: '如 20',
        percentPlaceholder: '如 10',
        deltaPlaceholder: '如 0.05',
        uniformPlaceholder: '如 0.5',
        applyButton: '一键应用 ({count})',
        applyFilteredButton: '应用到筛选 ({count})',
        saveDirtyButton: '保存已修改 ({count})',
        nothingToApply: '请先选择至少一项变更',
        invalidDiscountRatio: '优惠倍率系数须大于 0 且小于 1（如 0.8 表示 8 折）',
        invalidDiscountPercent: '优惠下调比例须大于 0 且小于 100',
        invalidPercent: '上浮比例须为非负数字',
        invalidDelta: '固定加价须为非负数字',
        invalidUniform: '统一底价倍率须大于 0',
        batchSuccess: '已一键更新 {count} 个分组',
        confirmTitle: '确认批量更新分销分组',
        confirmMessage: '即将批量更新 {count} 个分组：{summary}。确认应用吗？',
        saveDirtyConfirmTitle: '确认保存已修改分组',
        saveDirtyConfirmMessage: '即将保存 {count} 个已修改的分销分组配置，确认提交吗？'
      }
    },
    ledger: {
      empty: '暂无分润流水',
      columns: {
        time: '时间',
        subsite: '分站',
        ref: '单号',
        user: '用户',
        group: '分组',
        billed: '标价',
        platformCost: '底价',
        spread: '分润',
        status: '状态',
        thawAt: '解冻时间'
      }
    },
      audit: {
      empty: '暂无审计日志',
      columns: {
        time: '时间',
        subsite: '分站',
        actor: '操作人',
        action: '操作',
        target: '对象',
        ip: 'IP',
        detail: '详情'
      }
    },
    applications: {
      empty: '暂无分站开通申请记录',
      searchPlaceholder: '搜索站名、申请理由、用户邮箱或用户名...',
      inspectDetail: '查看详情',
      refundedBadge: '已退费',
      rechargeSnapshot: '累充 {recharged} / 门槛 {threshold}',
      refundNotice: '驳回或关闭后将原子全额退回开通费 {fee} 至申请人余额。',
      reviewReasonLabel: '审核原因（必填）',
      reviewReasonPlaceholder: '请填写驳回或关闭理由（用户可见）',
      approveSuccess: '申请已审核通过并开通分站',
      rejectSuccess: '申请已驳回',
      closeSuccess: '申请已关闭',
      columns: {
        applicant: '申请人',
        siteName: '分站名称',
        reason: '申请理由',
        qualification: '资格与费用',
        status: '状态',
        createdAt: '提交时间'
      },
      actions: {
        approve: '通过开通',
        reject: '驳回',
        close: '关闭'
      },
      detailDialog: {
        title: '申请详情：{name}',
        reviewNote: '审核说明'
      },
      approveDialog: {
        title: '通过开通：{name}',
        noteLabel: '审核备注（可选）',
        notePlaceholder: '可填写欢迎说明或内部备注',
        confirm: '确认通过并开通'
      },
      rejectDialog: {
        title: '驳回申请：{name}',
        confirm: '确认驳回'
      },
      closeDialog: {
        title: '关闭申请：{name}',
        confirm: '确认关闭'
      }
    },
    securityDialog: {
      title: '安全隔离治理：{name}',
      redactedNotice: '所有密钥与密码均已加密存储且永不回显，此处仅展示脱敏状态与公开配置字段。',
      adminDisabledFlag: '超管已禁用',
      enabledFlag: '正常',
      lastResetReason: '最近处置原因：{reason}',
      captchaSection: '人机验证状态',
      oauthSection: '第三方登录状态（6 项）',
      smtpSection: '自定义 SMTP 状态',
      smtpUseTls: 'TLS / STARTTLS',
      actionSection: '强制重置 / 禁用安全配置',
      scopeLabel: '处置范围',
      scopes: {
        all: '全部安全配置（验证码 + OAuth + SMTP）',
        captcha: '仅人机验证',
        oauth: '仅第三方登录',
        smtp: '仅自定义 SMTP'
      },
      modeLabel: '处置方式',
      modes: {
        reset: '重置为默认并清空密钥',
        disable: '强制禁用并锁定站长修改'
      },
      reasonLabel: '处置原因（必填）',
      reasonPlaceholder: '请填写重置或强制禁用该分站安全配置的审计原因',
      submit: '执行安全处置',
      resetSuccess: '分站安全配置已重置并清空密钥',
      disableSuccess: '分站安全配置已强制禁用并锁定'
    },
    selfOperated: {
      description: '跨分站巡检所有分站长自建的自营分组与自营上游账号，支持强制启用或停用处置。',
      subtabs: {
        groups: '自营分组',
        accounts: '自营上游账号'
      },
      filters: {
        subsiteIdPlaceholder: '分站 ID',
        searchPlaceholder: '搜索名称或 ID...',
        allPlatforms: '全部平台',
        allTypes: '全部接入类型',
        allStatuses: '全部状态'
      },
      groups: {
        empty: '暂无分站自营分组',
        columns: {
          subsite: '所属分站',
          name: '分组名称',
          platform: '平台',
          fundingMode: '消费资金模式',
          rate: '倍率',
          accounts: '挂载账号',
          status: '状态',
          actions: '操作'
        },
        fundingModes: {
          bonus_only: '仅使用赠金',
          balance_only: '仅使用余额'
        }
      },
      accounts: {
        empty: '暂无分站自营上游账号',
        columns: {
          subsite: '所属分站',
          name: '账号名称',
          platform: '平台',
          type: '类型',
          concurrency: '并发 / 优先级',
          schedulable: '可调度',
          status: '状态',
          actions: '操作'
        },
        schedulableOn: '可调度',
        schedulableOff: '已暂停调度'
      },
      actions: {
        enable: '启用',
        disable: '停用'
      },
      statusDialog: {
        groupTitle: '{action}自营分组：{name}',
        accountTitle: '{action}自营上游账号：{name}',
        reasonLabel: '处置备注（可选）',
        reasonPlaceholder: '可填写强制启停原因，将记入分站操作审计日志',
        confirmEnable: '确认启用',
        confirmDisable: '确认停用',
        success: '自营资源状态已更新'
      }
    }
  }
}
