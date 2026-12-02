import { expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { THUMB_LARGE, THUMB_SMALL } from '../bridge'
import LibraryThumb from './LibraryThumb.vue'

it('offers a retry for an unavailable thumbnail and resets for a reused tile', async () => {
  const wrapper = mount(LibraryThumb, { props: { id: 1, thumb: 2 } })
  await wrapper.get('img').trigger('error')
  expect(wrapper.get('[role="status"]').text()).toContain('Thumbnail unavailable')
  await wrapper.get('button').trigger('click')
  expect(wrapper.get('img').attributes('src')).toContain('retry=1')
  await wrapper.get('img').trigger('error')
  await wrapper.setProps({ id: 3 })
  expect(wrapper.get('img').attributes('src')).toBe('/media/thumb/3/256?v=2')
  wrapper.unmount()
})

it('shows the large thumbnail where the small one would be spread thin', async () => {
  const wrapper = mount(LibraryThumb, { props: { id: 1, thumb: 2, size: THUMB_LARGE } })
  const image = wrapper.get('img').element
  expect(wrapper.get('img').attributes('src')).toBe('/media/thumb/1/1024?v=2')
  await wrapper.setProps({ size: THUMB_SMALL })
  // The same element, so the picture shown stays until the other has loaded.
  expect(wrapper.get('img').element).toBe(image)
  expect(wrapper.get('img').attributes('src')).toBe('/media/thumb/1/256?v=2')
  wrapper.unmount()
})
