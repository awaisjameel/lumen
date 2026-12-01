import { flushPromises } from '@vue/test-utils'
import { defineComponent, h, ref } from 'vue'
import { expect, it, vi } from 'vitest'
import { mountInApp } from '../testing'
import NavDropdownMenu from './NavDropdownMenu.vue'

it('opens a controlled dropdown and closes it again after a selection', async () => {
  const open = ref(false)
  const select = vi.fn()
  const Host = defineComponent({
    setup: () => () =>
      h(
        NavDropdownMenu,
        {
          open: open.value,
          'onUpdate:open': (value: boolean) => {
            open.value = value
          },
          portal: false,
          items: [{ label: 'Actual size', onSelect: select }],
        },
        { default: () => h('button', 'Zoom level') },
      ),
  })
  const wrapper = mountInApp(Host)
  try {
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(open.value).toBe(true)
    expect(wrapper.get('button').attributes('aria-expanded')).toBe('true')
    await wrapper.get('[role="menuitem"]').trigger('click')
    await flushPromises()
    expect(select).toHaveBeenCalledOnce()
    expect(open.value).toBe(false)
  } finally {
    wrapper.unmount()
  }
})
