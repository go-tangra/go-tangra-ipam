// The create-address drawer: checked suggestions, pick one, save.
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import Picker from '@/views/addresses/picker.vue'
import { createAddressSchema } from '@/schemas'

type Call = { url: string; init: RequestInit }
let calls: Call[]
function serve(handler: (url: string, init: RequestInit) => [number, unknown]) {
  calls = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit = {}) => {
    calls.push({ url, init })
    const [status, body] = handler(url, init)
    return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
  }))
}
const free = (address: string) => ({ address, ping: 'free', ports: 'free' })
const page = (...addresses: unknown[]): [number, unknown] => [200, { suggestions: [], addresses, total_unallocated: 250 }]
const skip = (url: string) => new URL(url, 'https://x').searchParams.get('skip')
const suggests = () => calls.filter((c) => c.url.includes('/suggest'))
const posts = () => calls.filter((c) => c.init.method === 'POST')
const el = <T extends HTMLElement>(sel: string) => document.body.querySelector<T>(sel)!
const click = async (sel: string) => { el(sel).click(); await flushPromises() }
async function open(canCreate = true) {
  const w = mount(Picker, { props: { modelValue: true, subnets: [{ title: 'Office', value: 's1' }], devices: [], subnetId: 's1', canCreate }, attachTo: document.body })
  await flushPromises()
  return w
}

describe('address picker', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
    setActivePinia(createPinia())
    document.cookie = '__Host-csrf=tok; Secure; Path=/'
  })

  it('shows check results, picks an address and creates it', async () => {
    serve((_, init) => (init.method === 'POST' ? [201, { id: 'a1' }] : page(free('10.0.0.2'), { address: '10.0.0.3', ping: 'in_use', ports: 'unverified' })))
    const w = await open()
    expect(el('[data-test="suggestion-10.0.0.2"]').textContent).toContain('No ping reply')
    expect(el('[data-test="suggestion-10.0.0.3"]').textContent).toMatch(/Answers ping.*Ports not checked/s)
    expect(el('[data-test="suggest-total"]').textContent).toContain('250')
    await click('[data-test="suggestion-10.0.0.2"]')
    expect(el('[data-test="suggestion-10.0.0.2"]').getAttribute('aria-pressed')).toBe('true')
    expect(el<HTMLInputElement>('input[data-field=address]').value).toBe('10.0.0.2')
    await click('[data-test="address-create"]')
    expect(posts()[0]!.url).toBe('/api/ipam/v1/ip-addresses')
    expect(JSON.parse(String(posts()[0]!.init.body))).toEqual({ subnet_id: 's1', address: '10.0.0.2', status: 'active' })
    expect(w.emitted('update:modelValue')?.at(-1)).toEqual([false])
    w.unmount()
  })

  it('refresh asks for other addresses and starts over after the last one', async () => {
    serve((url) => (skip(url)?.includes('10.0.0.3') ? page() : skip(url) ? page(free('10.0.0.3')) : page(free('10.0.0.2'))))
    const w = await open()
    await click('[data-test="suggest-refresh"]')
    expect(skip(suggests()[1]!.url)).toBe('10.0.0.2')
    expect(el('[data-test="suggestion-10.0.0.3"]')).toBeTruthy()
    await click('[data-test="suggest-refresh"]')
    expect(suggests().map((c) => skip(c.url))).toEqual([null, '10.0.0.2', '10.0.0.2,10.0.0.3', null])
    expect(el('[data-test="suggestion-10.0.0.2"]')).toBeTruthy()
    w.unmount()
  })

  it('an address taken meanwhile keeps the drawer open and proposes others', async () => {
    serve((url, init) => (init.method === 'POST' ? [409, { reason: 'conflict' }] : skip(url) ? page(free('10.0.0.3')) : page(free('10.0.0.2'))))
    const w = await open()
    await click('[data-test="suggestion-10.0.0.2"]')
    await click('[data-test="address-create"]')
    expect(document.body.textContent).toContain('just taken')
    expect(el('[data-test="suggestion-10.0.0.3"]')).toBeTruthy()
    expect(w.emitted('update:modelValue')).toBeUndefined()
    w.unmount()
  })

  it('without the create permission it only lists', async () => {
    serve(() => page(free('10.0.0.2')))
    const w = await open(false)
    expect(el('[data-test="suggestion-10.0.0.2"]').tagName).toBe('DIV')
    expect(el('[data-test="address-create"]')).toBeNull()
    expect(el('input[data-field=address]')).toBeNull()
    w.unmount()
  })

  it('validates the address and the MAC', () => {
    const base = { subnet_id: 's1', address: '10.0.0.2', status: 'reserved' }
    expect(createAddressSchema.safeParse(base).success).toBe(true)
    expect(createAddressSchema.safeParse({ ...base, address: 'fd00::5', mac_address: '001a.2b3c.4d5e' }).success).toBe(true)
    expect(createAddressSchema.safeParse({ ...base, address: '10.0.0.300' }).success).toBe(false)
    expect(createAddressSchema.safeParse({ ...base, mac_address: '00:1a' }).success).toBe(false)
  })
})
