import assert from 'node:assert/strict'
import { test } from 'node:test'
import { filterStores } from '../src/components/management/storeFilters.ts'

const stores = [
  { name: 'Cape Home', group: '家居', api_configured: true, status: { is_running: true, is_paused: false } },
  { name: 'Kora', group: '家居', api_configured: true, status: { is_running: true, is_paused: true } },
  { name: 'Tech', group: '', api_configured: false, status: { is_running: false, is_paused: false } },
]

test('search accepts alias, group, surrounding spaces and empty data', () => {
  assert.deepEqual(filterStores(stores, 'all', '  cAPe '), [stores[0]])
  assert.deepEqual(filterStores(stores, 'all', '家居'), stores.slice(0, 2))
  assert.deepEqual(filterStores(stores, 'all', 'missing'), [])
  assert.deepEqual(filterStores([], 'all', ''), [])
})

test('status and search intersect, preserving order and separating paused tasks', () => {
  assert.deepEqual(filterStores(stores, 'running', '家居'), [stores[0]])
  assert.deepEqual(filterStores(stores, 'paused', ''), [stores[1]])
  assert.deepEqual(filterStores(stores, 'stopped', ''), [stores[2]])
  assert.deepEqual(filterStores(stores, 'pending', '家居'), [])
  assert.deepEqual(filterStores(stores, 'configured', ''), stores.slice(0, 2))
})
