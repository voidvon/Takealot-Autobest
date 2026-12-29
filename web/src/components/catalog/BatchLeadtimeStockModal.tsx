import React, { useEffect, useMemo, useRef, useState } from 'react'
import { useWorkspaceApi } from '../../api/workspace'
import type { BatchStatusItem, OfficialOfferItem } from '../../types'
import { Dialog } from '../ui/dialog'
import { Button } from '../ui/button'
import { Input } from '../ui/input'
import { Badge } from '../ui/badge'
import { toast } from '../ui/use-toast'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '../ui/table'
import {
  AlertCircle,
  CheckCircle2,
  Loader2,
  PackagePlus,
  RefreshCw,
  Warehouse,
} from 'lucide-react'

export interface MerchantWarehouseOption {
  id: number
  name: string
}

export function getLeadtimeStockTotal(item: OfficialOfferItem): number {
  if (typeof item.leadtime_stock_total === 'number') {
    return item.leadtime_stock_total
  }
  return (item.leadtime_stock || []).reduce(
    (sum, entry) => sum + Math.max(0, entry.quantity_available || 0),
    0
  )
}

export function extractMerchantWarehouses(offers: OfficialOfferItem[]): MerchantWarehouseOption[] {
  const byId = new Map<number, string>()
  for (const offer of offers) {
    for (const entry of offer.leadtime_stock || []) {
      const id = entry.merchant_warehouse?.warehouse_id
      if (typeof id === 'number' && id > 0) {
        const name = entry.merchant_warehouse?.name?.trim() || `自发货仓 #${id}`
        if (!byId.has(id)) {
          byId.set(id, name)
        }
      }
    }
  }
  return Array.from(byId.entries()).map(([id, name]) => ({ id, name }))
}

function getWarehouseLeadtimeStock(item: OfficialOfferItem, warehouseId: number): number {
  const matched = (item.leadtime_stock || []).find(
    (entry) => entry.merchant_warehouse?.warehouse_id === warehouseId
  )
  if (matched) return Math.max(0, matched.quantity_available || 0)
  return 0
}

function isBatchTerminal(statusDesc: string, statusId?: number): boolean {
  if (typeof statusId === 'number' && statusId >= 3) return true
  const s = (statusDesc || '').toLowerCase()
  return (
    s.includes('complete') ||
    s.includes('fail') ||
    s.includes('error') ||
    s.includes('reject') ||
    s.includes('cancel')
  )
}

interface SubmittedBatchState {
  batchId: string
  itemCount: number
  statusId?: number
  status: string
  items: BatchStatusItem[]
  error?: string
  loading?: boolean
}

interface BatchLeadtimeStockModalProps {
  open: boolean
  onClose: () => void
  storeId?: string
  storeName?: string
  selectedOffers: OfficialOfferItem[]
  warehouses: MerchantWarehouseOption[]
  onCompleted?: () => void
}

const MAX_BATCH_CHUNK_SIZE = 1000

export const BatchLeadtimeStockModal: React.FC<BatchLeadtimeStockModalProps> = ({
  open,
  onClose,
  storeId,
  storeName,
  selectedOffers,
  warehouses,
  onCompleted,
}) => {
  const api = useWorkspaceApi()
  const storageKey = `takealot_merchant_warehouse_${storeId || 'default'}`

  const [mode, setMode] = useState<'set' | 'add'>('set')
  const [quantityInput, setQuantityInput] = useState('50')
  const [selectedWarehouseId, setSelectedWarehouseId] = useState<string>('')
  const [manualWarehouseMode, setManualWarehouseMode] = useState(false)
  const [updateLeadtimeDays, setUpdateLeadtimeDays] = useState(false)
  const [leadtimeDaysInput, setLeadtimeDaysInput] = useState('3')
  const [reenableOffers, setReenableOffers] = useState(false)

  const [submitting, setSubmitting] = useState(false)
  const [batches, setBatches] = useState<SubmittedBatchState[]>([])
  const [hasSubmitted, setHasSubmitted] = useState(false)

  const pollTimerRef = useRef<number | null>(null)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      if (pollTimerRef.current !== null) {
        window.clearInterval(pollTimerRef.current)
        pollTimerRef.current = null
      }
    }
  }, [])

  // Initialize modal state whenever it opens
  useEffect(() => {
    if (!open) {
      if (pollTimerRef.current !== null) {
        window.clearInterval(pollTimerRef.current)
        pollTimerRef.current = null
      }
      return
    }
    setBatches([])
    setHasSubmitted(false)
    setSubmitting(false)

    let savedId = ''
    try {
      savedId = window.localStorage.getItem(storageKey) || ''
    } catch {
      savedId = ''
    }

    if (warehouses.length > 0) {
      const savedMatch = warehouses.find((w) => String(w.id) === savedId)
      setSelectedWarehouseId(String(savedMatch ? savedMatch.id : warehouses[0].id))
      setManualWarehouseMode(false)
    } else {
      setSelectedWarehouseId(savedId)
      setManualWarehouseMode(true)
    }
  }, [open, storageKey, warehouses])

  const parsedWarehouseId = useMemo(() => {
    const n = Number(selectedWarehouseId.trim())
    return Number.isInteger(n) && n > 0 ? n : 0
  }, [selectedWarehouseId])

  const parsedQuantity = useMemo(() => {
    const n = Number(quantityInput.trim())
    return Number.isInteger(n) && n > 0 ? n : 0
  }, [quantityInput])

  const parsedLeadtimeDays = useMemo(() => {
    const n = Number(leadtimeDaysInput.trim())
    return Number.isInteger(n) && n > 0 ? n : 0
  }, [leadtimeDaysInput])

  const summaryStats = useMemo(() => {
    let zeroLeadtimeCount = 0
    let notBuyableCount = 0
    let disabledCount = 0
    for (const offer of selectedOffers) {
      if (getLeadtimeStockTotal(offer) === 0) zeroLeadtimeCount++
      const st = (offer.status || '').toLowerCase()
      if (st.includes('disabled')) disabledCount++
      else if (st.includes('not buyable')) notBuyableCount++
    }
    return { zeroLeadtimeCount, notBuyableCount, disabledCount }
  }, [selectedOffers])

  const refreshBatchesStatus = async (targetBatches: SubmittedBatchState[]) => {
    const updated = await Promise.all(
      targetBatches.map(async (b) => {
        if (isBatchTerminal(b.status, b.statusId)) {
          return b
        }
        try {
          const res = await api.getOfficialBatchStatus(b.batchId)
          const items = res.result || res.results || []
          return {
            ...b,
            statusId: res.status?.id,
            status: res.status?.description || b.status,
            items,
            error: undefined,
            loading: false,
          }
        } catch (err: any) {
          return {
            ...b,
            error: err?.message || '查询批处理状态失败',
            loading: false,
          }
        }
      })
    )
    if (!mountedRef.current) return
    setBatches(updated)
    if (updated.every((b) => isBatchTerminal(b.status, b.statusId))) {
      if (pollTimerRef.current !== null) {
        window.clearInterval(pollTimerRef.current)
        pollTimerRef.current = null
      }
    }
  }

  // Poll non-terminal batches every 2.5 seconds while modal is open
  useEffect(() => {
    if (!open || batches.length === 0) return
    const hasPending = batches.some((b) => !isBatchTerminal(b.status, b.statusId))
    if (!hasPending) {
      if (pollTimerRef.current !== null) {
        window.clearInterval(pollTimerRef.current)
        pollTimerRef.current = null
      }
      return
    }
    if (pollTimerRef.current !== null) {
      window.clearInterval(pollTimerRef.current)
    }
    pollTimerRef.current = window.setInterval(() => {
      refreshBatchesStatus(batches)
    }, 2500)
    return () => {
      if (pollTimerRef.current !== null) {
        window.clearInterval(pollTimerRef.current)
        pollTimerRef.current = null
      }
    }
  }, [open, batches])

  const handleSubmit = async () => {
    if (selectedOffers.length === 0) {
      toast.warning('请先勾选需要补库存的商品')
      return
    }
    if (parsedWarehouseId <= 0) {
      toast.warning('请填写有效的自发货仓库 ID (merchant_warehouse_id)')
      return
    }
    if (parsedQuantity <= 0) {
      toast.warning('请输入大于 0 的整数库存数量')
      return
    }
    if (updateLeadtimeDays && parsedLeadtimeDays <= 0) {
      toast.warning('请输入大于 0 的整数备货天数')
      return
    }

    try {
      window.localStorage.setItem(storageKey, String(parsedWarehouseId))
    } catch {
      // ignore storage failure
    }

    const payloadItems = selectedOffers.map((offer) => {
      const currentWhQty = getWarehouseLeadtimeStock(offer, parsedWarehouseId)
      const targetQty = mode === 'add' ? currentWhQty + parsedQuantity : parsedQuantity

      const entry: Record<string, any> = {
        offer_id: offer.offer_id,
        leadtime_stock: [
          {
            merchant_warehouse_id: parsedWarehouseId,
            quantity: targetQty,
          },
        ],
      }
      if (updateLeadtimeDays) {
        entry.leadtime_days = parsedLeadtimeDays
      }
      if (reenableOffers) {
        entry.status_action = 'Re-enable'
      }
      return entry
    })

    setSubmitting(true)
    const createdBatches: SubmittedBatchState[] = []
    try {
      for (let i = 0; i < payloadItems.length; i += MAX_BATCH_CHUNK_SIZE) {
        const chunk = payloadItems.slice(i, i + MAX_BATCH_CHUNK_SIZE)
        const res = await api.createOfficialBatch(chunk, 'batch_leadtime_stock')
        createdBatches.push({
          batchId: String(res.batch_id),
          itemCount: chunk.length,
          statusId: res.status?.id,
          status: res.status?.description || 'Pending',
          items: [],
          loading: true,
        })
      }
      setBatches(createdBatches)
      setHasSubmitted(true)
      toast.success(
        `已提交 ${payloadItems.length} 件商品的直邮库存更新`,
        `共 ${createdBatches.length} 个官方批处理任务，正在自动追踪处理进度`
      )
      // Trigger an immediate status check shortly after submission
      window.setTimeout(() => {
        if (mountedRef.current) {
          refreshBatchesStatus(createdBatches)
        }
      }, 1200)
    } catch (err: any) {
      if (api.signal.aborted) return
      if (createdBatches.length > 0) {
        setBatches(createdBatches)
        setHasSubmitted(true)
      }
      toast.error('提交批量补库存失败', err?.message || '请检查店铺 API Key 及网络状态')
    } finally {
      setSubmitting(false)
    }
  }

  const handleCloseModal = () => {
    if (hasSubmitted && onCompleted) {
      onCompleted()
    }
    onClose()
  }

  const aggregateResults = useMemo(() => {
    let successCount = 0
    let failCount = 0
    const failedItems: Array<{
      batchId: string
      offerId?: number
      sku?: string
      errors: Array<{ code: string; message: string }>
    }> = []

    for (const b of batches) {
      for (const item of b.items) {
        if (item.validation_errors && item.validation_errors.length > 0) {
          failCount++
          failedItems.push({
            batchId: b.batchId,
            offerId: item.offer?.offer_id,
            sku: item.offer?.sku,
            errors: item.validation_errors,
          })
        } else {
          successCount++
        }
      }
    }
    return { successCount, failCount, failedItems }
  }, [batches])

  const allTerminal =
    batches.length > 0 && batches.every((b) => isBatchTerminal(b.status, b.statusId))

  const sampleOffer = selectedOffers[0]
  const sampleBefore = sampleOffer && parsedWarehouseId > 0
    ? getWarehouseLeadtimeStock(sampleOffer, parsedWarehouseId)
    : sampleOffer
    ? getLeadtimeStockTotal(sampleOffer)
    : 0
  const sampleAfter = mode === 'add' ? sampleBefore + parsedQuantity : parsedQuantity

  return (
    <Dialog
      open={open}
      onClose={handleCloseModal}
      title="批量增加直邮库存 (Leadtime Stock)"
      description={
        storeName
          ? `当前店铺：${storeName} · 通过 Takealot 官方 /v2/offers/batch 异步队列批量更新，不会修改售价或 RRP`
          : '通过 Takealot 官方 /v2/offers/batch 异步队列批量更新直邮库存，不会修改售价或 RRP'
      }
      maxWidth="2xl"
    >
      <div className="space-y-4 text-xs">
        {!hasSubmitted ? (
          <>
            {/* Selected summary */}
            <div className="flex flex-wrap items-center justify-between gap-2 p-3 rounded-xl bg-muted/50 border border-border">
              <div className="flex items-center gap-2">
                <PackagePlus className="h-4 w-4 text-primary" />
                <span className="font-semibold text-foreground">
                  已勾选 {selectedOffers.length} 个商品
                </span>
              </div>
              <div className="flex flex-wrap items-center gap-2 text-[11px] text-muted-foreground">
                <span>直邮 0 库存: <strong className="text-foreground font-mono">{summaryStats.zeroLeadtimeCount}</strong></span>
                <span>不可售: <strong className="text-foreground font-mono">{summaryStats.notBuyableCount}</strong></span>
                <span>已停售: <strong className="text-foreground font-mono">{summaryStats.disabledCount}</strong></span>
              </div>
            </div>

            {/* Warehouse ID selection */}
            <div className="space-y-1.5">
              <div className="flex items-center justify-between">
                <label className="text-foreground font-medium flex items-center gap-1.5">
                  <Warehouse className="h-3.5 w-3.5 text-muted-foreground" />
                  <span>自发货仓库 (merchant_warehouse_id)</span>
                </label>
                {warehouses.length > 0 && (
                  <button
                    type="button"
                    onClick={() => setManualWarehouseMode((v) => !v)}
                    className="text-[11px] text-primary hover:underline cursor-pointer"
                  >
                    {manualWarehouseMode ? '切换回自动识别列表' : '手动输入仓库 ID'}
                  </button>
                )}
              </div>

              {!manualWarehouseMode && warehouses.length > 0 ? (
                <div className="flex flex-wrap gap-2">
                  {warehouses.map((wh) => {
                    const active = String(wh.id) === selectedWarehouseId
                    return (
                      <button
                        key={wh.id}
                        type="button"
                        onClick={() => setSelectedWarehouseId(String(wh.id))}
                        className={`px-3 py-1.5 rounded-lg border text-xs transition-colors cursor-pointer ${
                          active
                            ? 'border-primary bg-primary/10 text-primary font-semibold'
                            : 'border-border bg-background text-foreground hover:bg-muted/50'
                        }`}
                      >
                        {wh.name} <span className="font-mono opacity-80">(ID: {wh.id})</span>
                      </button>
                    )
                  })}
                </div>
              ) : (
                <div className="space-y-1">
                  <Input
                    type="number"
                    min="1"
                    step="1"
                    placeholder="请输入 Takealot 商家仓库 ID（正整数，如 9058）"
                    value={selectedWarehouseId}
                    onChange={(e) => setSelectedWarehouseId(e.target.value)}
                    className="h-9 text-xs font-mono"
                  />
                  <p className="text-[11px] text-muted-foreground">
                    {warehouses.length === 0
                      ? '当前目录未检测到仓库 ID（可能因直邮解封后 leadtime_stock 为空）。请前往 Takealot 卖家后台 API Integrations → Seller API → Offers 查看您的 merchant_warehouse_id，填写一次后会自动记住。'
                      : '将向您指定的 merchant_warehouse_id 写入直邮库存并记住该 ID。'}
                  </p>
                </div>
              )}
            </div>

            {/* Stock update mode & quantity */}
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <label className="block text-foreground font-medium">库存更新方式</label>
                <div className="grid grid-cols-2 gap-2">
                  <button
                    type="button"
                    onClick={() => setMode('set')}
                    className={`px-2.5 py-2 rounded-lg border text-xs text-center transition-colors cursor-pointer ${
                      mode === 'set'
                        ? 'border-primary bg-primary/10 text-primary font-semibold'
                        : 'border-border bg-background text-muted-foreground hover:text-foreground'
                    }`}
                  >
                    统一设为指定值
                  </button>
                  <button
                    type="button"
                    onClick={() => setMode('add')}
                    className={`px-2.5 py-2 rounded-lg border text-xs text-center transition-colors cursor-pointer ${
                      mode === 'add'
                        ? 'border-primary bg-primary/10 text-primary font-semibold'
                        : 'border-border bg-background text-muted-foreground hover:text-foreground'
                    }`}
                  >
                    在原库存上增加 (+N)
                  </button>
                </div>
              </div>

              <div className="space-y-1.5">
                <label className="block text-foreground font-medium">
                  {mode === 'set' ? '目标直邮库存数量' : '每个商品增加数量 (+)'}
                </label>
                <Input
                  type="number"
                  min="1"
                  step="1"
                  value={quantityInput}
                  onChange={(e) => setQuantityInput(e.target.value)}
                  placeholder="例如 50"
                  className="h-9 text-xs font-mono font-bold text-primary"
                />
              </div>
            </div>

            {sampleOffer && parsedQuantity > 0 && (
              <div className="px-3 py-2 rounded-lg bg-muted/40 border border-border/70 text-[11px] text-muted-foreground flex items-center justify-between gap-2">
                <span className="truncate">
                  示例预览（Offer <span className="font-mono text-foreground">{sampleOffer.offer_id}</span>）：
                </span>
                <span className="font-mono shrink-0">
                  直邮库存 {sampleBefore} → <strong className="text-emerald-600 dark:text-emerald-400">{sampleAfter}</strong>
                </span>
              </div>
            )}

            {/* Optional leadtime_days & Re-enable */}
            <div className="p-3 rounded-xl border border-border space-y-2.5 bg-muted/20">
              <div className="font-medium text-foreground">可选连带恢复项（直邮解封后按需勾选）</div>

              <div className="flex flex-wrap items-center justify-between gap-3">
                <label className="inline-flex items-center gap-2 cursor-pointer select-none">
                  <input
                    type="checkbox"
                    checked={updateLeadtimeDays}
                    onChange={(e) => setUpdateLeadtimeDays(e.target.checked)}
                    className="h-3.5 w-3.5 rounded border-border accent-primary cursor-pointer"
                  />
                  <span className="text-foreground">同时设置备货天数 (leadtime_days)</span>
                </label>
                {updateLeadtimeDays && (
                  <div className="flex items-center gap-1.5">
                    <Input
                      type="number"
                      min="1"
                      max="30"
                      step="1"
                      value={leadtimeDaysInput}
                      onChange={(e) => setLeadtimeDaysInput(e.target.value)}
                      className="h-7 w-20 text-xs font-mono text-center"
                    />
                    <span className="text-muted-foreground">天</span>
                  </div>
                )}
              </div>

              <label className="flex items-center gap-2 cursor-pointer select-none">
                <input
                  type="checkbox"
                  checked={reenableOffers}
                  onChange={(e) => setReenableOffers(e.target.checked)}
                  className="h-3.5 w-3.5 rounded border-border accent-primary cursor-pointer"
                />
                <span className="text-foreground">
                  同时重新启用上架 (<code className="font-mono text-[11px]">status_action: &quot;Re-enable&quot;</code>)
                </span>
              </label>
            </div>

            <div className="flex items-center justify-end gap-2 pt-2">
              <Button variant="outline" size="sm" onClick={handleCloseModal} disabled={submitting}>
                取消
              </Button>
              <Button
                variant="default"
                size="sm"
                loading={submitting}
                disabled={selectedOffers.length === 0 || parsedWarehouseId <= 0 || parsedQuantity <= 0}
                onClick={handleSubmit}
                className="gap-1.5"
              >
                <PackagePlus className="h-3.5 w-3.5" />
                <span>确认提交 ({selectedOffers.length} 件)</span>
              </Button>
            </div>
          </>
        ) : (
          /* Batch Submission Progress & Result View */
          <div className="space-y-4">
            <div className="p-3.5 rounded-xl bg-muted/40 border border-border space-y-2.5">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  {allTerminal ? (
                    <CheckCircle2 className="h-4 w-4 text-emerald-500" />
                  ) : (
                    <Loader2 className="h-4 w-4 text-primary animate-spin" />
                  )}
                  <span className="font-semibold text-foreground">
                    {allTerminal ? '官方批处理队列已处理完成' : 'Takealot 官方队列正在处理中...'}
                  </span>
                </div>
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => refreshBatchesStatus(batches)}
                  className="h-7 gap-1 text-xs"
                >
                  <RefreshCw className="h-3 w-3" />
                  <span>刷新进度</span>
                </Button>
              </div>

              <div className="space-y-1.5">
                {batches.map((b) => (
                  <div
                    key={b.batchId}
                    className="flex flex-wrap items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg bg-background border border-border/60"
                  >
                    <div className="flex items-center gap-2 font-mono text-[11px]">
                      <span className="text-muted-foreground">Batch ID:</span>
                      <span className="font-bold text-foreground">{b.batchId}</span>
                      <span className="text-muted-foreground">({b.itemCount} 件)</span>
                    </div>
                    <div className="flex items-center gap-2">
                      {b.error && (
                        <span className="text-[11px] text-destructive">{b.error}</span>
                      )}
                      <Badge
                        variant={
                          b.status.toLowerCase().includes('complete')
                            ? 'success'
                            : b.status.toLowerCase().includes('fail') || b.status.toLowerCase().includes('error')
                            ? 'destructive'
                            : 'warning'
                        }
                        className="text-[10px]"
                      >
                        {b.status}
                      </Badge>
                    </div>
                  </div>
                ))}
              </div>

              {(aggregateResults.successCount > 0 || aggregateResults.failCount > 0) && (
                <div className="flex items-center gap-4 pt-1 text-[11px]">
                  <span className="text-emerald-600 dark:text-emerald-400 font-medium">
                    成功：{aggregateResults.successCount} 件
                  </span>
                  <span className={aggregateResults.failCount > 0 ? 'text-destructive font-medium' : 'text-muted-foreground'}>
                    失败：{aggregateResults.failCount} 件
                  </span>
                </div>
              )}
            </div>

            {aggregateResults.failedItems.length > 0 && (
              <div className="space-y-1.5">
                <div className="font-medium text-destructive flex items-center gap-1.5">
                  <AlertCircle className="h-3.5 w-3.5" />
                  <span>以下商品校验未通过 ({aggregateResults.failedItems.length} 件)</span>
                </div>
                <div className="max-h-[260px] overflow-y-auto rounded-xl border border-border">
                  <Table>
                    <TableHeader className="bg-muted/40">
                      <TableRow>
                        <TableHead className="w-28">Offer ID</TableHead>
                        <TableHead className="w-32">SKU</TableHead>
                        <TableHead>Takealot 错误原因</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {aggregateResults.failedItems.map((fi, idx) => (
                        <TableRow key={`${fi.batchId}-${fi.offerId || idx}`}>
                          <TableCell className="font-mono text-xs">{fi.offerId || '-'}</TableCell>
                          <TableCell className="font-mono text-xs text-muted-foreground">{fi.sku || '-'}</TableCell>
                          <TableCell className="text-xs text-destructive space-y-0.5">
                            {fi.errors.map((e, eIdx) => (
                              <div key={eIdx}>[{e.code}] {e.message}</div>
                            ))}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </div>
              </div>
            )}

            <div className="flex items-center justify-end gap-2 pt-2">
              <Button variant="default" size="sm" onClick={handleCloseModal}>
                完成并刷新目录
              </Button>
            </div>
          </div>
        )}
      </div>
    </Dialog>
  )
}
