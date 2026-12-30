import assert from 'node:assert/strict'
import { test } from 'node:test'
import { describeStoreProxy, storeEditPatch } from '../src/components/antbrowser/storeProxy.ts'

test('renaming or changing the interval never resubmits old connection settings', () => {
  const store = { id: 'branch', name: 'Before', interval_minutes: 5, authorization: 'fixture' }
  assert.deepEqual(storeEditPatch(store, { ...store, name: 'After', proxy_url: '' }), { id: 'branch', name: 'After' })
  const manual = { ...store, proxy_url: 'http://localhost:8000' }
  assert.deepEqual(storeEditPatch(manual, { ...manual, interval_minutes: 10 }), { id: 'branch', interval_minutes: 10 })
  assert.deepEqual(storeEditPatch(manual, { proxy_url: '' }), {
    id: 'branch', proxy_url: '',
    expected_proxy: { proxy_url: manual.proxy_url, proxy_node_id: '', has_manual_proxy: true },
  })
})

test('node labels and descriptions agree with the assigned proxy even without a manual URL', () => {
  for (const proxy_url of ['', 'http://localhost:8000']) {
    const store = { proxy_node_id: 'node_1', proxy_url }
    const proxy = describeStoreProxy(store, 'Cape Town (HTTP)')
    assert.equal(proxy.label, 'Cape Town (HTTP)')
    assert.match(proxy.description, /代理池/)
    assert.doesNotMatch(proxy.description, /直连/)
    assert.equal(describeStoreProxy(store).label, '代理池节点')
    assert.match(describeStoreProxy(store, '代理节点已移除').description, /重新选择/)
  }
})

test('manual and explicit direct store modes render consistently', () => {
  for (const proxy_url of [undefined, '', ' Direct:// ', '__direct__']) {
    assert.equal(describeStoreProxy({ proxy_url }).label, '直连')
  }
  assert.equal(describeStoreProxy({ proxy_url: 'http://localhost:8000' }).label, '手动代理')
})
