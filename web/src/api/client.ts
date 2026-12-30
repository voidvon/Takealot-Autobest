import type {
  SystemConfig,
  Store,
  StorePatch,
  StoreSummary,
  OfferViewModel,
  EngineStatus,
  LogEntry,
  OfficialOffersResponse,
  SalesResponse,
  SalesSummaryItem,
  SalesOrdersResponse,
  InvoiceDocument,
  StockCounts,
  StockHealthStats,
  FollowItem,
  FollowVariant,
  FollowPreviewError,
  VariantPriceConfig,
  TargetConfig,
  TargetSnapshot,
  AccountStatus,
  UpdateInfo,
  UpdateProgress,
  AntBrowserConfig,
  AntBrowserConfigPatch,
  AntBrowserKernelStatus,
  AntBrowserTestResult,
  AntBrowserStatusSnapshot,
  AntBrowserLaunchResult,
  AntBrowserLaunchTarget,
  StoreIPCheckResult,
  ProxyPoolStatus,
  SingBoxKernelStatus,
  ProxyImportResult,
  ProxyNodeTestResult,
} from '../types'

async function fetchResponse(url: string, options?: RequestInit, storeId?: string) {
  const signal = options?.signal
  signal?.throwIfAborted()
  const customHeaders: Record<string, string> = {}
  if (storeId) {
    // Legacy IDs may contain characters outside the HTTP header byte range.
    if (/^[ -~]+$/.test(storeId)) customHeaders['X-Store-Id'] = storeId
    else url += (url.includes('?') ? '&' : '?') + 'store_id=' + encodeURIComponent(storeId)
  }

  const res = await fetch(url, {
    ...options,
    headers: {
      'Content-Type': 'application/json',
      ...customHeaders,
    },
  })
  signal?.throwIfAborted()
  if (!res.ok) {
    let errorMsg = `HTTP ${res.status}`
    try {
      const data = await res.json()
      if (data.error) errorMsg = data.error
      else if (data.message) errorMsg = data.message
    } catch {
      // ignore
    }
    signal?.throwIfAborted()
    throw new Error(errorMsg)
  }
  return res
}

async function send<T>(url: string, options?: RequestInit, storeId?: string): Promise<T> {
  const response = await fetchResponse(url, options, storeId)
  const data = await response.json()
  options?.signal?.throwIfAborted()
  return data
}

function storeActions(request: typeof send) {
  return {
    updateStore: (store: StorePatch) =>
      request<{ success: boolean; store: StoreSummary }>('/api/stores', {
        method: 'PUT',
        body: JSON.stringify(store),
      }, store.id),
    deleteStore: (id: string) =>
      request<{ success: boolean; message?: string }>(`/api/stores?id=${encodeURIComponent(id)}`, {
        method: 'DELETE',
      }, id),
    testStore: (authorization: string, proxyUrl?: string) =>
      request<{ success: boolean; message: string; display_name?: string; total_offers?: number }>('/api/stores/test', {
        method: 'POST',
        body: JSON.stringify({ authorization, proxy_url: proxyUrl }),
      }),
    syncStoreName: (id: string) => request<{ success: boolean; name: string }>('/api/stores/sync', { method: 'POST' }, id),
  }
}

export const api = {
  // Store Management
  getStores: (signal?: AbortSignal) =>
    send<{ success: boolean; stores: StoreSummary[] }>('/api/stores', { signal }),
  getStoreDetail: (id: string, signal?: AbortSignal) =>
    send<{ success: boolean; store: Store }>('/api/stores/detail', { signal }, id),
  createStore: (store: Partial<Store>) =>
    send<{ success: boolean; store: StoreSummary }>('/api/stores', {
      method: 'POST',
      body: JSON.stringify(store),
    }),
  ...storeActions(send),
  getVersion: () => send<{ version: string }>('/api/version'),
  // Online member account; remote session stays in the Go process.
  getAccountStatus: () => send<AccountStatus>('/api/account/status'),
  refreshAccount: () => send<AccountStatus>('/api/account/refresh', { method: 'POST', body: '{}' }),
  loginAccount: (identifier: string, password: string) =>
    send<AccountStatus>('/api/account/login', { method: 'POST', body: JSON.stringify({ identifier, password }) }),
  registerAccount: (username: string, email: string, password: string) =>
    send<{ ok: boolean }>('/api/account/register', { method: 'POST', body: JSON.stringify({ username, email, password }) }),
  changeAccountPassword: (oldPassword: string, newPassword: string) =>
    send<{ success: boolean; message: string }>('/api/account/change-password', {
      method: 'POST',
      body: JSON.stringify({ old_password: oldPassword, new_password: newPassword }),
    }),
  logoutAccount: () => send<AccountStatus>('/api/account/logout', { method: 'POST', body: '{}' }),

  // Automatic Updater
  checkUpdate: (force = false) =>
    send<UpdateInfo>(`/api/updater/check${force ? '?force=true' : ''}`),
  applyUpdate: (payload?: { proxy?: boolean; download_url?: string }) =>
    send<{ success: boolean; message: string }>('/api/updater/apply', {
      method: 'POST',
      body: JSON.stringify(payload || {}),
    }),
  getUpdateProgress: () => send<UpdateProgress>('/api/updater/progress'),

  // Ant Browser Integration
  getAntBrowserConfig: (signal?: AbortSignal) =>
    send<{ success: boolean; config: AntBrowserConfig }>('/api/antbrowser/config', { signal }),
  updateAntBrowserConfig: (patch: AntBrowserConfigPatch) =>
    send<{ success: boolean; config: AntBrowserConfig }>('/api/antbrowser/config', {
      method: 'PUT',
      body: JSON.stringify(patch),
    }),
  testAntBrowser: (patch?: AntBrowserConfigPatch) =>
    send<AntBrowserTestResult>('/api/antbrowser/test', {
      method: 'POST',
      body: JSON.stringify(patch ?? {}),
    }),
  getAntBrowserStatus: (signal?: AbortSignal) =>
    send<AntBrowserStatusSnapshot>('/api/antbrowser/status', { signal }),
  getAntBrowserKernel: (signal?: AbortSignal) =>
    send<AntBrowserKernelStatus>('/api/antbrowser/kernel', { signal }),
  downloadAntBrowserKernel: (payload?: { proxy?: boolean; download_url?: string }) =>
    send<{ success: boolean; kernel: AntBrowserKernelStatus }>('/api/antbrowser/kernel/download', {
      method: 'POST',
      body: JSON.stringify(payload ?? {}),
    }),
  launchAntBrowser: (storeId: string, target: AntBrowserLaunchTarget = 'default') =>
    send<{ success: boolean; result: AntBrowserLaunchResult }>('/api/antbrowser/launch', {
      method: 'POST',
      body: JSON.stringify({ target }),
    }, storeId),
  stopAntBrowser: (storeId: string) =>
    send<{ success: boolean; message: string }>('/api/antbrowser/stop', {
      method: 'POST',
      body: '{}',
    }, storeId),
  verifyAntBrowser: (storeId: string) =>
    send<{ success: boolean; message: string }>('/api/antbrowser/verify', {
      method: 'POST',
      body: '{}',
    }, storeId),
  checkStoreIP: (storeId: string) =>
    send<{ success: boolean; result: StoreIPCheckResult }>('/api/antbrowser/check-ip', {
      method: 'POST',
      body: '{}',
    }, storeId),

  // Proxy Pool (sing-box)
  getProxyPoolStatus: (signal?: AbortSignal) =>
    send<ProxyPoolStatus>('/api/proxypool/status', { signal }),
  updateProxyPoolConfig: (patch: { singbox_path?: string }) =>
    send<{ success: boolean; status: ProxyPoolStatus }>('/api/proxypool/config', {
      method: 'PUT',
      body: JSON.stringify(patch),
    }),
  getSingBoxKernel: (signal?: AbortSignal) =>
    send<SingBoxKernelStatus>('/api/proxypool/kernel', { signal }),
  downloadSingBoxKernel: (payload?: { proxy?: boolean; download_url?: string }) =>
    send<{ success: boolean; kernel: SingBoxKernelStatus }>('/api/proxypool/kernel/download', {
      method: 'POST',
      body: JSON.stringify(payload ?? {}),
    }),
  importProxySubscription: (payload: { name?: string; url?: string; content?: string }) =>
    send<{ success: boolean; result: ProxyImportResult; status: ProxyPoolStatus }>('/api/proxypool/subscriptions/import', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  refreshProxySubscription: (id: string) =>
    send<{ success: boolean; result: ProxyImportResult; status: ProxyPoolStatus }>('/api/proxypool/subscriptions/refresh', {
      method: 'POST',
      body: JSON.stringify({ id }),
    }),
  deleteProxySubscription: (id: string) =>
    send<{ success: boolean; status: ProxyPoolStatus }>(`/api/proxypool/subscriptions?id=${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  deleteProxyNode: (id: string) =>
    send<{ success: boolean; status: ProxyPoolStatus }>(`/api/proxypool/nodes?id=${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  testProxyNodes: (payload?: { node_id?: string; subscription_id?: string }) =>
    send<{ success: boolean; results: ProxyNodeTestResult[]; status: ProxyPoolStatus }>('/api/proxypool/nodes/test', {
      method: 'POST',
      body: JSON.stringify(payload ?? {}),
    }),
}

// Each mounted workspace owns this client, including callbacks that resume
// after an await (for example FileReader and multi-step fulfillment edits).
export function createWorkspaceApi(storeId: string, signal: AbortSignal) {
  if (!storeId || storeId.trim() !== storeId) throw new Error('缺少有效的店铺 ID')
  const overview = storeId === 'all'

  function rowStore(owner?: string) {
    const id = owner ?? storeId
    if (!id || id === 'all' || (!overview && id !== storeId)) throw new Error('请选择记录所属的店铺')
    return id
  }

  const request = <T>(url: string, options?: RequestInit, owner?: string) => {
    if (overview) throw new Error('请进入单店工作台操作')
    return send<T>(url, { ...options, signal }, rowStore(owner))
  }
  const read = <T>(url: string) => send<T>(url, { signal }, storeId)

  // A TSIN/PLID may also be present in another store in the overview.
  function savedTargets(rows: OfferViewModel[]) {
    const byKey = new Map<string, TargetSnapshot>()
    for (const { store_id, key, selected, min_price, max_price } of rows) {
      byKey.set(JSON.stringify([rowStore(store_id), key]), { selected, min_price, max_price })
    }
    return (id: string, key: string) => {
      const saved = byKey.get(JSON.stringify([id, key]))
      if (!saved) throw new Error('缺少该规格的原始配置，请刷新列表后重试')
      return saved
    }
  }

  return {
    storeId,
    overview,
    signal,
    ...storeActions(request),
    batchReprice: (action: 'start' | 'stop' | 'pause', paused = true) =>
      send<{ success: boolean; results: string[] }>(`/api/reprice/${action}_all`, {
        method: 'POST', signal, body: action === 'pause' ? JSON.stringify({ paused }) : undefined,
      }, 'all'),
    getConfig: () => request<SystemConfig>('/api/config'),
    updateConfig: (config: Partial<SystemConfig>) =>
      request<{ success: boolean; message: string }>('/api/config', {
        method: 'POST',
        body: JSON.stringify(config),
      }),
    testAuth: () =>
      request<{ success: boolean; message: string; total_offers: number }>('/api/test_auth', {
        method: 'POST',
      }),

    // Repricing Engine & Offers
    getOffers: (sync = false) =>
      read<{ success: boolean; total: number; offers: OfferViewModel[]; source?: string }>(
        sync ? '/api/offers?sync=true' : '/api/offers'
      ),
    saveTargets: (offers: OfferViewModel[], baseline: OfferViewModel[]) => {
      const previous = savedTargets(baseline)
      const stores: Record<string, Record<string, TargetConfig>> = Object.create(null)
      for (const offer of offers) {
        const id = rowStore(offer.store_id)
        const targets = stores[id] ??= Object.create(null)
        targets[offer.key] = {
          selected: offer.selected,
          min_price: offer.min_price || 0,
          max_price: offer.max_price || 0,
          store_id: id,
          expected: previous(id, offer.key),
        }
      }
      return send<{ success: boolean; message: string }>(overview ? '/api/targets/batch' : '/api/targets', {
        method: 'POST',
        signal,
        body: JSON.stringify(overview ? { stores } : stores[storeId] ?? {}),
      }, storeId)
    },
    saveVariantPrices: (items: VariantPriceConfig[], owner: string, baseline: OfferViewModel[]) => {
      const id = rowStore(owner)
      const previous = savedTargets(baseline)
      return send<{ success: boolean; message: string }>('/api/targets/prices', {
        method: 'POST',
        signal,
        body: JSON.stringify({ items: items.map(item => ({ ...item, expected: previous(id, item.key) })) }),
      }, id)
    },
    startReprice: () => request<{ success: boolean; message: string }>('/api/reprice/start', { method: 'POST' }),
    pauseReprice: (paused = true) => request<{ success: boolean; message: string }>('/api/reprice/pause', {
      method: 'POST', body: JSON.stringify({ paused }),
    }),
    stopReprice: () => request<{ success: boolean; message: string }>('/api/reprice/stop', { method: 'POST' }),
    getRepriceStatus: () => read<EngineStatus>('/api/reprice/status'),

    // Follow Selling
    uploadFollowExcel: async (file: File) => {
      // Read the file before sending it: desktop WebViews can mishandle
      // file-backed multipart bodies passed through the Wails asset server.
      const fileData = await new Promise<string>((resolve, reject) => {
        const reader = new FileReader()
        reader.onload = () => {
          const result = reader.result
          if (typeof result !== 'string' || !result.includes(',')) {
            reject(new Error('文件读取失败，请重新选择 Excel 文件'))
            return
          }
          resolve(result.slice(result.indexOf(',') + 1))
        }
        reader.onerror = () => reject(reader.error || new Error('文件读取失败'))
        reader.onabort = () => reject(new Error('文件读取已取消'))
        reader.readAsDataURL(file)
      })
      return request<{ success: boolean; total: number; items: FollowItem[] }>('/api/follow/upload', {
        method: 'POST',
        body: JSON.stringify({ file_data: fileData, file_size: file.size }),
      })
    },
    previewFollowBatch: (items: FollowItem[]) =>
      request<{ success: boolean; variants: FollowVariant[]; errors: FollowPreviewError[] }>('/api/follow/preview', {
        method: 'POST',
        body: JSON.stringify({ items }),
      }),
    startFollowBatch: (items: FollowItem[]) =>
      request<{ success: boolean; message: string }>('/api/follow/start', {
        method: 'POST',
        body: JSON.stringify({ items }),
      }),

    // Logs
    getLogsHistory: () => read<LogEntry[]>('/api/logs/history'),

    // Official Seller API
    getOfficialOffers: (page = 1, pageSize = 50, filter = '') =>
      request<OfficialOffersResponse>(
        `/api/official/offers?page=${page}&page_size=${pageSize}${filter ? `&filter=${encodeURIComponent(filter)}` : ''}`
      ),
    getAllOfficialOffers: (maxItems = 10000) =>
      request<OfficialOffersResponse>(`/api/official/offers/all?max_items=${maxItems}`),
    getOfficialOffersCount: () => read<{ count: number }>('/api/official/offers/count'),
    updateOfficialOffer: (
      offerId: string | number | undefined,
      payload: {
        tsin_id?: string
        selling_price?: number
        leadtime_days?: number
        status?: string
        store_id?: string
        target_key?: string
      },
      owner?: string
    ) => {
      const id = rowStore(owner ?? payload.store_id)
      if (payload.store_id !== undefined && payload.store_id !== id) throw new Error('商品店铺不匹配')
      return send<{ success: boolean; message: string }>('/api/official/offers/update', {
        method: 'POST',
        signal,
        body: JSON.stringify({ ...payload, offer_id: offerId === undefined ? undefined : String(offerId), store_id: id }),
      }, id)
    },
    getOfficialSales: (page = 1, pageSize = 50, startDate = '', endDate = '') =>
      request<SalesResponse>(
        `/api/official/sales?page=${page}&page_size=${pageSize}${startDate ? `&start_date=${startDate}` : ''}${endDate ? `&end_date=${endDate}` : ''}`
      ),
    getOfficialSalesSummary: () => read<SalesSummaryItem[]>('/api/official/sales/summary'),
    getOfficialSalesOrders: (startDate = '', endDate = '', page = 1, pageSize = 50) =>
      read<SalesOrdersResponse>(
        `/api/official/sales/orders?page=${page}&page_size=${pageSize}${startDate ? `&start_date=${startDate}` : ''}${endDate ? `&end_date=${endDate}` : ''}`
      ),
    getOfficialCustomerInvoices: (orderId: number, owner?: string) =>
      send<{ documents: InvoiceDocument[] }>(`/api/official/sales/orders/invoices?order_id=${orderId}`, { signal }, rowStore(owner)),
    downloadInvoice: async (orderId: number, documentId: number, owner?: string) => {
      const response = await fetchResponse(
        `/api/official/sales/orders/invoices?order_id=${orderId}&document_id=${documentId}`,
        { signal }, rowStore(owner)
      )
      const file = await response.blob()
      signal.throwIfAborted()
      return file
    },
    getOfficialStockCounts: () => read<StockCounts>('/api/official/stock/counts'),
    getOfficialStockHealth: () => read<StockHealthStats>('/api/official/stock/health'),

    // Official Single Offer & Batch Operations
    getOfficialSingleOffer: (identifier: string) =>
      request<any>(`/api/official/offers/single?identifier=${encodeURIComponent(identifier)}`),
    createOfficialOffer: (payload: {
      barcode: string
      sku?: string
      selling_price: number
      leadtime_days?: number
      leadtime_stock?: any[]
    }) =>
      request<{ success: boolean; result?: any }>('/api/official/offers/create', {
        method: 'POST',
        body: JSON.stringify(payload),
      }),
    setOfficialOfferStatus: (identifier: string, action: 'Disable' | 'Re-enable') =>
      request<{ success: boolean; identifier: string; action: string }>('/api/official/offers/status', {
        method: 'POST',
        body: JSON.stringify({ identifier, action }),
      }),
    createOfficialBatch: (offers: any[], actionType = 'batch_update') =>
      request<{ batch_id: number | string; status: { id: number; description: string } }>(
        '/api/official/offers/batch',
        {
          method: 'POST',
          body: JSON.stringify({ offers, action_type: actionType }),
        }
      ),
    getOfficialBatchStatus: (batchId: string | number) =>
      request<import('../types').BatchStatusResponse>(
        `/api/official/offers/batch/status?batch_id=${encodeURIComponent(batchId)}`
      ),
    getOfficialBatchList: (limit = 50) =>
      read<import('../types').BatchJobRecord[]>(`/api/official/offers/batch/list?limit=${limit}`),

    // SQLite Database Histories
    getRepriceHistory: (limit = 50) =>
      read<import('../types').RepriceHistoryRecord[]>(`/api/reprice/history?limit=${limit}`),
    getFollowHistory: (limit = 50) =>
      read<import('../types').FollowHistoryRecord[]>(`/api/follow/history?limit=${limit}`),

    // Inbound & Order Fulfillment
    getLeadtimeOrders: () =>
      request<{ total: number; items: import('../types').LeadtimeOrderItem[] }>('/api/fulfillment/leadtime-orders'),
    getShipments: (status?: string) =>
      request<import('../types').ShipmentRecord[]>(`/api/fulfillment/shipments${status ? `?status=${status}` : ''}`),
    createShipment: (payload: {
      shipment_number?: string
      destination_dc?: string
      notes?: string
      status?: string
      items: import('../types').ShipmentItemRecord[]
    }) =>
      request<import('../types').ShipmentRecord>('/api/fulfillment/shipments/create', {
        method: 'POST',
        body: JSON.stringify(payload),
      }),
    updateShipmentStatus: (id: number, status: string) =>
      request<{ success: boolean }>('/api/fulfillment/shipments/status', {
        method: 'POST',
        body: JSON.stringify({ id, status }),
      }),
    deleteShipment: (id: number) =>
      request<{ success: boolean }>(`/api/fulfillment/shipments/delete?id=${id}`, {
        method: 'POST',
      }),
    updateShipmentItem: (payload: {
      item_id: number
      ship_qty: number
      leadtime_stock: number
      actual_weight: number
      volumetric_weight: number
      weigh_status: string
    }) =>
      request<{ success: boolean }>('/api/fulfillment/shipments/item/update', {
        method: 'POST',
        body: JSON.stringify(payload),
      }),
    quickUpdateOffer: (payload: {
      offer_id?: string
      tsin?: string
      selling_price?: number
      weight_kg?: number
      leadtime_stock?: number
    }) =>
      request<{ success: boolean; message: string }>('/api/fulfillment/offer/quick-update', {
        method: 'POST',
        body: JSON.stringify(payload),
      }),
    getBookings: () => request<import('../types').BookingRecord[]>('/api/fulfillment/bookings'),
    createBooking: (payload: {
      shipment_id?: number
      dc: string
      booking_date: string
      time_slot: string
      carrier: string
      vehicle_reg: string
      notes?: string
    }) =>
      request<import('../types').BookingRecord>('/api/fulfillment/bookings/create', {
        method: 'POST',
        body: JSON.stringify(payload),
      }),
    updateBookingStatus: (id: number, status: string) =>
      request<{ success: boolean }>('/api/fulfillment/bookings/status', {
        method: 'POST',
        body: JSON.stringify({ id, status }),
      }),
    deleteBooking: (id: number) =>
      request<{ success: boolean }>(`/api/fulfillment/bookings/delete?id=${id}`, {
        method: 'POST',
      }),

    // Ant Browser per-store instance controls
    launchAntBrowser: (target: AntBrowserLaunchTarget = 'default') =>
      request<{ success: boolean; result: AntBrowserLaunchResult }>('/api/antbrowser/launch', {
        method: 'POST',
        body: JSON.stringify({ target }),
      }),
    stopAntBrowser: () =>
      request<{ success: boolean; message: string }>('/api/antbrowser/stop', {
        method: 'POST',
        body: '{}',
      }),
    verifyAntBrowser: () =>
      request<{ success: boolean; message: string }>('/api/antbrowser/verify', {
        method: 'POST',
        body: '{}',
      }),
  }
}

export type WorkspaceApi = ReturnType<typeof createWorkspaceApi>
