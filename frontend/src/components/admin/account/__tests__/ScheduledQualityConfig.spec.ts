import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import ScheduledQualityConfig from '../ScheduledQualityConfig.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import ChanshuiAuditReport from '../ChanshuiAuditReport.vue'
import { completeChanshuiConfig, completeProbeConfig, defaultChanshuiConfig, defaultProbeConfig, isChanshuiPolicyValid, isProbePolicyValid, maxProbeOutputTokens, normalizeProbeReasoningEffort, parseProbeReport, probeReasoningEfforts } from '@/utils/scheduledTestQuality'
import ChanshuiStopConditions from '../ChanshuiStopConditions.vue'
import ProbeAuditReport from '../ProbeAuditReport.vue'
import Select from '@/components/common/Select.vue'
import type { ChanshuiStopCondition } from '@/types'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

describe('scheduled Chanshui configuration', () => {
  it('shows service URL and multi-select and does not ask for a key', async () => {
    const wrapper = mount(ScheduledQualityConfig, {
      props: { provider: 'chanshui', config: defaultChanshuiConfig(), model: 'gpt-test' },
      global: { stubs: { Select: true } },
    })
    expect((wrapper.get('[data-testid="chanshui-service-url"]').element as HTMLInputElement).value).toBe('https://chanshui.dev')
    expect(wrapper.find('input[type="password"]').exists()).toBe(false)
    expect(wrapper.findAll('[role="checkbox"][data-section]')).toHaveLength(9)
    expect(wrapper.findAll('[role="checkbox"][data-section]').filter(box => box.attributes('aria-checked') === 'true').map(box => box.attributes('data-section'))).toEqual(['fingerprint'])
    await wrapper.get('[data-testid="chanshui-service-url"]').setValue('https://audit.example')
    expect(wrapper.emitted('update:config')?.[0]).toEqual([{ ...defaultChanshuiConfig(), base_url: 'https://audit.example' }])
    wrapper.unmount()
  })

  it('emits exact selected sections and blocks deselecting the last section', async () => {
    const config = { ...defaultChanshuiConfig(), sections: ['fingerprint', 'tools'] }
    const wrapper = mount(ScheduledQualityConfig, {
      props: { provider: 'chanshui', config, model: 'gpt-test' },
      global: { stubs: { Select: true } },
    })
    await wrapper.get('[role="checkbox"][data-section="tools"]').trigger('click')
    expect(wrapper.emitted('update:config')?.[0]).toEqual([{ ...config, sections: ['fingerprint'] }])
    await wrapper.setProps({ config: { ...config, sections: ['thinking'] } })
    expect(wrapper.get('[role="checkbox"][data-section="thinking"]').attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('admin.scheduledTests.thinkingOnlyClaude')
    wrapper.unmount()
  })
})

describe('Chanshui stop conditions', () => {
  it('defaults missing sections to fingerprint without replacing explicit selections', () => {
    expect(completeChanshuiConfig().sections).toEqual(['fingerprint'])
    expect(completeChanshuiConfig({ sections: ['tools'] }).sections).toEqual(['tools'])
    expect(completeChanshuiConfig({ sections: [] }).sections).toEqual([])
    expect(defaultChanshuiConfig().stop_condition?.rules).toEqual([{ type: 'fingerprint_mismatch' }])
  })

  it('edits expected model, any/all and a required score threshold', async () => {
    const wrapper = mount(ChanshuiStopConditions, {
      props: { modelValue: defaultChanshuiConfig().stop_condition, model: 'gpt-6-astra' },
      global: { stubs: { Select: true } },
    })
    const latest = () => wrapper.emitted('update:modelValue')!.at(-1)![0] as ChanshuiStopCondition
    expect(wrapper.get('input[type="text"]').attributes('placeholder')).toBe('gpt-6-astra')
    await wrapper.get('input[type="text"]').setValue('my-model')
    expect(latest().expected_model).toBe('my-model')
    await wrapper.setProps({ modelValue: latest() })
    wrapper.findAllComponents(Select)[0].vm.$emit('update:modelValue', 'all')
    expect(latest().match).toBe('all')
    await wrapper.setProps({ modelValue: latest() })
    wrapper.findAllComponents(Select)[1].vm.$emit('update:modelValue', 'total_score_below')
    await wrapper.setProps({ modelValue: latest() })
    expect(isChanshuiPolicyValid({ ...defaultChanshuiConfig(), stop_condition: latest() })).toBe(false)
    await wrapper.get('[data-testid="chanshui-score-threshold"]').setValue('80')
    expect(latest().rules).toEqual([{ type: 'total_score_below', threshold: 80 }])
    expect(latest().expected_model).toBe('my-model')
    expect(latest().match).toBe('all')
    expect(isChanshuiPolicyValid({ ...defaultChanshuiConfig(), stop_condition: latest() })).toBe(true)
    await wrapper.get('[data-testid="chanshui-score-threshold"]').setValue('101')
    expect(isChanshuiPolicyValid({ ...defaultChanshuiConfig(), stop_condition: latest() })).toBe(false)
    wrapper.unmount()
  })

  it('requires the selected section for a literal status rule', () => {
    const config = defaultChanshuiConfig()
    config.stop_condition = { match: 'any', rules: [{ type: 'section_status', section: 'tools', status: 'fail' }] }
    expect(isChanshuiPolicyValid(config)).toBe(false)
    config.sections.push('tools')
    expect(isChanshuiPolicyValid(config)).toBe(true)
  })
})

describe('Chanshui report contract', () => {
  it('uses total.score rather than integrity.score and does not treat unfinished IQ as passed', () => {
    const wrapper = mount(ChanshuiAuditReport, { props: { report: {
      provider: 'chanshui', audit_id: 'fixture-audit',
      probes: [{ id: 'Q1', status: 'queued' }],
      verdict: { total: { score: 56, max: 100 }, integrity: { score: 78 }, iq: { score: null, complete: false },
        tools: { status: 'pass', reason: 'tool roundtrip verified' },
        knowledge: { label: 'Knowledge fixture; not scored' },
        fingerprint: { top_model: 'fixture-model', note: 'relative candidates only' },
        hidden: { reason: '<script>alert(1)</script>' } },
    } } })
    expect(wrapper.get('[data-testid="audit-total"]').text()).toBe('56 / 100')
    expect(wrapper.text()).toContain('admin.scheduledTests.auditNotCompleted')
    expect(wrapper.text()).toContain('admin.scheduledTests.auditIncomplete')
    expect(wrapper.text()).toContain('Knowledge fixture; not scored')
    expect(wrapper.text()).toContain('fixture-model')
    expect(wrapper.find('script').exists()).toBe(false)
    expect(wrapper.find('iframe').exists()).toBe(false)
    wrapper.unmount()
  })
})

describe('custom text probe configuration', () => {
  it('renders probe rows, edits reasoning_effort, and emits edits instead of chanshui fields', async () => {
    const wrapper = mount(ScheduledQualityConfig, {
      props: { provider: 'probe', config: defaultProbeConfig(), model: 'gpt-test' },
      global: { stubs: { Select: true } },
    })
    expect(wrapper.find('[data-testid="probe-row-0"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chanshui-service-url"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="probe-max-output-tokens-0"]').attributes('max')).toBe(String(maxProbeOutputTokens))
    expect(wrapper.findAllComponents(HintFormField).some(c => c.props('hint') === 'admin.scheduledTests.probeReasoningEffortHint')).toBe(true)
    const effortSelect = wrapper.getComponent('[data-testid="probe-reasoning-effort-0"]')
    expect(effortSelect.props('modelValue')).toBe('')
    expect(effortSelect.props('options')).toEqual([
      { value: '', label: 'admin.scheduledTests.probeReasoningEffortDefault' },
      ...probeReasoningEfforts.map(value => ({ value, label: value })),
    ])
    effortSelect.vm.$emit('update:modelValue', 'medium')
    const withEffort = wrapper.emitted('update:config')!.at(-1)![0] as ReturnType<typeof defaultProbeConfig>
    expect(withEffort.probes?.[0].reasoning_effort).toBe('medium')
    await wrapper.setProps({ config: withEffort })
    wrapper.getComponent('[data-testid="probe-reasoning-effort-0"]').vm.$emit('update:modelValue', '')
    const clearedEffort = wrapper.emitted('update:config')!.at(-1)![0] as ReturnType<typeof defaultProbeConfig>
    expect(clearedEffort.probes?.[0].reasoning_effort).toBeUndefined()
    expect('reasoning_effort' in (clearedEffort.probes?.[0] ?? {})).toBe(false)
    await wrapper.get('[data-testid="probe-prompt-0"]').setValue('Return True')
    const emitted = wrapper.emitted('update:config')!.at(-1)![0] as ReturnType<typeof defaultProbeConfig>
    expect(emitted.probes?.[0].prompt).toBe('Return True')
    await wrapper.get('[data-testid="add-probe"]').trigger('click')
    const added = wrapper.emitted('update:config')!.at(-1)![0] as ReturnType<typeof defaultProbeConfig>
    expect(added.probes).toHaveLength(2)
    wrapper.unmount()
  })

  it('validates probe prompts, output token limits, reasoning_effort, match modes and stop rules', () => {
    const cfg = defaultProbeConfig()
    expect(isProbePolicyValid(cfg)).toBe(false)
    cfg.probes = [{ prompt: 'q', expect: 'True', match: 'equals', max_output_tokens: 16, weight: 1, critical: true }]
    expect(isProbePolicyValid(cfg)).toBe(true)
    cfg.probes[0].max_output_tokens = 65
    expect(isProbePolicyValid(cfg)).toBe(true)
    cfg.probes[0].max_output_tokens = maxProbeOutputTokens
    expect(isProbePolicyValid(cfg)).toBe(true)
    cfg.probes[0].max_output_tokens = maxProbeOutputTokens + 1
    expect(isProbePolicyValid(cfg)).toBe(false)
    cfg.probes[0].max_output_tokens = 0
    expect(isProbePolicyValid(cfg)).toBe(false)
    cfg.probes[0].max_output_tokens = 16
    for (const effort of probeReasoningEfforts) {
      cfg.probes[0].reasoning_effort = effort
      expect(isProbePolicyValid(cfg)).toBe(true)
    }
    cfg.probes[0].reasoning_effort = ''
    expect(isProbePolicyValid(cfg)).toBe(true)
    cfg.probes[0].reasoning_effort = 'ultra' as any
    expect(isProbePolicyValid(cfg)).toBe(false)
    cfg.probes[0].reasoning_effort = undefined
    expect(normalizeProbeReasoningEffort(' X-HIGH ')).toBe('xhigh')
    expect(normalizeProbeReasoningEffort('extra_high')).toBe('xhigh')
    expect(normalizeProbeReasoningEffort('invalid')).toBe('')
    cfg.stop_condition = { match: 'any', expected_model: '', rules: [{ type: 'probe_failed', min_failed: 2 }] }
    expect(isProbePolicyValid(cfg)).toBe(false)
    cfg.probes.push({ ...cfg.probes[0], prompt: 'q2' })
    expect(isProbePolicyValid(cfg)).toBe(true)
    cfg.probes[1].match = 'regex'
    cfg.probes[1].expect = '(?i)tibo'
    expect(isProbePolicyValid(cfg)).toBe(true)
    cfg.probes[1].expect = ''
    expect(isProbePolicyValid(cfg)).toBe(false)
    cfg.stop_condition = { match: 'any', expected_model: '', rules: [{ type: 'total_score_below', threshold: 80 }] }
    expect(isProbePolicyValid({ ...cfg, probes: [{ prompt: 'q', expect: 'True', match: 'equals' }] })).toBe(true)
    expect(isProbePolicyValid({ ...cfg, probes: [{ prompt: 'q', expect: '中'.repeat(200), match: 'equals' }] })).toBe(false)
    expect(isProbePolicyValid({ ...cfg, probes: [{ prompt: '中'.repeat(1400), expect: 'True', match: 'equals' }] })).toBe(false)
  })

  it('canonicalizes regex patterns, reasoning_effort and probe defaults', () => {
    const cfg = completeProbeConfig({ probes: [{ prompt: 'q', expect: 'regex', pattern: '(?i)tibo', match: 'regex' }] })
    expect(cfg.probes?.[0].expect).toBe('(?i)tibo')
    expect(cfg.probes?.[0].critical).toBe(true)
    expect(cfg.probes?.[0].max_output_tokens).toBe(16)
    expect(cfg.probes?.[0].reasoning_effort).toBeUndefined()
    expect(cfg.stop_condition?.rules).toEqual([{ type: 'probe_failed', min_failed: 1 }])
    const explicit = completeProbeConfig({ probes: [{ prompt: 'q', expect: 'True', pattern: 'tibo', match: 'regex', reasoning_effort: ' X-HIGH ' as any, max_output_tokens: 1024 }] })
    expect(explicit.probes?.[0].expect).toBe('tibo')
    expect(explicit.probes?.[0].reasoning_effort).toBe('xhigh')
    expect(explicit.probes?.[0].max_output_tokens).toBe(1024)
    const blankEffort = completeProbeConfig({ probes: [{ prompt: 'q', expect: 'True', match: 'equals', reasoning_effort: '' }] })
    expect(blankEffort.probes?.[0].reasoning_effort).toBeUndefined()
    expect('reasoning_effort' in (blankEffort.probes?.[0] ?? {})).toBe(false)
  })

  it('edits probe stop condition failure thresholds', async () => {
    const wrapper = mount(ChanshuiStopConditions, {
      props: { modelValue: defaultProbeConfig().stop_condition, model: 'gpt-test', mode: 'probe', probeCount: 2, testIdPrefix: 'probe' },
      global: { stubs: { Select: true } },
    })
    expect(wrapper.findAllComponents(Select)[1].props('options')).toHaveLength(2)
    await wrapper.get('[data-testid="probe-min-failed"]').setValue('2')
    const latest = wrapper.emitted('update:modelValue')!.at(-1)![0] as ChanshuiStopCondition
    expect(latest.rules).toEqual([{ type: 'probe_failed', min_failed: 2 }])
    wrapper.unmount()
  })

  it('normalizes malformed probe report entries and tolerates provider-only reports', () => {
    const malformed = parseProbeReport(JSON.stringify({ provider: 'probe', probes: {}, verdict: 'bad', decision: null }))
    expect(malformed).not.toBeNull()
    expect(malformed?.probes).toEqual([])
    expect(malformed?.verdict).toBeUndefined()
    expect(malformed?.decision).toBeUndefined()
    const filtered = parseProbeReport(JSON.stringify({ provider: 'probe', probes: [null, 3, { id: 'a' }] }))
    expect(filtered?.probes).toEqual([{ id: 'a' }])
    const wrapper = mount(ProbeAuditReport, { props: { report: malformed! } })
    expect(wrapper.get('[data-testid="probe-total"]').text()).toBe('— / 100')
    expect(wrapper.findAll('[data-testid="probe-result"]')).toHaveLength(0)
    wrapper.unmount()
  })

  it('renders probe report entries and incomplete scores', () => {
    const wrapper = mount(ProbeAuditReport, { props: { report: {
      provider: 'probe', model: 'gpt-test',
      probes: [{ id: 'tibo', status: 'pass', output: 'True', latency_ms: 12 }, { id: 'lead', status: 'error', error: 'probe request failed' }],
      verdict: { total: { score: null, max: 100, complete: false } },
      decision: { status: 'unknown', reason: '检测证据不足，保持当前调度状态' },
    } } })
    expect(wrapper.get('[data-testid="probe-total"]').text()).toBe('— / 100')
    expect(wrapper.text()).toContain('admin.scheduledTests.probeIncomplete')
    expect(wrapper.text()).toContain('True')
    expect(wrapper.text()).toContain('probe request failed')
    wrapper.unmount()
  })
})
