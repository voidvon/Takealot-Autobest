import assert from 'node:assert/strict'
import { test } from 'node:test'
import { api, createWorkspaceApi } from '../src/api/client.ts'
import { workspaceHash, workspaceRoute } from '../src/lib/routes.ts'

function workspace(id) {
  const controller = new AbortController()
  return { client: createWorkspaceApi(id, controller.signal), leave: () => controller.abort() }
}

function observe(t) {
  const calls = []
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    calls.push({ url, id: init.headers['X-Store-Id'], body: init.body && JSON.parse(init.body) })
    return Response.json({ success: true })
  })
  return calls
}

test('each workspace binds its own reads, writes and task controls', async t => {
  const calls = observe(t)
  const a = workspace('a').client
  const b = workspace('b').client
  await a.getOffers()
  await b.getOfficialSalesOrders()
  await a.updateConfig({ interval_minutes: 7 })
  await b.updateStore({ id: 'b', is_active: true })
  await a.getRepriceStatus()
  await b.pauseReprice()
  await a.updateShipmentStatus(17, 'confirmed')
  await b.getOfficialBatchList()
  await a.startFollowBatch([])
  await api.getStores()
  await api.getAccountStatus()
  assert.deepEqual(calls.map(c => c.id), ['a','b','a','b','a','b','a','b','a',undefined,undefined])
  assert.throws(() => a.updateStore({ id: 'b' }))
  assert.throws(() => a.updateOfficialOffer(7, {}, 'b'))
  assert.throws(() => workspace(''))
  assert.equal(calls.length, 11)
})

test('late response bodies and chained writes are discarded after A → B → A', async t => {
  const a = workspace('a')
  const calls = []
  let finish
  const response = new Promise(resolve => { finish = resolve })
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    calls.push(init.headers['X-Store-Id'])
    return { ok: true, json: () => calls.length === 1 ? response : { source: 'current' } }
  })
  const old = a.client.getOffers().then(() => a.client.saveTargets([], []))
  await Promise.resolve()
  a.leave()
  const b = workspace('b')
  await b.client.getOffers()
  b.leave()
  const current = workspace('a')
  assert.deepEqual(await current.client.getOffers(), { source: 'current' })
  finish({ source: 'obsolete' })
  await assert.rejects(old, { name: 'AbortError' })
  await assert.rejects(a.client.updateShipmentStatus(3, 'shipped'), { name: 'AbortError' })
  assert.deepEqual(calls, ['a', 'b', 'a'])
})

test('overview never uses a single-store route without a row owner', async t => {
  const calls = observe(t)
  const { client } = workspace('all')
  assert.throws(() => client.startReprice())
  assert.throws(() => client.getOfficialCustomerInvoices(79))
  assert.throws(() => client.saveTargets([{ key: 'sku' }], []))
  assert.throws(() => client.updateOfficialOffer(7, {}))
  await client.getOffers()
  const baseline = [
    { key: 'sku', store_id: 'b', selected: true, min_price: 50, max_price: 180 },
    { key: 'sku', store_id: 'a', selected: false, min_price: 10, max_price: 20 },
  ]
  await client.saveTargets([
    { key: 'sku', store_id: 'a', min_price: 12 },
    { key: 'sku', store_id: 'b', min_price: 72 },
  ], baseline)
  await client.updateOfficialOffer(7, { min_price: 29 }, 'b')
  await client.getOfficialCustomerInvoices(79, 'a')
  await client.batchReprice('stop')
  assert.deepEqual(calls.map(c => [c.url,c.id]), [
    ['/api/offers', 'all'],
    ['/api/targets/batch', 'all'],
    ['/api/official/offers/update', 'b'],
    ['/api/official/sales/orders/invoices?order_id=79', 'a'],
    ['/api/reprice/stop_all', 'all'],
  ])
  assert.equal(calls[1].body.stores.a.sku.min_price, 12)
  assert.equal(calls[1].body.stores.b.sku.min_price, 72)
  assert.deepEqual(calls[1].body.stores.a.sku.expected, { selected: false, min_price: 10, max_price: 20 })
  assert.deepEqual(calls[1].body.stores.b.sku.expected, { selected: true, min_price: 50, max_price: 180 })
  assert.equal(calls[2].body.store_id, 'b')
})

test('legacy ID round trips through hashes and non-ASCII query parameters', async t => {
  const calls = observe(t)
  const id = '店/甲 #&'
  assert.equal(workspaceRoute(workspaceHash(id)).id, id)
  assert.equal(workspaceRoute('#/stores/%20all/dashboard'), null)
  await workspace(id).client.getOffers(true)
  assert.equal(new URL(calls[0].url, 'http://localhost').searchParams.get('store_id'), id)
})

test('invoice PDF belongs to the selected overview row', async t => {
  const { client } = workspace('all')
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    assert.equal(init.headers['X-Store-Id'], 'b')
    assert.equal(url, '/api/official/sales/orders/invoices?order_id=79&document_id=31')
    return new Response('mock-pdf')
  })
  assert.equal(await (await client.downloadInvoice(79, 31, 'b')).text(), 'mock-pdf')
  await assert.rejects(client.downloadInvoice(79, 31))
  await assert.rejects(workspace('a').client.downloadInvoice(79, 31, 'b'))
})

test('leaving during Excel parsing cancels the upload before sending any data', async t => {
  const calls = observe(t)
  const { client, leave } = workspace('a')
  const previous = globalThis.FileReader
  let finish
  globalThis.FileReader = class {
    readAsDataURL() {
      this.result = 'data:application/octet-stream;base64,AAAA'
      finish = () => this.onload()
    }
  }
  try {
    const pending = client.uploadFollowExcel({ size: 3 })
    leave()
    finish()
    await assert.rejects(pending, { name: 'AbortError' })
    assert.deepEqual(calls, [])
  } finally {
    if (previous === undefined) delete globalThis.FileReader
    else globalThis.FileReader = previous
  }
})

test('variant prices, follow preview and stock batches retain their owner', async t => {
  const calls = observe(t)
  const a = workspace('a')
  const overview = workspace('all').client
  const prices = [{ key: '123/7', min_price: 100, max_price: 250 }]
  await a.client.getAllOfficialOffers()
  await a.client.previewFollowBatch([{ url: 'PLID7' }])
  await a.client.createOfficialBatch([{ offer_id: 123 }], 'batch_leadtime_stock')
  const expected = { selected: true, min_price: 80, max_price: 260 }
  await overview.saveVariantPrices(prices, 'b', [{ key: '123/7', store_id: 'b', ...expected }])
  assert.throws(() => a.client.saveVariantPrices(prices, 'b'))
  assert.throws(() => overview.saveVariantPrices(prices, 'all'))
  assert.throws(() => overview.previewFollowBatch([]))
  assert.throws(() => overview.getAllOfficialOffers())
  a.leave()
  await assert.rejects(a.client.createOfficialBatch([]), { name: 'AbortError' })
  assert.deepEqual(calls.map(({ url, id }) => [url, id]), [
    ['/api/official/offers/all?max_items=10000', 'a'],
    ['/api/follow/preview', 'a'],
    ['/api/official/offers/batch', 'a'],
    ['/api/targets/prices', 'b'],
  ])
  assert.deepEqual(calls[3].body.items, [{ ...prices[0], expected }])
})

test('a selection-only save carries the original floor and rejects a missing baseline', async t => {
  const calls = observe(t)
  const { client } = workspace('a')
  const original = { key: '111/222', store_id: 'a', selected: false, min_price: 100, max_price: 0 }
  const edit = { ...original, selected: true }
  await client.saveTargets([edit], [original])
  assert.deepEqual(calls[0].body[edit.key].expected, { selected: false, min_price: 100, max_price: 0 })
  assert.throws(() => client.saveTargets([edit], []), /刷新列表/)
  assert.throws(() => client.saveVariantPrices([edit], 'a', []), /刷新列表/)
  assert.equal(calls.length, 1)
})

test('ant browser launch, stop and verify enforce single-store scope', async t => {
  const calls = observe(t)
  const a = workspace('a').client
  const overview = workspace('all').client
  assert.throws(() => overview.launchAntBrowser())
  assert.throws(() => overview.stopAntBrowser())
  assert.throws(() => overview.verifyAntBrowser())
  await a.launchAntBrowser('seller')
  await a.verifyAntBrowser()
  await a.stopAntBrowser()
  assert.deepEqual(calls.map(({ url, id }) => [url, id]), [
    ['/api/antbrowser/launch', 'a'],
    ['/api/antbrowser/verify', 'a'],
    ['/api/antbrowser/stop', 'a'],
  ])
  assert.deepEqual(calls[0].body, { target: 'seller' })
})

test('pause and resume send the intended final state for one or all stores', async t => {
  const calls = observe(t)
  const single = workspace('a').client
  const all = workspace('all').client
  await single.pauseReprice()
  await single.pauseReprice(false)
  await all.batchReprice('pause', true)
  await all.batchReprice('pause', false)
  assert.deepEqual(calls.map(c => [c.id, c.body.paused]), [
    ['a', true], ['a', false], ['all', true], ['all', false],
  ])
})
