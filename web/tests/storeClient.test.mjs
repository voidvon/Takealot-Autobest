import assert from 'node:assert/strict'
import { test } from 'node:test'
import { api } from '../src/api/client.ts'

test('list and create are global, detail and edits use the intended shop', async t => {
  const calls = []
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    calls.push([url, init.method ?? 'GET', init.headers['X-Store-Id']])
    return Response.json({ success: true })
  })
  await api.getStores()
  await api.createStore({ name: 'Cape Home' })
  await api.getStoreDetail('a')
  await api.updateStore({ id: 'b', group: '家居' })
  await api.syncStoreName('a')
  assert.deepEqual(calls, [
    ['/api/stores', 'GET', undefined],
    ['/api/stores', 'POST', undefined],
    ['/api/stores/detail', 'GET', 'a'],
    ['/api/stores', 'PUT', 'b'],
    ['/api/stores/sync', 'POST', 'a'],
  ])
})
