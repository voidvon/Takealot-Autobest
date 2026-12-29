import React, { useState, useEffect, useMemo } from 'react'
import { useWorkspaceApi } from '../../api/workspace'
import type { OfficialOfferItem } from '../../types'
import { Card, CardContent } from '../ui/card'
import { Button } from '../ui/button'
import { Input } from '../ui/input'
import { Badge } from '../ui/badge'
import { Dialog } from '../ui/dialog'
import { toast } from '../ui/use-toast'
import {
  Table,
  TableHeader,
  TableBody,
  TableHead,
  TableRow,
  TableCell,
} from '../ui/table'
import { Tabs, TabsList, TabsTrigger } from '../ui/tabs'
import { ImagePreviewModal } from '../ui/ImagePreviewModal'
import {
  BatchLeadtimeStockModal,
  extractMerchantWarehouses,
  getLeadtimeStockTotal,
} from './BatchLeadtimeStockModal'
import { formatCurrency } from '../../lib/utils'
import {
  Search,
  RefreshCw,
  Edit,
  ExternalLink,
  ImageIcon,
  Warehouse,
  ChevronLeft,
  ChevronRight,
  Plus,
  PowerOff,
  Power,
  PackagePlus,
  Truck,
  CheckSquare,
  X,
} from 'lucide-react'

type StatusFilter = 'all' | 'buyable' | 'not_buyable' | 'disabled'
type StockFilter = 'all' | 'leadtime_zero' | 'both_zero' | 'leadtime_positive'

function getTakealotStockTotal(item: OfficialOfferItem): number {
  if (typeof item.stock_at_takealot_total === 'number') {
    return item.stock_at_takealot_total
  }
  return (item.stock_at_takealot || []).reduce(
    (sum, s) => sum + Math.max(0, s.quantity_available || 0),
    0
  )
}

function classifyStatus(status: string): Exclude<StatusFilter, 'all'> | 'other' {
  const s = (status || '').trim().toLowerCase()
  if (s.includes('disabled')) return 'disabled'
  if (s.includes('not buyable')) return 'not_buyable'
  if (s === 'buyable') return 'buyable'
  return 'other'
}

export const CatalogTab: React.FC = () => {
  const api = useWorkspaceApi()
  const [loading, setLoading] = useState(false)
  const [offers, setOffers] = useState<OfficialOfferItem[]>([])
  const [total, setTotal] = useState(0)
  const [storeInfo, setStoreInfo] = useState<{ id?: string; name?: string }>({})
  const [page, setPage] = useState(1)
  const [pageSize] = useState(50)
  const [searchInput, setSearchInput] = useState('')
  const [statusFilter, setStatusFilter] = useState<StatusFilter>('all')
  const [stockFilter, setStockFilter] = useState<StockFilter>('all')
  const [selectedIds, setSelectedIds] = useState<Set<number>>(() => new Set())
  const [batchStockOpen, setBatchStockOpen] = useState(false)

  // Image preview state
  const [previewImage, setPreviewImage] = useState<{
    open: boolean
    imageUrl?: string
    imageLargeUrl?: string
    title?: string
    tsin?: number
  }>({ open: false })

  // Edit Offer state
  const [editOffer, setEditOffer] = useState<{
    open: boolean
    item?: OfficialOfferItem
    sellingPrice?: number
    leadtimeDays?: number
    status?: string
    saving?: boolean
  }>({ open: false })

  // Single Offer Inspector state
  const [inspectModal, setInspectModal] = useState<{
    open: boolean
    query: string
    loading?: boolean
    result?: any
    error?: string
  }>({ open: false, query: '' })

  // Create Offer by Barcode state
  const [createModal, setCreateModal] = useState<{
    open: boolean
    barcode: string
    sku: string
    sellingPrice: string
    leadtimeDays: string
    submitting?: boolean
  }>({
    open: false,
    barcode: '',
    sku: '',
    sellingPrice: '',
    leadtimeDays: '7',
  })

  // Status toggle loading state
  const [statusLoadingId, setStatusLoadingId] = useState<number | null>(null)

  const loadOffers = async (clearSelection = false) => {
    setLoading(true)
    try {
      const res = await api.getAllOfficialOffers()
      if (res.store_id !== api.storeId) throw new Error('商品目录与当前店铺不匹配，请重新加载')
      const loaded = res.offers || []
      setOffers(loaded)
      setTotal(res.total_results || loaded.length)
      setStoreInfo({ id: res.store_id, name: res.store_name })
      if (clearSelection) {
        setSelectedIds(new Set())
      } else {
        const validIds = new Set(loaded.map((o) => o.offer_id))
        setSelectedIds((prev) => {
          const next = new Set<number>()
          prev.forEach((id) => {
            if (validIds.has(id)) next.add(id)
          })
          return next
        })
      }
    } catch (err: any) {
      if (api.signal.aborted) return
      toast.error('获取官方商品目录失败', err.message)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    loadOffers(true)
  }, [])

  // Reset to page 1 when filters change
  useEffect(() => {
    setPage(1)
  }, [searchInput, statusFilter, stockFilter])

  const merchantWarehouses = useMemo(() => extractMerchantWarehouses(offers), [offers])

  // Counts for stock & status badges
  const catalogCounts = useMemo(() => {
    let buyable = 0
    let notBuyable = 0
    let disabled = 0
    let leadtimeZero = 0
    let bothZero = 0
    let leadtimePositive = 0

    for (const o of offers) {
      const st = classifyStatus(o.status)
      if (st === 'buyable') buyable++
      else if (st === 'not_buyable') notBuyable++
      else if (st === 'disabled') disabled++

      const lt = getLeadtimeStockTotal(o)
      const wh = getTakealotStockTotal(o)
      if (lt === 0) {
        leadtimeZero++
        if (wh === 0) bothZero++
      } else {
        leadtimePositive++
      }
    }
    return { buyable, notBuyable, disabled, leadtimeZero, bothZero, leadtimePositive }
  }, [offers])

  const filteredItems = useMemo(() => {
    const q = searchInput.trim().toLowerCase()
    return offers.filter((o) => {
      if (q) {
        const matches =
          (o.title || '').toLowerCase().includes(q) ||
          (o.sku || '').toLowerCase().includes(q) ||
          (o.barcode || '').toLowerCase().includes(q) ||
          String(o.tsin_id || '').includes(q) ||
          String(o.offer_id || '').includes(q)
        if (!matches) return false
      }

      if (statusFilter !== 'all') {
        const kind = classifyStatus(o.status)
        if (statusFilter === 'buyable' && kind !== 'buyable') return false
        if (statusFilter === 'not_buyable' && kind !== 'not_buyable') return false
        if (statusFilter === 'disabled' && kind !== 'disabled') return false
      }

      if (stockFilter !== 'all') {
        const lt = getLeadtimeStockTotal(o)
        const wh = getTakealotStockTotal(o)
        if (stockFilter === 'leadtime_zero' && lt !== 0) return false
        if (stockFilter === 'both_zero' && (lt !== 0 || wh !== 0)) return false
        if (stockFilter === 'leadtime_positive' && lt <= 0) return false
      }

      return true
    })
  }, [offers, searchInput, statusFilter, stockFilter])

  const totalPages = Math.max(1, Math.ceil(filteredItems.length / pageSize))
  const safePage = Math.min(page, totalPages)
  const pagedItems = useMemo(() => {
    const start = (safePage - 1) * pageSize
    return filteredItems.slice(start, start + pageSize)
  }, [filteredItems, safePage, pageSize])

  const selectedOffers = useMemo(
    () => offers.filter((o) => selectedIds.has(o.offer_id)),
    [offers, selectedIds]
  )

  const allPageSelected =
    pagedItems.length > 0 && pagedItems.every((o) => selectedIds.has(o.offer_id))
  const allFilteredSelected =
    filteredItems.length > 0 && filteredItems.every((o) => selectedIds.has(o.offer_id))

  const toggleRow = (offerId: number) => {
    setSelectedIds((prev) => {
      const next = new Set(prev)
      if (next.has(offerId)) next.delete(offerId)
      else next.add(offerId)
      return next
    })
  }

  const toggleCurrentPage = () => {
    setSelectedIds((prev) => {
      const next = new Set(prev)
      if (allPageSelected) {
        for (const item of pagedItems) next.delete(item.offer_id)
      } else {
        for (const item of pagedItems) next.add(item.offer_id)
      }
      return next
    })
  }

  const toggleAllFiltered = () => {
    setSelectedIds((prev) => {
      const next = new Set(prev)
      if (allFilteredSelected) {
        for (const item of filteredItems) next.delete(item.offer_id)
      } else {
        for (const item of filteredItems) next.add(item.offer_id)
      }
      return next
    })
  }

  const handleEditSubmit = async () => {
    if (!editOffer.item) return
    if (!Number.isSafeInteger(editOffer.sellingPrice) || !editOffer.sellingPrice || editOffer.sellingPrice <= 0) {
      toast.warning('请输入大于 0 的整数售价')
      return
    }
    setEditOffer((prev) => ({ ...prev, saving: true }))
    try {
      await api.updateOfficialOffer(editOffer.item.offer_id, {
        tsin_id: String(editOffer.item.tsin_id),
        selling_price: editOffer.sellingPrice !== editOffer.item.selling_price ? editOffer.sellingPrice : undefined,
        leadtime_days: editOffer.leadtimeDays,
        status: editOffer.status,
      })
      toast.success('商品参数已保存', '已保留原有防亏底价和封顶价')
      setEditOffer({ open: false })
      loadOffers()
    } catch (err: any) {
      if (api.signal.aborted) return
      toast.error('更新失败', err.message)
    } finally {
      setEditOffer((prev) => ({ ...prev, saving: false }))
    }
  }

  const handleToggleStatus = async (item: OfficialOfferItem) => {
    const isCurrentlyDisabled = item.status.toLowerCase().includes('disabled')
    const action = isCurrentlyDisabled ? 'Re-enable' : 'Disable'
    const confirmMsg = isCurrentlyDisabled
      ? `确认要重新启用/上架商品 "${item.title}" 吗？`
      : `确认要下架/停用商品 "${item.title}" 吗？(停用后买家端不可购买)`

    if (!confirm(confirmMsg)) return

    setStatusLoadingId(item.offer_id)
    try {
      await api.setOfficialOfferStatus(String(item.offer_id), action)
      setOffers((prev) =>
        prev.map((o) =>
          o.offer_id === item.offer_id
            ? { ...o, status: isCurrentlyDisabled ? 'Buyable' : 'Disabled by Seller' }
            : o
        )
      )
      toast.success(isCurrentlyDisabled ? '商品已重新上架' : '商品已停用下架')
    } catch (err: any) {
      if (api.signal.aborted) return
      toast.error('操作失败', err.message)
    } finally {
      setStatusLoadingId(null)
    }
  }

  const handleInspectSubmit = async () => {
    if (!inspectModal.query.trim()) return
    setInspectModal((prev) => ({ ...prev, loading: true, result: undefined, error: undefined }))
    try {
      const identifier = inspectModal.query.trim()
      const res = await api.getOfficialSingleOffer(identifier)
      setInspectModal((prev) => ({ ...prev, loading: false, result: res }))
    } catch (err: any) {
      setInspectModal((prev) => ({ ...prev, loading: false, error: err.message }))
    }
  }

  const handleCreateSubmit = async () => {
    if (!createModal.barcode.trim()) {
      toast.warning('请输入商品的官方条形码 (Barcode)')
      return
    }
    const price = parseInt(createModal.sellingPrice)
    if (isNaN(price) || price <= 0) {
      toast.warning('请输入有效的售价 (正整数字)')
      return
    }
    setCreateModal((prev) => ({ ...prev, submitting: true }))
    try {
      await api.createOfficialOffer({
        barcode: createModal.barcode.trim(),
        sku: createModal.sku.trim() || undefined,
        selling_price: price,
        leadtime_days: createModal.leadtimeDays ? parseInt(createModal.leadtimeDays) : 7,
      })
      toast.success('成功创建商品 Offer！', `条码: ${createModal.barcode}`)
      setCreateModal({
        open: false,
        barcode: '',
        sku: '',
        sellingPrice: '',
        leadtimeDays: '7',
      })
      loadOffers()
    } catch (err: any) {
      if (api.signal.aborted) return
      toast.error('创建 Offer 失败', err.message)
    } finally {
      setCreateModal((prev) => ({ ...prev, submitting: false }))
    }
  }

  const renderStatusBadge = (status: string) => {
    const kind = classifyStatus(status)
    if (kind === 'disabled') {
      return (
        <Badge variant="destructive" className="text-[10px] whitespace-nowrap" title={status}>
          {status.toLowerCase().includes('takealot') ? '平台停售' : '已停售'}
        </Badge>
      )
    }
    if (kind === 'not_buyable') {
      return (
        <Badge variant="warning" className="text-[10px] whitespace-nowrap" title={status}>
          不可售
        </Badge>
      )
    }
    if (kind === 'buyable') {
      return (
        <Badge variant="success" dot className="text-[10px] whitespace-nowrap" title={status}>
          可售中
        </Badge>
      )
    }
    return (
      <Badge variant="secondary" className="text-[10px] whitespace-nowrap" title={status}>
        {status || '未知'}
      </Badge>
    )
  }

  return (
    <div className="space-y-5">
      {/* Header controls */}
      <Card>
        <CardContent className="p-4 sm:p-5 flex flex-col md:flex-row md:items-center justify-between gap-4">
          <div>
            <div className="flex items-center gap-2">
              <h2 className="text-lg font-bold tracking-tight text-foreground">官方目录商品库</h2>
              <Badge variant="secondary" className="font-mono">
                {total} 个 Offers
              </Badge>
              {storeInfo.name && (
                <Badge variant="outline" className="text-[11px] font-normal">
                  {storeInfo.name}
                </Badge>
              )}
            </div>
            <p className="text-xs text-muted-foreground mt-0.5">
              全量目录检索、官方仓/直邮库存筛选与勾选批量补直邮库存（/v2/offers/batch）
            </p>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <Button
              variant="default"
              size="sm"
              disabled={selectedIds.size === 0}
              onClick={() => setBatchStockOpen(true)}
              className="gap-1.5 text-xs"
            >
              <PackagePlus className="h-3.5 w-3.5" />
              <span>批量加直邮库存{selectedIds.size > 0 ? ` (${selectedIds.size})` : ''}</span>
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => setInspectModal({ open: true, query: '' })}
              className="gap-1.5 text-xs"
            >
              <Search className="h-3.5 w-3.5 text-primary" />
              <span>单品速查</span>
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => setCreateModal((prev) => ({ ...prev, open: true }))}
              className="gap-1.5 text-xs"
            >
              <Plus className="h-3.5 w-3.5" />
              <span>条码新建 Offer</span>
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => loadOffers(false)}
              loading={loading}
              className="gap-1.5 text-xs"
            >
              <RefreshCw className="h-3.5 w-3.5" />
              <span>刷新目录</span>
            </Button>
          </div>
        </CardContent>
      </Card>

      {/* Search + Status + Leadtime Stock filters */}
      <div className="space-y-3">
        <div className="flex flex-col lg:flex-row items-stretch lg:items-center gap-3">
          <div className="relative flex-1 w-full">
            <Search className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-muted-foreground" />
            <Input
              placeholder="本地秒搜全店商品标题、SKU、TSIN、Offer ID 或条形码 (Barcode)..."
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              className="pl-9 h-9 text-xs"
            />
          </div>

          <Tabs
            value={statusFilter}
            onValueChange={(v) => setStatusFilter(v as StatusFilter)}
            className="self-start lg:self-auto"
          >
            <TabsList className="h-9 p-0.5">
              <TabsTrigger value="all" className="text-xs h-8 px-2.5">
                全部 ({offers.length})
              </TabsTrigger>
              <TabsTrigger value="buyable" className="text-xs h-8 px-2.5">
                可售中 ({catalogCounts.buyable})
              </TabsTrigger>
              <TabsTrigger value="not_buyable" className="text-xs h-8 px-2.5">
                不可售 ({catalogCounts.notBuyable})
              </TabsTrigger>
              <TabsTrigger value="disabled" className="text-xs h-8 px-2.5">
                已停售 ({catalogCounts.disabled})
              </TabsTrigger>
            </TabsList>
          </Tabs>
        </div>

        {/* Leadtime stock quick filters + cross-page select all bar */}
        <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2.5 px-3.5 py-2.5 rounded-xl border border-border bg-card">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-xs text-muted-foreground mr-1 inline-flex items-center gap-1">
              <Truck className="h-3.5 w-3.5" />
              直邮库存筛选:
            </span>
            {(
              [
                { key: 'all', label: '全部库存', count: offers.length },
                { key: 'leadtime_zero', label: '直邮库存 = 0', count: catalogCounts.leadtimeZero },
                { key: 'both_zero', label: '直邮 = 0 且官方仓 = 0', count: catalogCounts.bothZero },
                { key: 'leadtime_positive', label: '直邮有货 (> 0)', count: catalogCounts.leadtimePositive },
              ] as const
            ).map((opt) => {
              const active = stockFilter === opt.key
              return (
                <button
                  key={opt.key}
                  type="button"
                  onClick={() => setStockFilter(opt.key)}
                  className={`px-2.5 py-1 rounded-md text-xs transition-colors cursor-pointer border ${
                    active
                      ? 'border-primary bg-primary/10 text-primary font-semibold'
                      : 'border-transparent bg-muted/50 text-muted-foreground hover:text-foreground hover:bg-muted'
                  }`}
                >
                  {opt.label} <span className="font-mono opacity-80">({opt.count})</span>
                </button>
              )
            })}
          </div>

          <div className="flex flex-wrap items-center gap-2 text-xs">
            <span className="text-muted-foreground">
              筛选 <strong className="text-foreground font-mono">{filteredItems.length}</strong> 件 · 已选{' '}
              <strong className="text-primary font-mono">{selectedIds.size}</strong> 件
            </span>
            <Button
              variant={allFilteredSelected ? 'secondary' : 'outline'}
              size="sm"
              disabled={filteredItems.length === 0}
              onClick={toggleAllFiltered}
              className="h-7 px-2.5 gap-1 text-xs"
            >
              <CheckSquare className="h-3.5 w-3.5" />
              <span>
                {allFilteredSelected
                  ? `取消全选筛选 (${filteredItems.length})`
                  : `全选筛选结果 (${filteredItems.length})`}
              </span>
            </Button>
            {selectedIds.size > 0 && (
              <Button
                variant="ghost"
                size="sm"
                onClick={() => setSelectedIds(new Set())}
                className="h-7 px-2 gap-1 text-xs text-muted-foreground"
              >
                <X className="h-3.5 w-3.5" />
                <span>清空</span>
              </Button>
            )}
          </div>
        </div>
      </div>

      {/* Catalog Table */}
      <Card className="overflow-hidden">
        <div className="overflow-x-auto">
          <Table>
            <TableHeader className="bg-muted/40">
              <TableRow>
                <TableHead className="w-10 text-center">
                  <input
                    type="checkbox"
                    aria-label="全选当前页"
                    checked={allPageSelected}
                    disabled={pagedItems.length === 0}
                    onChange={toggleCurrentPage}
                    className="h-3.5 w-3.5 rounded border-border accent-primary cursor-pointer align-middle"
                    title="全选 / 取消当前页"
                  />
                </TableHead>
                <TableHead className="w-12 text-center">图示</TableHead>
                <TableHead className="min-w-[240px]">商品标题 / TSIN</TableHead>
                <TableHead className="w-28 text-center">条形码 / SKU</TableHead>
                <TableHead className="w-24 text-center">在售价格</TableHead>
                <TableHead className="w-28 text-center">直邮库存</TableHead>
                <TableHead className="w-28 text-center">官方仓储量</TableHead>
                <TableHead className="w-24 text-center">状态</TableHead>
                <TableHead className="w-24 text-right pr-4">操作</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {loading ? (
                <TableRow>
                  <TableCell colSpan={9} className="py-16 text-center text-xs text-muted-foreground">
                    正在同步全店官方商品目录（用于精确筛选与批量补库存）...
                  </TableCell>
                </TableRow>
              ) : pagedItems.length === 0 ? (
                <TableRow>
                  <TableCell colSpan={9} className="py-16 text-center text-xs text-muted-foreground">
                    未检索到符合条件的官方商品
                  </TableCell>
                </TableRow>
              ) : (
                pagedItems.map((item) => {
                  const cptStock = item.stock_at_takealot?.find((s) => s.warehouse?.name === 'CPT')?.quantity_available || 0
                  const jhbStock = item.stock_at_takealot?.find((s) => s.warehouse?.name === 'JHB')?.quantity_available || 0
                  const dbnStock = item.stock_at_takealot?.find((s) => s.warehouse?.name === 'DBN')?.quantity_available || 0
                  const totalWhStock = getTakealotStockTotal(item)
                  const leadtimeTotal = getLeadtimeStockTotal(item)
                  const leadtimeTooltip =
                    (item.leadtime_stock || [])
                      .map((entry) => `${entry.merchant_warehouse?.name || `仓#${entry.merchant_warehouse?.warehouse_id}`}: ${entry.quantity_available}`)
                      .join(' / ') || '暂无自发货仓库存记录'
                  const isDisabled = item.status.toLowerCase().includes('disabled')
                  const isSelected = selectedIds.has(item.offer_id)

                  return (
                    <TableRow
                      key={item.offer_id}
                      className={`hover:bg-muted/40 transition-colors ${isSelected ? 'bg-primary/5' : ''}`}
                    >
                      {/* Selection Checkbox */}
                      <TableCell className="text-center py-2.5">
                        <input
                          type="checkbox"
                          checked={isSelected}
                          onChange={() => toggleRow(item.offer_id)}
                          aria-label={`选择商品 ${item.offer_id}`}
                          className="h-3.5 w-3.5 rounded border-border accent-primary cursor-pointer align-middle"
                        />
                      </TableCell>

                      {/* Thumbnail with HD modal trigger */}
                      <TableCell className="text-center py-2.5">
                        {item.image_url ? (
                          <div
                            onClick={() =>
                              setPreviewImage({
                                open: true,
                                imageUrl: item.image_url,
                                imageLargeUrl: item.image_large_url,
                                title: item.title,
                                tsin: item.tsin_id,
                              })
                            }
                            className="relative group cursor-pointer h-10 w-10 mx-auto rounded-lg overflow-hidden border border-border/80 bg-background flex items-center justify-center transition-all shadow-xs hover:ring-2 hover:ring-primary/40"
                          >
                            <img
                              src={item.image_url}
                              alt={item.title}
                              className="h-full w-full object-contain p-0.5 group-hover:scale-110 transition-transform duration-200"
                              loading="lazy"
                            />
                            <div className="absolute inset-0 bg-black/40 opacity-0 group-hover:opacity-100 flex items-center justify-center transition-opacity">
                              <ImageIcon className="h-3 w-3 text-white" />
                            </div>
                          </div>
                        ) : (
                          <div className="h-10 w-10 mx-auto rounded-lg bg-muted flex items-center justify-center text-muted-foreground text-[10px]">
                            无图
                          </div>
                        )}
                      </TableCell>

                      {/* Title & TSIN */}
                      <TableCell className="py-2.5">
                        <div className="space-y-1 max-w-[320px]">
                          <div className="font-medium text-foreground text-xs leading-snug line-clamp-2" title={item.title}>
                            {item.title}
                          </div>
                          <div className="flex flex-wrap items-center gap-2 text-[11px] text-muted-foreground font-mono">
                            <span>TSIN: {item.tsin_id}</span>
                            <span>OfferID: {item.offer_id}</span>
                            {item.offer_url && (
                              <a
                                href={item.offer_url}
                                target="_blank"
                                rel="noreferrer"
                                className="text-primary hover:underline inline-flex items-center gap-0.5"
                              >
                                <span>官网页面</span>
                                <ExternalLink className="h-2.5 w-2.5" />
                              </a>
                            )}
                          </div>
                        </div>
                      </TableCell>

                      {/* Barcode & SKU */}
                      <TableCell className="py-2.5 text-center font-mono text-[11px]">
                        <div className="text-foreground">{item.barcode || '-'}</div>
                        <div className="text-[10px] text-muted-foreground">{item.sku || '-'}</div>
                      </TableCell>

                      {/* Selling Price */}
                      <TableCell className="py-2.5 text-center">
                        <span className="font-bold font-mono text-xs text-foreground">
                          {formatCurrency(item.selling_price)}
                        </span>
                      </TableCell>

                      {/* Leadtime Stock (Direct Shipping) */}
                      <TableCell className="py-2.5 text-center font-mono" title={leadtimeTooltip}>
                        <div
                          className={`inline-flex items-center gap-1.5 px-2 py-0.5 rounded-md text-xs ${
                            leadtimeTotal === 0
                              ? 'bg-amber-500/15 text-amber-700 dark:text-amber-400 font-semibold'
                              : 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-400 font-semibold'
                          }`}
                        >
                          <Truck className="h-3 w-3" />
                          <span>{leadtimeTotal}</span>
                        </div>
                        <div className="text-[10px] text-muted-foreground mt-0.5">
                          {item.leadtime_days > 0 ? `备货 ${item.leadtime_days} 天` : '未设备货天数'}
                        </div>
                      </TableCell>

                      {/* Official Takealot Warehouse Stock breakdown */}
                      <TableCell className="py-2.5 text-center font-mono">
                        <div className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-md bg-muted/60 text-xs">
                          <Warehouse className="h-3 w-3 text-muted-foreground" />
                          <span className="font-semibold text-foreground">{totalWhStock}</span>
                        </div>
                        <div className="text-[10px] text-muted-foreground space-x-1.5 mt-0.5">
                          <span title="开普敦仓">C:{cptStock}</span>
                          <span title="约翰内斯堡仓">J:{jhbStock}</span>
                          <span title="德班仓">D:{dbnStock}</span>
                        </div>
                      </TableCell>

                      {/* Status */}
                      <TableCell className="py-2.5 text-center">
                        {renderStatusBadge(item.status)}
                      </TableCell>

                      {/* Actions */}
                      <TableCell className="py-2.5 text-right pr-4">
                        <div className="flex items-center justify-end gap-1">
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-7 w-7 text-muted-foreground hover:text-foreground"
                            onClick={() =>
                              setEditOffer({
                                open: true,
                                item,
                                sellingPrice: item.selling_price,
                                leadtimeDays: item.leadtime_days,
                                status: item.status,
                              })
                            }
                            title="修改售价与备货天数"
                          >
                            <Edit className="h-3.5 w-3.5" />
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon"
                            className={`h-7 w-7 ${
                              isDisabled
                                ? 'text-emerald-600 hover:text-emerald-700'
                                : 'text-amber-600 hover:text-amber-700'
                            }`}
                            loading={statusLoadingId === item.offer_id}
                            onClick={() => handleToggleStatus(item)}
                            title={isDisabled ? '重新启用/上架' : '停售/下架商品'}
                          >
                            {isDisabled ? <Power className="h-3.5 w-3.5" /> : <PowerOff className="h-3.5 w-3.5" />}
                          </Button>
                        </div>
                      </TableCell>
                    </TableRow>
                  )
                })
              )}
            </TableBody>
          </Table>
        </div>

        {/* Pagination Footer */}
        <div className="flex items-center justify-between p-3 border-t border-border bg-muted/20 text-xs text-muted-foreground">
          <div>
            筛选结果 {filteredItems.length} 个（全店 {total} 个）· 第 {safePage} / {totalPages} 页
          </div>
          <div className="flex items-center gap-1.5">
            <Button
              variant="outline"
              size="sm"
              disabled={safePage <= 1 || loading}
              onClick={() => setPage((p) => Math.max(1, p - 1))}
              className="h-7 px-2"
            >
              <ChevronLeft className="h-3.5 w-3.5" />
              <span>上一页</span>
            </Button>
            <Button
              variant="outline"
              size="sm"
              disabled={safePage >= totalPages || loading}
              onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
              className="h-7 px-2"
            >
              <span>下一页</span>
              <ChevronRight className="h-3.5 w-3.5" />
            </Button>
          </div>
        </div>
      </Card>

      {/* Batch Leadtime Stock Modal */}
      <BatchLeadtimeStockModal
        open={batchStockOpen}
        onClose={() => setBatchStockOpen(false)}
        storeId={storeInfo.id}
        storeName={storeInfo.name}
        selectedOffers={selectedOffers}
        warehouses={merchantWarehouses}
        onCompleted={() => loadOffers(true)}
      />

      {/* Edit Offer Modal */}
      <Dialog
        open={editOffer.open}
        onClose={() => setEditOffer({ open: false })}
        title="编辑官方商品 Offer 参数"
        description={`正在修改商品 TSIN: ${editOffer.item?.tsin_id} · OfferID: ${editOffer.item?.offer_id}`}
        maxWidth="md"
      >
        <div className="space-y-4 text-xs">
          <div>
            <div className="font-medium text-foreground mb-1">商品标题</div>
            <div className="p-2.5 rounded-lg bg-muted text-muted-foreground">{editOffer.item?.title}</div>
          </div>

          <div>
            <label className="block text-foreground font-medium mb-1">实际售价 (R)</label>
            <Input
              type="number"
              min="1"
              step="1"
              value={editOffer.sellingPrice ?? ''}
              onChange={(e) => setEditOffer((prev) => ({ ...prev, sellingPrice: Number(e.target.value) }))}
              className="h-8 text-xs font-mono font-bold text-primary"
            />
            <p className="mt-2 text-muted-foreground">底价与封顶价在自动竞价列表中配置，修改售价会保留已保存的价格保护范围。</p>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="block text-foreground font-medium mb-1">发货时限 (Leadtime Days)</label>
              <Input
                type="number"
                value={editOffer.leadtimeDays ?? ''}
                onChange={(e) => setEditOffer((prev) => ({ ...prev, leadtimeDays: parseInt(e.target.value) || 0 }))}
                className="h-8 text-xs font-mono"
              />
            </div>
            <div>
              <label className="block text-foreground font-medium mb-1">当前状态</label>
              <Input
                disabled
                value={editOffer.status || ''}
                className="h-8 text-xs bg-muted text-muted-foreground"
              />
            </div>
          </div>

          <div className="flex items-center justify-end gap-2 pt-2">
            <Button variant="outline" size="sm" onClick={() => setEditOffer({ open: false })}>
              取消
            </Button>
            <Button variant="default" size="sm" loading={editOffer.saving} onClick={handleEditSubmit}>
              保存并提交官方
            </Button>
          </div>
        </div>
      </Dialog>

      {/* Single Offer Inspector Dialog */}
      <Dialog
        open={inspectModal.open}
        onClose={() => setInspectModal({ open: false, query: '' })}
        title="官方单品速查 (Single Offer Inspector)"
        description="支持通过 Offer ID、条形码 (Barcode) 或商家 SKU 秒级调取 Takealot 官方实时 Offer 详情"
        maxWidth="xl"
      >
        <div className="space-y-4 text-xs">
          <div className="flex items-center gap-2">
            <Input
              placeholder="输入 Offer ID (如 226816605)、Barcode (如 MPTALX...) 或 SKU..."
              value={inspectModal.query}
              onChange={(e) => setInspectModal((prev) => ({ ...prev, query: e.target.value }))}
              onKeyDown={(e) => e.key === 'Enter' && handleInspectSubmit()}
              className="h-9 text-xs"
            />
            <Button
              variant="default"
              size="sm"
              onClick={handleInspectSubmit}
              loading={inspectModal.loading}
              className="whitespace-nowrap"
            >
              查询
            </Button>
          </div>

          {inspectModal.error && (
            <div className="p-3 rounded-lg bg-destructive/10 text-destructive border border-destructive/20">
              查询失败: {inspectModal.error}
            </div>
          )}

          {inspectModal.result && (
            <div className="rounded-xl border border-border p-4 bg-muted/20 space-y-3">
              <div className="flex items-start gap-3">
                {inspectModal.result.image_url && (
                  <img
                    src={inspectModal.result.image_url}
                    alt=""
                    className="h-14 w-14 object-contain rounded-lg border border-border bg-background p-1"
                  />
                )}
                <div className="flex-1 min-w-0">
                  <div className="font-semibold text-foreground text-sm line-clamp-2">
                    {inspectModal.result.title}
                  </div>
                  <div className="flex flex-wrap items-center gap-2 text-[11px] text-muted-foreground mt-1 font-mono">
                    <span>TSIN: {inspectModal.result.tsin_id}</span>
                    <span>Offer ID: {inspectModal.result.offer_id}</span>
                    <span>Barcode: {inspectModal.result.barcode}</span>
                    <span>SKU: {inspectModal.result.sku}</span>
                  </div>
                </div>
              </div>

              <div className="grid grid-cols-2 sm:grid-cols-4 gap-2 pt-2">
                <div className="p-2.5 rounded-lg bg-card border border-border text-center">
                  <div className="text-[10px] text-muted-foreground">官方售价</div>
                  <div className="font-bold text-sm text-foreground font-mono mt-0.5">
                    R {inspectModal.result.selling_price}
                  </div>
                </div>
                <div className="p-2.5 rounded-lg bg-card border border-border text-center">
                  <div className="text-[10px] text-muted-foreground">直邮库存</div>
                  <div className="font-bold text-sm text-foreground font-mono mt-0.5">
                    {Array.isArray(inspectModal.result.leadtime_stock)
                      ? inspectModal.result.leadtime_stock.reduce(
                          (s: number, e: any) => s + Math.max(0, Number(e?.quantity_available) || 0),
                          0
                        )
                      : 0}
                  </div>
                </div>
                <div className="p-2.5 rounded-lg bg-card border border-border text-center">
                  <div className="text-[10px] text-muted-foreground">官方仓总量</div>
                  <div className="font-bold text-sm text-foreground font-mono mt-0.5">
                    {inspectModal.result.stock_at_takealot_total ?? 0}
                  </div>
                </div>
                <div className="p-2.5 rounded-lg bg-card border border-border text-center">
                  <div className="text-[10px] text-muted-foreground">状态</div>
                  <div className="font-bold text-xs mt-0.5 text-foreground">
                    {inspectModal.result.status}
                  </div>
                </div>
              </div>
            </div>
          )}

          <div className="flex justify-end pt-2">
            <Button variant="outline" size="sm" onClick={() => setInspectModal({ open: false, query: '' })}>
              关闭
            </Button>
          </div>
        </div>
      </Dialog>

      {/* Create Offer by Barcode Dialog */}
      <Dialog
        open={createModal.open}
        onClose={() => setCreateModal((prev) => ({ ...prev, open: false }))}
        title="官方条形码新建 Offer (Create Offer by Barcode)"
        description="根据 Takealot 官方目录库中已有商品的 Barcode，直接创建该商品并在你的店铺上架"
        maxWidth="md"
      >
        <div className="space-y-3.5 text-xs">
          <div>
            <label className="block text-foreground font-medium mb-1">商品官方条形码 (Barcode) *</label>
            <Input
              placeholder="例如: MPTALX18729328-0 或厂商 EAN 条码"
              value={createModal.barcode}
              onChange={(e) => setCreateModal((prev) => ({ ...prev, barcode: e.target.value }))}
              className="h-8 text-xs font-mono"
            />
          </div>

          <div>
            <label className="block text-foreground font-medium mb-1">自定义商家 SKU (可选)</label>
            <Input
              placeholder="例如: MY-STORE-SKU-001 (留空则系统自动分配)"
              value={createModal.sku}
              onChange={(e) => setCreateModal((prev) => ({ ...prev, sku: e.target.value }))}
              className="h-8 text-xs font-mono"
            />
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="block text-foreground font-medium mb-1">销售价格 (R) *</label>
              <Input
                type="number"
                placeholder="例如: 399"
                value={createModal.sellingPrice}
                onChange={(e) => setCreateModal((prev) => ({ ...prev, sellingPrice: e.target.value }))}
                className="h-8 text-xs font-mono font-bold"
              />
            </div>
          </div>

          <div>
            <label className="block text-foreground font-medium mb-1">发货准备天数 (Leadtime Days)</label>
            <Input
              type="number"
              value={createModal.leadtimeDays}
              onChange={(e) => setCreateModal((prev) => ({ ...prev, leadtimeDays: e.target.value }))}
              className="h-8 text-xs font-mono"
            />
            <p className="text-[11px] text-muted-foreground mt-1">
              默认 7 天；若设置为 -1 则取消 Leadtime 限制
            </p>
          </div>

          <div className="flex justify-end gap-2 pt-2">
            <Button variant="outline" size="sm" onClick={() => setCreateModal((prev) => ({ ...prev, open: false }))}>
              取消
            </Button>
            <Button variant="default" size="sm" loading={createModal.submitting} onClick={handleCreateSubmit}>
              确认创建并上架
            </Button>
          </div>
        </div>
      </Dialog>

      {/* HD Image Preview Modal */}
      <ImagePreviewModal
        open={previewImage.open}
        onClose={() => setPreviewImage({ open: false })}
        imageUrl={previewImage.imageUrl}
        imageLargeUrl={previewImage.imageLargeUrl}
        title={previewImage.title}
        tsin={previewImage.tsin}
      />
    </div>
  )
}
