import { mount } from '@vue/test-utils'
import { it, expect, vi } from 'vitest'

import { RuleType, RuleAction } from '@/enums/kernel'
import {
  logicalSummary,
  parseLogical,
  serializeLogical,
  startLogical,
  type LogicalContext,
} from '@/utils/logicalRules'

import LogicalRuleEditor from '../LogicalRuleEditor.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (k: string) => k }) }))
vi.mock('@/utils/others', () => ({ deepAssign: Object.assign }))
const context: LogicalContext = {
  section: 'route',
  inbounds: [{ label: 'work', value: 'in-0' }],
  ruleSets: [{ id: 'rs-0', tag: 'media' }],
}
const input =
  '{"type":"logical","mode":"and","rules":[{"inbound":["work"]},{"rule_set":"media","invert":false},{"port":[443,443]},{"network":"tcp"},{"domain_suffix":["internal.example.test"],"invert":true}]}'
const rule = {
  id: 'r',
  enable: true,
  type: RuleType.Inline,
  payload: input,
  action: RuleAction.Route,
  outbound: 'v',
  invert: true,
} as App.Rule
const options = {
  props: { rule, context, servers: [], outbounds: [{ value: 'v', label: 'video' }] },
  global: {
    stubs: { Button: { template: '<button><slot/></button>' }, Radio: true, CodeEditor: true },
  },
}

it('maps IDs without changing value shapes and preserves the original text when untouched', async () => {
  const draft = parseLogical(input, context)!
  expect(draft.rules[0]!.values).toEqual(['in-0'])
  expect(draft.rules[1]!.values).toEqual(['rs-0'])
  expect(serializeLogical(draft, context)).toEqual(JSON.parse(input))
  const wrapper = mount(LogicalRuleEditor, options)
  expect(wrapper.vm.validated()).toBe(input)
  expect(wrapper.findAll('fieldset')).toHaveLength(5)
  expect(JSON.parse(wrapper.get('pre').text())).toMatchObject({
    action: 'route',
    outbound: 'video',
    invert: true,
  })
  await wrapper.findAll('fieldset')[1]!.get('input[type=checkbox]').setValue(true)
  expect(JSON.parse(wrapper.vm.validated()!).rules[1].invert).toBe(true)
  await wrapper.findAll('fieldset')[2]!.get('input[inputmode]').setValue('65536')
  expect(wrapper.vm.validated()).toBeUndefined()
  expect(wrapper.get('[role=alert]').text()).toBe('logicalRules.invalidPort')
  const field = wrapper.findAll('fieldset')[2]!
  await field.get('input[type=checkbox]').setValue(true)
  await field.get('select').setValue('domain')
  expect(wrapper.get('[role=alert]').text()).toBe('logicalRules.invalid')
  await field.get('input[inputmode]').setValue('test.example')
  expect(JSON.parse(wrapper.vm.validated()!).rules[2]).toEqual({
    domain: 'test.example',
    invert: true,
  })
  expect(rule.payload).toBe(input)
})
it('retains unsupported combinations as raw JSON', () => {
  for (const child of [
    { port: 0 },
    { port: 65536 },
    { port: 1.2 },
    { port: '80' },
    { inbound: 'unknown' },
    { domain: 'd', invert: 1 },
    { domain: 'd', network: 'tcp' },
    { domain: 'd', action: 'route' },
    { future: 1 },
    { type: 'logical', mode: 'and', rules: [{ inbound: 'work' }] },
  ]) {
    const text = JSON.stringify({ type: 'logical', mode: 'and', rules: [child] })
    expect(parseLogical(text, context)).toBeUndefined()
  }
  expect(parseLogical(input, { ...context, section: 'dns' })).toBeUndefined()
  expect(() => serializeLogical({ mode: 'or', rules: [] }, context)).toThrow('emptyGroup')
  expect(() =>
    serializeLogical(
      { mode: 'and', rules: [{ field: 'port', array: true, values: ['-1'] }] },
      context,
    ),
  ).toThrow('rules[0].port')
  expect(startLogical({ ...rule, type: RuleType.RuleSet, payload: 'rs-0' }, context)).toContain(
    'media',
  )
})

it('does not hide unknown fields or nested conditions in the list summary', () => {
  for (const row of [
    { domain: 'd', network: 'tcp' },
    { future: 1 },
    { type: 'logical', mode: 'and', rules: [] },
  ]) {
    expect(
      logicalSummary(JSON.stringify({ type: 'logical', mode: 'and', rules: [row] }), (key) => key),
    ).toBe('logicalRules.jsonOnly')
  }
})

it('explains reserved outer fields without rewriting raw input', () => {
  const payload = JSON.stringify({ ...JSON.parse(input), invert: false, action: 'reject' })
  const wrapper = mount(LogicalRuleEditor, {
    ...options,
    props: { ...options.props, rule: { ...rule, payload } },
  })
  expect(wrapper.get('[role=status]').text()).toContain('logicalRules.outerFields')
  expect(JSON.parse(wrapper.get('pre').text())).toMatchObject({
    invert: true,
    action: 'route',
    outbound: 'video',
  })
  expect(wrapper.vm.validated()).toBe(payload)
})
