import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { formatRelayTOML } from '../src/api/multiRelay'
import MultiRelay from '../src/views/MultiRelay.vue'

describe('Multi-Relay configuration', () => {
  it('copies the displayed TOML with a single relay copy button', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({
      targets: [],
      ports: { udp: 6500, tcp: 6500 },
    }))))
    const copy = vi.fn(async () => {})
    Object.defineProperty(window.navigator, 'clipboard', {
      configurable: true,
      value: { writeText: copy },
    })
    const wrapper = mount(MultiRelay)
    try {
      await flushPromises()
      await wrapper.get('input#multi-relay-host').setValue('relay.example.net')
      const preview = wrapper.get<HTMLTextAreaElement>('textarea#multi-relay-config')
      const text = '[[relays]]\nendpoint = "relay.example.net:6500"\n'
      expect(preview.element.value).toBe(text)
      expect(wrapper.findAll('.relay-copy button')).toHaveLength(1)
      const button = wrapper.get('.relay-copy button')
      expect(button.text()).toBe('Copy [[relays]]')
      await button.trigger('click')
      await flushPromises()
      expect(copy).toHaveBeenCalledWith(text)
      expect(button.text()).toBe('Copied')

      await wrapper.get('input#multi-relay-host').setValue('other.example.net')
      expect(button.text()).toBe('Copy [[relays]]')
    } finally {
      wrapper.unmount()
      Reflect.deleteProperty(window.navigator, 'clipboard')
    }
  })

  it('formats distinct TCP and UDP endpoints and UDP-only relays', () => {
    expect(formatRelayTOML('2001:db8::1', { udp: 6500, tcp: 6501 })).toBe(
      '[[relays]]\nudpAddress = "[2001:db8::1]:6500"\ntcpAddress = "[2001:db8::1]:6501"\n',
    )
    expect(formatRelayTOML('relay.example.net', { udp: 6500 })).toBe(
      '[[relays]]\nudpAddress = "relay.example.net:6500"\n',
    )
  })
})
