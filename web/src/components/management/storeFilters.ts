import type { StoreSummary } from '../../types'

export const storeFilters = {
  all: { label: '全部店铺', matches: (_: StoreSummary) => true },
  running: { label: '跟价运行中', matches: (s: StoreSummary) => s.status.is_running && !s.status.is_paused },
  pending: { label: 'API 待配置', matches: (s: StoreSummary) => !s.api_configured },
  configured: { label: 'API 已配置', matches: (s: StoreSummary) => s.api_configured },
  paused: { label: '跟价已暂停', matches: (s: StoreSummary) => s.status.is_running && s.status.is_paused },
  stopped: { label: '跟价已停止', matches: (s: StoreSummary) => !s.status.is_running },
}

export type StoreFilter = keyof typeof storeFilters

export function filterStores(stores: StoreSummary[], filter: StoreFilter, search: string) {
  const term = search.trim().toLowerCase()
  return stores.filter(store => storeFilters[filter].matches(store) &&
    [store.name, store.group].some(value => value.toLowerCase().includes(term)))
}
