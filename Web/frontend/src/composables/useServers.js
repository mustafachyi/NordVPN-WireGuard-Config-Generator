import { computed, shallowRef, watch } from 'vue'
import { api } from '@/services/apiService'
import { formatName } from '@/utils/utils'
import { validateCatalog } from '../../../shared/catalog'

const PAGE_SIZE = 24
const SERVER_GROUPS = [
  { id: 1, name: 'Standard' },
  { id: 2, name: 'P2P' },
  { id: 4, name: 'Dedicated IP' },
  { id: 8, name: 'Onion Over VPN' },
  { id: 16, name: 'Double VPN' },
]

const groupOptions = (locations, group) => {
  const options = []
  for (const location of locations.values()) {
    if (!group || (location.groups & group)) {
      options.push({ id: location.id, name: location.name })
    }
  }
  return options.sort((a, b) => a.name.localeCompare(b.name))
}

function decodeCatalog(payload) {
  const servers = []
  const countries = new Map()

  validateCatalog(payload, (country, code, city) => {
    let region = countries.get(country)
    if (!region) {
      region = { id: country, name: formatName(country), groups: 0, cities: new Map() }
      countries.set(country, region)
    }
    let location = region.cities.get(city)
    if (!location) {
      location = { id: city, name: formatName(city), groups: 0 }
      region.cities.set(city, location)
    }

    const prefix = code === 'gb' ? 'uk' : code
    return ({ identifier, hostname, suffix, publicKey, ip, groupMask, load }) => {
      const base = typeof identifier === 'number' ? `${prefix}${identifier}` : identifier
      const label = suffix && suffix.replaceAll('_', ' ').trim()
      const groups = groupMask & 4 ? 4 : groupMask
      region.groups |= groups
      location.groups |= groups
      servers.push({
        id: servers.length,
        load,
        ip: `${ip >>> 24}.${(ip >>> 16) & 255}.${(ip >>> 8) & 255}.${ip & 255}`,
        publicKey,
        endpoint: hostname || `${base}.nordvpn.com`,
        fileName: `${base}${suffix}.conf`,
        country,
        city,
        displayName: `${region.name} ${identifier}${label ? ` (${label})` : ''}`,
        displayCountry: region.name,
        displayCity: location.name,
        groupMask,
        groups,
      })
    }
  })
  return { servers, countries }
}

let instance = null

export function useServers() {
  if (instance) return instance

  const catalog = shallowRef({ servers: [], countries: new Map() })
  const loading = shallowRef(false)
  const error = shallowRef('')
  const sortField = shallowRef('name')
  const sortOrder = shallowRef('asc')
  const selectedGroup = shallowRef('')
  const selectedCountry = shallowRef('')
  const selectedCity = shallowRef('')
  const visibleLimit = shallowRef(PAGE_SIZE)

  const groupId = computed(() => Number(selectedGroup.value))
  const availableCountries = computed(() => groupOptions(catalog.value.countries, groupId.value))
  const availableCities = computed(() => {
    const country = catalog.value.countries.get(selectedCountry.value)
    return country ? groupOptions(country.cities, groupId.value) : []
  })

  watch(availableCountries, countries => {
    if (
      selectedCountry.value
      && !countries.some(country => country.id === selectedCountry.value)
    ) {
      selectedCountry.value = ''
    }
  })

  watch(availableCities, cities => {
    if (cities.length === 1) {
      selectedCity.value = cities[0].id
    } else if (
      selectedCity.value
      && !cities.some(city => city.id === selectedCity.value)
    ) {
      selectedCity.value = ''
    }
  })

  const sortedLists = direction => {
    const byName = computed(() => catalog.value.servers.slice().sort(
      (a, b) => a.displayName.localeCompare(b.displayName) * direction,
    ))
    const byLoad = computed(() => byName.value.slice().sort(
      (a, b) => (a.load - b.load) * direction,
    ))
    return { name: byName, load: byLoad }
  }

  const orders = { asc: sortedLists(1), desc: sortedLists(-1) }
  const filteredServers = computed(() => {
    const group = groupId.value
    const country = selectedCountry.value
    const city = selectedCity.value
    const servers = orders[sortOrder.value][sortField.value].value
    if (!group && !country && !city) return servers
    return servers.filter(server =>
      (!group || (server.groups & group))
      && (!country || server.country === country)
      && (!city || server.city === city)
    )
  })

  const visibleServers = computed(() => filteredServers.value.slice(0, visibleLimit.value))
  const serverCount = computed(() => filteredServers.value.length)
  const selectedGroupName = computed(() =>
    SERVER_GROUPS.find(group => group.id === groupId.value)?.name || ''
  )

  const resetVisibleServers = () => {
    visibleLimit.value = PAGE_SIZE
    window.scrollTo(0, 0)
  }

  watch(
    [selectedGroup, selectedCountry, selectedCity, sortField, sortOrder],
    resetVisibleServers,
  )

  const initialize = async () => {
    loading.value = true
    error.value = ''

    try {
      catalog.value = decodeCatalog(await api.getServers())
    } catch (initializationError) {
      error.value = initializationError.message || 'Failed to load servers'
      console.error(initializationError)
    } finally {
      loading.value = false
    }
  }

  instance = {
    filteredServers,
    visibleServers,
    loading,
    error,
    sortField,
    sortOrder,
    selectedGroup,
    selectedCountry,
    selectedCity,
    serverGroups: SERVER_GROUPS,
    availableCountries,
    availableCities,
    serverCount,
    selectedGroupName,
    loadMore: () => {
      if (!loading.value && visibleLimit.value < serverCount.value) {
        visibleLimit.value += PAGE_SIZE
      }
    },
    toggleSort: field => {
      if (sortField.value === field) {
        sortOrder.value = sortOrder.value === 'asc' ? 'desc' : 'asc'
      } else {
        sortField.value = field
        sortOrder.value = 'asc'
      }
    },
    initialize,
  }

  return instance
}
