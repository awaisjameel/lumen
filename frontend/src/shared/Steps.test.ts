import { expect, it } from 'vitest'
import { t } from './i18n'
import Steps from './Steps.vue'
import { mountInApp } from './testing'

it('marks the stages done and the one the job is at', () => {
  const wrapper = mountInApp(Steps, {
    props: {
      label: t('organise.steps'),
      steps: ['organise.step.build', 'organise.step.preview', 'organise.step.finish'],
      current: 1,
    },
  })
  const steps = wrapper.findAll('li')
  expect(steps.map((step) => step.classes('complete'))).toEqual([true, false, false])
  expect(steps.map((step) => step.attributes('aria-current'))).toEqual([undefined, 'step', undefined])
  expect(steps[1]?.text()).toContain(t('organise.step.preview'))
})
