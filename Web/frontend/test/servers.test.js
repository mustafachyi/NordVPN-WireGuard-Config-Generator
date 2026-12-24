import { expect, test } from 'bun:test'
import { nextTick } from 'vue'
import { validateCatalog } from '../../shared/catalog'
import { useServers } from '../src/composables/useServers.js'
import { api } from '../src/services/apiService.js'

const firstKey = 'A'.repeat(43)
const secondKey = 'B'.repeat(43)
const catalog = (...cities) => [
  firstKey + secondKey,
  [['United_Kingdom', 'gb', cities]],
]

test('packed bounds and exception references are checked even without a visitor', () => {
  for (const city of [
    ['City', 0, 1],
    ['City', 2, 1, 128, 1],
    ['City', 0, 32, 128, 1],
    ['City', 0, 1, 128],
    ['City', 0, 1, 101, 1],
    ['City', 0, 1, 128, -1],
    ['City', 0, 1, 128, 0xffffffff, 128, 1],
    ['City', 0, 1, 0x80000000, 1],
    ['City', 0, 1, -129, 1, [[1]]],
    ['City', 0, 1, -128, 1],
    ['City', 0, 1, -128, 1, [[1, 2]]],
    ['City', 0, 1, -128, 1, [[1, 1, 32]]],
    ['City', 0, 1, -128, 1, [[1, 1, 1, 'bad\nhost']]],
    ['City', 0, 1, -128, 1, [[1, 1, 1, '', '/bad']]],
    ['City', 0, 1, -128, 1, [[1], [2]]],
    ['City', 0, 1, -128, 1, 128, 1, [[Number.MAX_SAFE_INTEGER]]],
  ]) {
    expect(() => validateCatalog(catalog(city))).toThrow()
  }
  expect(() => validateCatalog([firstKey, []])).toThrow()
  expect(() => validateCatalog([firstKey + 'B', [['Country', 'gb', [['City', 0, 1, 128, 1]]]]])).toThrow()
})

test('catalog browsing preserves identities, stable ties, group rules and pagination', async () => {
  const originalGetServers = api.getServers
  const originalWindow = globalThis.window
  globalThis.window = { scrollTo() {} }
  const servers = useServers()

  try {
    api.getServers = async () => catalog(
      ['York', 0, 1, 128, 0xffffffff, -28, -0xffffffff, -128, 1, 128, 1, [
        [1, 1, 5, 'example.org', '_1'],
        ['uk007'],
      ]],
      ['London', 1, 2, 128, 5],
      ['Oxford', 0, 4, ...Array.from({ length: 25 }, () => [128, 1]).flat()],
    )
    await servers.initialize()
    expect(servers.error.value).toBe('')
    expect(servers.serverCount.value).toBe(30)
    expect(servers.visibleServers.value).toHaveLength(24)
    servers.loadMore()
    expect(servers.visibleServers.value).toHaveLength(30)

    const rows = servers.filteredServers.value
    const duplicates = rows.filter(server => server.fileName === 'uk1.conf')
    expect(new Set(duplicates.map(server => server.id)).size).toBe(3)
    expect(duplicates.map(server => server.city)).toEqual(['York', 'London', 'Oxford'])
    expect(duplicates[0].ip).toBe('255.255.255.255')
    expect(rows.find(server => server.fileName === 'uk1_1.conf')).toMatchObject({
      endpoint: 'example.org',
      ip: '0.0.0.0',
      load: 100,
      groupMask: 5,
      publicKey: secondKey + '=',
      displayName: 'United Kingdom 1 (1)',
    })
    expect(rows.find(server => server.fileName === 'uk007.conf').endpoint).toBe('uk007.nordvpn.com')
    expect(rows.find(server => server.city === 'York' && server.fileName === 'uk2.conf').ip).toBe('0.0.0.2')

    servers.toggleSort('load')
    servers.toggleSort('load')
    await nextTick()
    expect(servers.visibleServers.value).toHaveLength(24)
    expect(servers.visibleServers.value[0].load).toBe(100)
    expect(servers.filteredServers.value.filter(server => server.fileName === 'uk1.conf')
      .map(server => server.city)).toEqual(['York', 'London', 'Oxford'])

    servers.selectedCountry.value = 'United_Kingdom'
    servers.selectedGroup.value = 1
    await nextTick()
    expect(servers.selectedCity.value).toBe('York')
    expect(servers.serverCount.value).toBe(3)
    servers.selectedGroup.value = 2
    await nextTick()
    expect(servers.selectedCity.value).toBe('London')
    expect(servers.serverCount.value).toBe(1)
    servers.selectedGroup.value = 8
    await nextTick()
    expect(servers.availableCountries.value).toEqual([])
    expect(servers.selectedCountry.value).toBe('')
    expect(servers.selectedCity.value).toBe('')
  } finally {
    servers.selectedGroup.value = ''
    servers.selectedCountry.value = ''
    servers.selectedCity.value = ''
    servers.toggleSort('name')
    await nextTick()
    api.getServers = originalGetServers
    if (originalWindow === undefined) delete globalThis.window
    else globalThis.window = originalWindow
  }
})
