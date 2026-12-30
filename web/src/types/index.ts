export type PriorityStatus = 'winning' | 'losing' | 'solo'

export interface OfferViewModel {
  key: string
  tsin_id: string
  sku?: string
  plid: string
  title: string
  selling_price: number
  rrp: number
  stock: number
  date_modified: string
  selected: boolean
  min_price: number
  max_price: number
  best_price: number
  competing_offers: number
  priority_status: PriorityStatus
  price_diff: number
  image_url?: string
  image_large_url?: string
  store_id?: string
  store_name?: string
}

export interface WarehouseStockDetail {
  warehouse: {
    warehouse_id: number
    name: string
  }
  quantity_available: number
}

export interface LeadtimeStockDetail {
  merchant_warehouse: {
    warehouse_id: number
    name: string
  }
  quantity_available: number
}

export interface OfficialOfferItem {
  offer_id: number
  tsin_id: number
  sku: string
  barcode: string
  product_label_number: string
  selling_price: number
  rrp: number
  leadtime_days: number
  leadtime_stock?: LeadtimeStockDetail[]
  leadtime_stock_total?: number
  status: string
  title: string
  offer_url: string
  image_url: string
  image_large_url: string
  stock_at_takealot: WarehouseStockDetail[]
  stock_on_way: WarehouseStockDetail[]
  total_stock_on_way: number
  stock_at_takealot_total: number
  catalogue_quality_score: number
  date_created: string
  discount: string
  discount_shown: boolean
}

export interface OfficialOffersResponse {
  page_size: number
  page_number: number
  total_results: number
  offers: OfficialOfferItem[]
  store_id?: string
  store_name?: string
}

export interface SaleItem {
  order_item_id: number
  order_id: number
  order_date: string
  sale_status: string
  offer_id: number
  tsin: number
  sku: string
  product_title: string
  selling_price: number
  success_fee: number
  fulfillment_fee: number
  courier_collection_fee: number
  customer: string
  dc: string
}

export interface SalesResponse {
  page_summary: {
    total: number
    page_size: number
    page_number: number
  }
  sales: SaleItem[]
}

export interface SalesSummaryItem {
  date_range: string
  total: number
  quantity: number
}

export interface OrderItemInfo {
  order_item_id: number
  merchant_sku: string
  title: string
  tsin_id: number
  takealot_url: string
}

export interface OrderRecord {
  store_id?: string
  store_name?: string
  order_id: number
  date_authed: string
  order_items: OrderItemInfo[]
}

export interface SalesOrdersResponse {
  page_summary: {
    total: number
    page_size: number
    page_number: number
  }
  orders: OrderRecord[]
}

export interface InvoiceDocument {
  document_id: number
  document_date: string
  document_reason: string
  file_name: string
  document_type: string
  downloadable: boolean
}

export interface StockCounts {
  total_stock_count: number
  unbalanced_stock_count: number
}

export interface StockHealthStats {
  storage_fee_enabled_offer_count: number
  recommended_for_replenishment_offer_count: number
}

export interface StoreSummary {
  id: string
  name: string
  group: string
  api_configured: boolean
  proxy_node_id?: string
  has_manual_proxy?: boolean
  ant_profile_id?: string
  ant_launch_code?: string
  status: Pick<EngineStatus, 'is_running' | 'is_paused' | 'verification_required' | 'membership_verification_required'>
}

export interface Store {
  group: string
  seller_name: string
  id: string
  name: string
  authorization: string
  is_active: boolean
  price_decrease_step: number
  price_increase_step: number
  interval_minutes: number
  bulk_stock: number
  max_fetch_offers: number
  proxy_url?: string
  proxy_node_id?: string
  ant_profile_id?: string
  ant_launch_code?: string
  created_at?: string
  updated_at?: string
  status?: EngineStatus
}

export type StorePatch = Partial<Store> & {
  id: string
  expected_proxy?: { proxy_node_id: string; proxy_url?: string; has_manual_proxy: boolean }
}

export type AntBrowserLaunchTarget = 'default' | 'both' | 'workspace' | 'seller' | 'check'

export interface AntBrowserKernelStatus {
  installed: boolean
  executable_path?: string
  version?: string
  platform: string
  status: 'idle' | 'checking' | 'downloading' | 'extracting' | 'ready' | 'error'
  percent: number
  downloaded: number
  total: number
  speed?: string
  message?: string
  error?: string
}

export interface AntBrowserConfig {
  chrome_path: string
  open_workspace: boolean
  open_seller_portal: boolean
  seller_url: string
  route_api_traffic: boolean
}

export interface AntBrowserConfigPatch {
  chrome_path?: string
  open_workspace?: boolean
  open_seller_portal?: boolean
  seller_url?: string
  route_api_traffic?: boolean
}

export interface AntBrowserTestResult {
  ok: boolean
  connected: boolean
  message: string
}

export interface AntBrowserStoreStatus {
  store_id: string
  profile_id?: string
  profile_name?: string
  launch_code?: string
  bound: boolean
  running: boolean
  debug_port?: number
  debug_ready?: boolean
  pid?: number
  proxy_mode_label?: string
  device_summary?: string
  last_error?: string
  needs_verification?: boolean
  verification_message?: string
}

export interface AntBrowserStatusSnapshot {
  connected: boolean
  route_api_traffic: boolean
  kernel?: AntBrowserKernelStatus
  error?: string
  stores: Record<string, AntBrowserStoreStatus>
}

export interface AntBrowserLaunchResult {
  store_id: string
  profile_id: string
  profile_name: string
  launch_code: string
  created: boolean
  running: boolean
  debug_port?: number
  debug_ready?: boolean
  cdp_url?: string
  start_urls: string[]
}

export interface StoreIPCheckResult {
  store_id: string
  ip: string
  country?: string
  country_code?: string
  region?: string
  city?: string
  isp?: string
  timezone?: string
  proxy_label: string
  latency_ms: number
}

export interface SingBoxKernelStatus {
  installed: boolean
  executable_path?: string
  version?: string
  platform: string
  status: 'idle' | 'checking' | 'downloading' | 'extracting' | 'ready' | 'error'
  percent: number
  downloaded: number
  total: number
  speed?: string
  message?: string
  error?: string
}

export interface ProxySubscription {
  id: string
  name: string
  url?: string
  node_count: number
  last_updated?: string
  last_error?: string
  created_at: string
}

export interface ProxyNode {
  id: string
  subscription_id: string
  subscription_name: string
  name: string
  type: string
  server: string
  port: number
  latency_ms: number
  last_tested_at?: string
  test_error?: string
  running: boolean
  local_port?: number
}

export interface ProxyPoolStatus {
  singbox_path: string
  kernel: SingBoxKernelStatus
  subscriptions: ProxySubscription[]
  nodes: ProxyNode[]
}

export interface ProxyImportResult {
  subscription: ProxySubscription
  imported: number
  skipped: number
}

export interface ProxyNodeTestResult {
  node_id: string
  name: string
  ok: boolean
  latency_ms: number
  error?: string
}

export interface EngineStatus {
  store_id?: string
  store_name?: string
  is_running: boolean
  is_paused: boolean
  verification_required?: boolean
  membership_verification_required?: boolean
  total_checked: number
  total_repriced: number
  countdown_seconds: number
  last_run_time: string | null
  next_run_time?: string | null
}

export interface LogEntry {
  time: string
  timestamp?: string
  level: 'DEBUG' | 'INFO' | 'WARN' | 'ERROR' | 'SUCCESS'
  message: string
  store_id?: string
  store_name?: string
}

export interface TargetSnapshot {
  selected: boolean
  min_price: number
  max_price: number
}

export interface TargetConfig extends TargetSnapshot {
  store_id?: string
  expected?: TargetSnapshot
}

export interface VariantPriceConfig {
  key: string
  min_price: number
  max_price: number
}

export interface SystemConfig {
  authorization: string
  price_decrease_step: number
  price_increase_step: number
  interval_minutes: number
  bulk_stock: number
  max_fetch_offers: number
  targets: Record<string, TargetConfig>
}

export interface FollowItem {
  url: string
  stock: number
  min_price: number
  max_price?: number
  selling_price?: number
  tsin_id?: string
}

export interface FollowVariant extends FollowItem {
  tsin_id: string
  plid: string
  title: string
  colour: string
  size: string
  best_price: number
  can_follow: boolean
  skip_reason: string
}

export interface FollowPreviewError {
  row: number
  url: string
  message: string
}

export interface RepriceHistoryRecord {
  store_id?: string
  id: number
  target_key: string
  tsin_id: string
  sku?: string
  image_url?: string
  title: string
  store_name?: string
  action?: string
  old_price: number
  new_price: number
  competitor_price: number
  reason: string
  created_at: string
}

export interface FollowHistoryRecord {
  id: number
  source_url: string
  tsin_id: string
  plid: string
  title: string
  stock: number
  min_price: number
  status: string
  message: string
  created_at: string
}

export interface BatchJobRecord {
  id: number
  batch_id: string
  action_type: string
  item_count: number
  status: string
  result_summary: string
  created_at: string
  updated_at: string
}

export interface BatchStatusItem {
  offer?: {
    offer_id: number
    sku: string
    selling_price?: number
    rrp?: number
    leadtime_days?: number
    leadtime_stock?: LeadtimeStockDetail[]
    status?: string
  }
  validation_errors?: Array<{
    code: string
    message: string
  }>
}

export interface BatchStatusResponse {
  batch_id: number | string
  status: {
    id: number
    description: string
  }
  result?: BatchStatusItem[]
  results?: BatchStatusItem[]
}

export interface LeadtimeOrderItem {
  id: number
  order_id: number
  order_item_id: number
  order_date: string
  due_date: string
  remaining_seconds: number
  countdown_str: string
  is_overdue: boolean
  image_url: string
  title: string
  selling_price: number
  actual_weight: number
  volumetric_weight: number
  weigh_status: 'pending' | 'done' | string
  sku: string
  store_name: string
  tsin: string
  offer_id: string
  dc: string
  leadtime_stock: number
  demand_qty: number
  ship_qty: number
  status: string
}

export interface ShipmentItemRecord {
  id?: number
  shipment_id?: number
  order_id: number
  order_item_id: number
  order_date: string
  due_date: string
  tsin: string
  sku: string
  title: string
  image_url: string
  selling_price: number
  dc: string
  leadtime_stock: number
  demand_qty: number
  ship_qty: number
  actual_weight: number
  volumetric_weight: number
  weigh_status: 'pending' | 'done' | string
  created_at?: string
}

export interface ShipmentRecord {
  id: number
  shipment_number: string
  status: 'draft' | 'confirmed' | 'shipped' | 'delivered' | 'cancelled'
  destination_dc: string
  total_items: number
  total_units: number
  total_value: number
  notes: string
  items?: ShipmentItemRecord[]
  created_at: string
  updated_at: string
}

export interface BookingRecord {
  id: number
  booking_number: string
  shipment_id?: number
  shipment_no?: string
  destination_dc: string
  booking_date: string
  time_slot: string
  carrier_name: string
  vehicle_reg: string
  status: 'scheduled' | 'completed' | 'cancelled'
  notes: string
  created_at: string
}

export interface AccountStatus {
  authenticated: boolean
  eligible: boolean
  state: string
  message: string
  user: { id: number; username: string; display_name: string } | null
  expires_at: string | null
  persistent: boolean
}

export interface UpdateInfo {
  version: string
  tag_name: string
  title: string
  release_notes: string
  published_at: string
  asset_url: string
  asset_name: string
  asset_size: number
  html_url: string
  has_update: boolean
  current_version: string
}

export interface UpdateProgress {
  status: 'idle' | 'checking' | 'downloading' | 'extracting' | 'ready' | 'restarting' | 'error'
  percent: number
  downloaded: number
  total: number
  speed: string
  message: string
  error?: string
}



