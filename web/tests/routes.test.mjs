import assert from 'node:assert/strict'
import { test } from 'node:test'
import { workspaceHash, workspaceRoute } from '../src/lib/routes.ts'

test('home and malformed routes do not select a store', () => {
  for (const hash of ['', '#/', '#/dashboard', '#/stores/all/dashboard', '#/stores/%/dashboard', '#/stores//settings']) {
    assert.equal(workspaceRoute(hash), null)
  }
})

test('workspace routes preserve store ID and distinguish cross-store overview', () => {
  for (const id of ['default', 'store_AbCd', 'store/7', 'all']) {
    assert.deepEqual(workspaceRoute(workspaceHash(id, 'sales')), { id, tab: 'sales' })
  }
  assert.equal(workspaceHash('all'), '#/overview/dashboard')
})
