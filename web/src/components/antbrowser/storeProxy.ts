import type { Store, StorePatch } from '../../types'

// The edit form can outlive another window's route change. Never submit
// unedited connection settings along with a name or interval change.
export function storeEditPatch(original: Store, draft: Partial<Store>): StorePatch {
  const patch: StorePatch = { id: original.id }
  for (const key of Object.keys(draft) as (keyof Store)[]) {
    if (key === 'id' || draft[key] === undefined || draft[key] === original[key]) continue
    if (key === 'proxy_url' && draft[key] === (original.proxy_url ?? '')) continue
    Object.assign(patch, { [key]: draft[key] })
  }
  if (patch.proxy_url !== undefined || patch.proxy_node_id !== undefined) {
    patch.expected_proxy = {
      proxy_node_id: original.proxy_node_id ?? '',
      proxy_url: original.proxy_url ?? '',
      has_manual_proxy: !!original.proxy_url?.trim(),
    }
  }
  return patch
}

export function describeStoreProxy(store: Pick<Store, 'proxy_node_id' | 'proxy_url'>, statusLabel?: string) {
  const node = store.proxy_node_id?.trim()
  const manual = store.proxy_url?.trim()
  if (node && node !== '__direct__') {
    if (statusLabel === '代理节点已移除') {
      return { label: statusLabel, description: '请在管理中心重新选择代理节点，当前店铺无法使用原节点。' }
    }
    return { label: statusLabel || '代理池节点', description: '本店铺使用代理池中选定的节点。' }
  }
  if (manual && manual !== '__direct__' && manual.toLowerCase() !== 'direct://') {
    return { label: '手动代理', description: '本店铺使用店铺设置中填写的独立代理。' }
  }
  return { label: '直连', description: '本店铺使用本机网络直连。' }
}
