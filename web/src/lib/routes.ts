import type { TabId } from '../components/layout/Sidebar'

const tabs: TabId[] = ['dashboard', 'repricer', 'catalog', 'sales', 'follow', 'settings']

export function workspaceHash(id: string, tab: TabId = 'dashboard') {
  return id === 'all' ? `#/overview/${tab}` : `#/stores/${encodeURIComponent(id)}/${tab}`
}

export function workspaceRoute(hash: string): { id: string; tab: TabId } | null {
  const match = /^#\/(?:stores\/([^/]+)|overview)\/([^/]+)$/.exec(hash)
  if (!match || !tabs.includes(match[2] as TabId)) return null
  try {
    const id = match[1] ? decodeURIComponent(match[1]) : 'all'
    if (!id || id !== id.trim() || (match[1] && id === 'all')) return null
    return { id, tab: match[2] as TabId }
  } catch {
    return null
  }
}
