export default {
  subsites: {
    title: '分站管理',
    description: '分站审核、域名接入、分销底价与分润总账',
    tabs: {
      subsites: '分站与域名',
      applications: '开通申请',
      withdrawals: '提现审核',
      groups: '分销分组',
      selfOperated: '自营监管',
      ledger: '分润总账',
      audit: '操作审计'
    },
    selfApplyConfig: {
      title: '自助开通与新分站默认规则',
      description: '配置主站用户自助申请开通分站的开关、自动审核开关、开通门槛、最低提现门槛，以及新分站的默认分润模式和佣金冻结天数。',
      enabledLabel: '允许主站自助申请',
      autoApproveLabel: '提交后自动审核开通',
      autoApproveOnBadge: '自动审核 · 即时开通',
      autoApproveOffBadge: '需人工审核',
      minTotalRechargedLabel: '累充免开通费门槛 ($)',
      balanceFeeLabel: '未达标余额开通费 ($)',
      minWithdrawalAmountLabel: '分站最低提现门槛 ($)',
      withdrawalAutoApproveLabel: '分站提现自动审核通过',
      withdrawalAutoApproveHint: '默认关闭。开启后，分站长提交佣金提现将直接通过初审进入「已审核待打款」状态（冻结佣金不变、不会自动打款）；财务仍须人工转账后点击「确认已手动打款」，确认前仍会实时复检分站欠款与负余额。',
      defaultRebateModeLabel: '新分站默认分润模式',
      defaultFreezeDaysLabel: '新分站默认冻结天数（天）',
      newSubsiteDefaultsHint: '默认分润模式与冻结天数仅对保存后新开通的分站生效（后台新建、人工审核通过、自动审核通过），不影响已有分站；个别分站仍可单独调整。',
      save: '保存门槛配置',
      saveSuccess: '分站默认规则与门槛配置已更新',
      validationError: '累充门槛与余额开通费须为 0 至 1000000000 之间的有效数字',
      minWithdrawalValidationError: '分站最低提现门槛须为 1 至 100000 之间的有效数字',
      defaultRebateModeValidationError: '请选择有效的新分站默认分润模式',
      defaultFreezeDaysValidationError: '新分站默认冻结天数须为 0 至 365 之间的整数'
    },
    cnameConfig: {
      title: '接入 CNAME 目标',
      unconfigured: '未配置',
      placeholder: '例如：edge.example.com（留空则清除数据库配置）',
      unsetWarning: '未配置接入 CNAME 目标，分站长将无法完成域名解析。',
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
    wildcardConfig: {
      title: '独立中性泛解析基础域名（免自购域名开箱即用）',
      description: '配置独立中性泛解析基础域名后，分站长可一键认领「自定义前缀.基础域名」立即上线，后续仍可随时平滑绑定自有 CNAME 域名。',
      securityWarningTitle: '严禁配置主站域名或其同根子域名',
      securityWarningDesc: '拒绝与主站/API 同根（eTLD+1）域名以防 Cookie 越权与风控连坐；请用独立中性域名并将 *.基础域名 指向边缘网关。',
      configuredBadge: '已启用 {count} 个',
      unconfiguredBadge: '未启用',
      baseDomainsLabel: '中性泛解析基础域名（每行或逗号分隔，不含 *.）',
      baseDomainsPlaceholder: '例如：sites.neutral-example.net',
      baseDomainsHint: '留空保存将关闭新分站泛解析前缀认领；已认领域名需由管理员单独停用或由分站长删除。',
      maxPerSubsiteLabel: '单分站最多可认领数量',
      save: '保存泛解析配置',
      saveSuccess: '泛解析基础域名配置已更新',
      invalidDomain: '存在不合法的基础域名「{domain}」（禁止 IP、协议、通配符 *. 或路径）',
      invalidMaxPerSubsite: '单分站认领配额须为 1 至 10 之间的整数',
      reservedPrefixesTitle: '各基础域名保留前缀（仅限制分站认领）',
      reservedPrefixesHint: '每行一个前缀，精确匹配且不区分大小写（例如保留 shop 后禁止认领 shop.基础域名，但仍允许 shop01.基础域名）。不影响管理员自行使用这些域名，也不会自动停用已被认领的现有域名。',
      reservedPrefixesPlaceholder: '每行一个前缀，例如：\nshop\npay\nstatus',
      invalidReservedPrefix: '基础域名「{domain}」存在不合法的保留前缀「{prefix}」（须为 1-63 位字母、数字或短横线，且首尾不能为短横线）',
      conflictsTitle: '以下保留前缀已被现有分站认领（未自动停用）',
      conflictsDesc: '请管理员自行确认并处理以下冲突域名，系统不会自动停用或修改现有分站域名。',
      conflictSubsiteLabel: '分站 #{id}',
      conflictPrimaryBadge: '主域名',
      conflictManageDomains: '处理域名'
    },
    kpi: {
      totalSubsites: '分站总数',
      activeSubsites: '本页运行中',
      pendingSubsites: '本页待审核',
      activeDomains: '本页已生效域名',
      awaitingDomains: '待启用域名',
    },
    actions: {
      create: '新建分站',
      approve: '通过',
      policy: '编辑',
      migrateUsers: '迁入受邀用户',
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
      mainSiteAffPolicyLabel: '主站邀请链接注册归属',
      mainSiteAffPolicyHint: '开启自动归属后，站长主站邀请码带来的新注册用户将自动绑定到该分站；不影响历史已注册主站用户。',
      mainSiteAffPolicies: {
        keep_main_site: '保持归属主站（默认）',
        auto_bind_subsite: '自动归属分站'
      },
      autoBindBadge: '主站邀新自动归属',
      allowOnlineClawbackLabel: '允许划回客户在线自充余额',
      allowOnlineClawbackHint: '默认关闭（仅限主站超管开启）。开启后，站长可在 2FA 验证下将客户本分站实付且未开票的在线支付与已确认 USDT 余额划回站长钱包（先抵欠款）；划回时将自动锁减原单主站可退额度并按比例冲回关联邀请返利，严禁划回赠金、优惠码、迁移前老余额、主站充值及已开票订单。',
      allowOnlineClawbackBadge: '可划回在线自充',
      maxMarkupLabel: '加价上限倍数',
      freezeDaysLabel: '冻结周期（天）',
      save: '保存',
      success: '分站配置已更新',
      validationError: '分站名称不能为空，冻结天数须为 0–365 整数'
    },
    domainsDialog: {
      wildcardBadge: '平台泛解析子域',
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
        sourceType: '来源类型',
        ref: '单号',
        user: '用户',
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
    },
    withdrawals: {
      empty: '暂无提现申请记录',
      debtBadge: '欠款 {amount}',
      sources: {
        label: '提现来源',
        all: '全部',
        subsite: '分站佣金',
        affiliate: '主站邀请返利'
      },
      kpi: {
        pending: '待审核申请',
        approved: '审核通过待打款',
        obligation: '待处理总额',
        paidTotal: '累计已打款',
        pendingCount: '{count} 笔待审',
        approvedCount: '{count} 笔待打款',
        obligationCount: '共 {count} 笔待人工结算',
        paidHint: '历史已完成打款总额'
      },
      filters: {
        statusAll: '全部状态',
        methodAll: '全部收款方式',
        subsiteIdPlaceholder: '分站 ID',
        userIdPlaceholder: '用户 ID',
        searchPlaceholder: '搜索提现单号、分站名、用户邮箱或收款地址...',
        reset: '重置筛选',
        emptyFiltered: '当前筛选条件下没有匹配的提现记录'
      },
      statuses: {
        pending: '待审核',
        approved: '待打款',
        paid: '已打款',
        rejected: '已拒绝',
        cancelled: '已撤销'
      },
      methods: {
        usdt: 'USDT 链上打款',
        alipay: '支付宝收款码'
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
        request: '申请单号 & 时间',
        subsite: '分站 & 站长',
        applicant: '来源 & 申请人',
        amount: '提现金额',
        payout: '收款方式 & 快照',
        status: '状态',
        actions: '操作'
      },
      actions: {
        reviewAndPay: '审核 / 打款',
        viewDetails: '查看详情',
        scanOrView: '扫码 / 查看',
        copyRequestNo: '复制申请单号',
        copyAddress: '复制收款地址',
        copyUsdtAmount: '复制数量',
        copyReference: '复制流水号',
        copySha256: '复制指纹',
        copied: '已复制',
        downloadQr: '下载原图',
        saveQr: '保存原图',
        retryQr: '重试加载'
      },
      rate: {
        toolbarLabel: '当前充值汇率',
        modeC2c: 'OKX+币安 C2C',
        modeCustom: '固定汇率',
        refreshAction: '刷新汇率',
        loading: '正在获取网站实时充值汇率...',
        unavailable: '暂未获取到网站充值汇率，可点击刷新重试'
      },
      modal: {
        titleReview: '提现审核与人工打款',
        titleDetail: '提现申请详情',
        amountLabel: '本次应打款金额',
        submittedAt: '提交于 {time}',
        snapshotTitle: '收款目标快照',
        snapshotImmutableHint: '提交时已锁定，不受站长后续修改影响',
        usdtChainWarningTitle: '请务必核对链网络：{network}',
        usdtChainWarningDesc: '请务必核对链网络后再转账，错链不可找回。核对地址首尾字符与金额无误后执行打款。',
        usdtActualPayoutTitle: '实际需打款 USDT',
        usdtActualPayoutHint: '按当前网站实时充值汇率折算应打款 USDT 数量，点击右侧按钮可直接复制纯数字到钱包转账。',
        usdtPaidEstimateTitle: '当前汇率参考折算 USDT',
        usdtPaidEstimateHint: '该笔提现已完成打款，以下数量仅按当前网站充值汇率参考折算，不代表历史实际打款时的汇率与实付数量。',
        usdtPayoutFormula: '提现 {amount} ÷ 充值汇率 {rate} = {usdt} USDT',
        usdtAddressLabel: '收款钱包地址',
        usdtLabelField: '钱包备注',
        alipayRecipientLabel: '收款人 / 备注名称',
        alipayRecipientFallback: '未填写收款人备注',
        alipayShaLabel: '原图 SHA-256 指纹',
        alipayScanHint: '请使用支付宝扫描上方高清收款码完成人工转账，核对金额无误后回填转账单号并标记已打款。',
        alipaySaveIosHint: 'iOS 端点击「保存原图」后在系统菜单选择「存储图像」，或直接长按上方收款码保存到相册。',
        alipaySaveIosFallbackHint: '当前浏览器不支持直接写入相册，请长按上方收款码并选择「存储到照片」。',
        alipayQrAlt: '支付宝收款码快照',
        alipayQrMissing: '该提现记录未包含收款码图片快照',
        alipayQrLoadError: '收款码加载失败，请检查网络或重试',
        ownerNoteLabel: '站长申请备注',
        applicantNoteLabel: '用户申请备注',
        debtWarningTitle: '当前账户存在实时欠款 {amount}，系统将拦截审核通过与确认打款',
        debtWarningDescSubsite: '该分站钱包或站长余额仍存在未结清欠款，按反套利规则系统将拦截审核通过与确认打款，请先等待后续分润冲抵清零或执行拒绝退回抵债。',
        debtWarningDescAffiliate: '该用户存在负余额或名下已关停分站欠款，按反套利规则审核通过与确认打款均将被拦截，请先拒绝退回以优先冲抵欠款。',
        debtBlockedError: '当前账户存在实时未结清欠款，系统已拦截本次操作；请先拒绝并退回冻结金额以自动冲抵欠款。',
        actionSectionTitle: '审核与打款操作',
        modePayApproved: '确认已手动打款',
        modeApproveOnly: '审核通过并锁定待打款',
        modeReject: '拒绝并退回佣金',
        modeRejectAffiliate: '拒绝并退回返利',
        modeRejectApproved: '确认未打款并退回佣金',
        modeRejectApprovedAffiliate: '确认未打款并退回返利',
        claimedByOtherNotice: '该笔申请已由管理员 {admin} 锁定处理中，仅锁定人可执行确认打款或退回操作。',
        modePayApprovedDesc: '该笔申请已由您锁定（站长不可撤销）。完成线下/链上人工转账后，请回填流水号或 TxHash 并确认结案。',
        modePayApprovedDescAffiliate: '该笔申请已由您锁定（用户不可撤销）。完成线下/链上人工转账后，请回填流水号或 TxHash 并确认结案。',
        modePayAutoApprovedDesc: '该笔申请已由系统自动审核通过并进入待打款队列（站长不可撤销）。确认无欠款并完成线下/链上人工转账后，请回填流水号或 TxHash 并点击确认结案（同时记录您为处理人）。',
        modePayAutoApprovedDescAffiliate: '该笔申请已由系统自动审核通过并进入待打款队列（用户不可撤销）。确认无欠款并完成线下/链上人工转账后，请回填流水号或 TxHash 并点击确认结案（同时记录您为处理人）。',
        modeApproveOnlyDesc: '先审核通过并锁定该笔提现（防止打款期间站长撤销或他人重复处理），锁定后再按快照信息执行人工打款。',
        modeApproveOnlyDescAffiliate: '先审核通过并锁定该笔主站返利提现（防止打款期间用户撤销或他人重复处理），锁定后再按快照信息执行人工打款。',
        rejectWarning: '拒绝后冻结的提现金额将立即原路退回分站可提现佣金（若分站存在欠款，将按账本规则优先冲抵欠款）。',
        rejectWarningAffiliate: '拒绝后冻结的提现金额将原路退回用户可用返利额度（若用户存在负余额或已开通分站，将按账本规则自动冲抵或并入分站佣金钱包）。',
        payoutReferenceLabel: '打款流水号 / 链上 TxHash（推荐填写）',
        payoutReferencePlaceholder: '例如：链上交易哈希或支付宝转账流水号，站长可在记录中核对',
        adminNoteLabel: '管理员内部备注（可选）',
        adminNotePlaceholder: '仅管理员可见的审核或打款备忘',
        rejectReasonLabel: '拒绝原因（必填，站长可见）',
        rejectReasonPlaceholder: '请清晰说明拒绝原因（如收款码模糊无法识别、链地址核验异常等）',
        rejectReasonRequired: '请填写拒绝原因后再提交',
        confirmMarkPaid: '确认已手动打款',
        confirmApproveOnly: '审核通过并锁定待打款',
        confirmReject: '确认拒绝并退回佣金',
        confirmRejectAffiliate: '确认拒绝并退回返利',
        auditTitle: '审核与结算记录',
        reviewedBy: '审核锁定人',
        reviewedBySystemAuto: '系统自动审核',
        reviewedAt: '锁定时间',
        paidBy: '打款确认人',
        paidAt: '打款时间',
        payoutReferenceValue: '打款流水号 / TxHash',
        adminNoteValue: '管理员备注',
        rejectReasonValue: '拒绝原因',
        noReference: '未填写流水号',
        approveSuccess: '已审核通过并锁定待打款，现可安全执行人工打款',
        markPaidSuccess: '已确认打款完成',
        rejectSuccess: '已拒绝申请并将冻结佣金退回分站钱包',
        rejectSuccessAffiliate: '已拒绝申请并将冻结返利退回用户账户'
      }
    },
    migrationModal: {
      title: '迁入受邀用户：{name}',
      subtitle: '干跑校验风险分桶后批量迁移主站直邀用户至该分站，支持批次台账与安全回滚。',
      tabs: {
        preview: '干跑预览与迁移',
        history: '迁移台账与回滚'
      },
      inactiveSubsiteWarning: '当前分站状态为 {status}，仅支持只读预览与历史回滚，需恢复为「运行中」后才可执行迁入。',
      filters: {
        registeredAfter: '注册时间起（可选）',
        registeredBefore: '注册时间止（可选）',
        customRatePolicy: '主站专属倍率处理策略',
        ratePolicies: {
          drop_to_subsite_l1: '按分站 L1 统一倍率生效（默认）',
          carry_over_clamped_to_floor: '沿用主站专属倍率（不低于分站底价）'
        },
        limit: '单批上限（最多 100 人）',
        includeNegativeBalance: '包含负余额用户',
        includeDownstreamInviters: '包含已有主站下线的邀请人',
        skipIncompatibleKeyUsers: '自动跳过含不兼容 API Key 的用户',
        noteLabel: '迁移备注（可选）',
        notePlaceholder: '例如：首批历史直邀客户平迁',
        runPreview: '运行预览'
      },
      summary: {
        totalMatched: '命中候选',
        eligible: '可迁入',
        excluded: '已排除 / 跳过',
        warningUsers: '含风险提醒',
        incompatibleKeys: '不兼容 Key',
        preMigrationBalance: '迁前受保护余额'
      },
      sections: {
        exclusionBuckets: '排除与跳过分桶',
        incompatibleKeys: '不兼容 API Key 明细（迁移后需在分站重选分组）',
        rateComparisons: '分组倍率变化对比',
        candidates: '候选用户列表',
        truncatedNotice: '候选用户超过预览明细上限，当前展示前 {returned} / {total} 名。'
      },
      exclusionReasons: {
        non_standard_role: '非普通用户角色',
        owns_subsite: '本人已开通分站',
        already_in_subsite: '已归属其他分站',
        in_main_team: '存在主站团队关系/待接受邀请',
        has_active_subscription: '存在有效主站订阅',
        has_frozen_balance: '存在冻结余额',
        has_inflight_order: '存在在途支付订单',
        has_pending_refund_or_invoice: '存在待审退款/开票/未确认入账',
        negative_balance: '余额为负（未勾选放行）',
        has_downstream_invitees: '名下有主站受邀下线（未勾选放行）',
        has_incompatible_api_keys: '含不兼容 API Key（已勾选跳过）'
      },
      keyReasons: {
        group_inactive: '分组已停用/删除',
        group_not_distributable: '分组未开放分销',
        group_not_enabled_on_subsite: '目标分站未启用该分组'
      },
      warnings: {
        incompatible_api_keys: '不兼容 Key',
        passkey_only_no_totp: '仅绑定 Passkey（无 TOTP）',
        has_custom_main_rates: '有主站专属倍率',
        uninvoiced_main_orders: '存在未开票主站订单'
      },
      columns: {
        user: '用户',
        status: '评估结果',
        balance: '余额 / 累充',
        warnings: '提醒 / 排除原因',
        apiKey: 'API Key',
        group: '分组',
        reason: '不可用原因',
        mainRate: '主站倍率',
        subsiteRate: '分站 L1 倍率',
        floorRate: '分站底价',
        affectedKeys: '影响 Key / 用户',
        snapshot: '迁前快照',
      },
      badges: {
        eligible: '可迁入',
        hardExcluded: '硬排除',
        softSkipped: '已跳过',
        enabled: '已启用',
        disabled: '未启用',
      },
      execute: {
        button: '确认执行迁移（最多 {count} 人）',
        confirmTitle: '确认执行批量迁移？',
        confirmMessage: '将为分站「{name}」迁入最多 {count} 名符合条件的主站直邀用户（单批上限 100 人）。迁入后系统自动保护其迁前余额并立即刷新鉴权缓存。',
        confirmButton: '确认迁入',
        successTitle: '迁移批次 #{id} 已完成',
        successSummary: '命中 {matched} 人，成功迁入 {migrated} 人，跳过 {skipped} 人。',
        noEligible: '当前筛选下暂无可迁入用户',
        pendingAttemptTitle: '存在未确认结果的迁移提交（幂等键：{key}）',
        pendingAttemptDesc: '上次提交遇到网络中断或服务端超时，为防止重复创建批次，请先复用原幂等键与参数重试恢复，或显式放弃后再发起新批次。',
        retryPendingButton: '重试恢复原批次（复用原幂等键）',
        discardPendingButton: '放弃未决尝试并开始新批次'
      },
      history: {
        empty: '该分站暂无历史用户迁移批次',
        refresh: '刷新台账',
        expandItems: '查看明细',
        collapseItems: '收起明细',
        selectAllMigrated: '全选可回滚用户',
        rollbackBatch: '整批回滚',
        rollbackSelected: '回滚已选（{count} 人）',
        prevPage: '上一页',
        nextPage: '下一页',
        batchStatuses: {
          completed: '已完成',
          partially_rolled_back: '部分已回滚',
          rolled_back: '已全部回滚'
        },
        itemStatuses: {
          migrated: '已迁入',
          skipped: '已跳过',
          rolled_back: '已回滚'
        }
      },
      rollback: {
        title: '确认回滚迁移批次 #{id}',
        scopeAll: '将回滚该批次内全部 {count} 名当前仍归属该分站的已迁入用户。',
        scopeSelected: '将局部回滚已勾选的 {count} 名用户。',
        reasonLabel: '回滚原因（必填）',
        reasonPlaceholder: '请填写回滚原因（将写入不可变审计日志）',
        skipBlockedLabel: '自动跳过不满足回滚守卫的用户（其余继续回滚）',
        reasonRequired: '请填写回滚原因',
        confirmButton: '确认回滚',
        success: '已回滚 {count} 名用户并刷新鉴权缓存',
        blockedTitle: '回滚被安全守卫拦截（{count} 名用户）',
        blockedHint: '以下用户在分站内已有未结清赠金/站长入账/在途订单或团队关系，请先清退后再回滚，或勾选「自动跳过被拦截用户」。',
        blockedReasons: {
          user_not_in_subsite: '用户当前已不在该分站',
          membership_superseded: '用户归属已被后续迁移或重新绑定覆盖',
          has_subsite_bonus_balance: '存在剩余分站赠金余额',
          has_owner_net_funded: '存在未结清站长净入账（划转/发码）',
          has_inflight_subsite_order: '存在在途分站支付订单',
          in_subsite_team: '存在活跃分站团队成员/团长关系'
        }
      }
    }
  }
}
