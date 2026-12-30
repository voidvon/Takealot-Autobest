import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import {
  Activity, ArrowUpRight, ChartNoAxesCombined, ExternalLink, Fingerprint, Globe, KeyRound,
  Moon, MoreHorizontal, Network, Play, Plus, Radar, RefreshCw, Search, Settings, ShieldCheck,
  SlidersHorizontal, Square, Store, Sun, UserRound,
} from 'lucide-react'
import { api } from '../../api/client'
import type {
  AntBrowserStatusSnapshot, ProxyNode, ProxyPoolStatus, StoreIPCheckResult, StoreSummary,
} from '../../types'
import { workspaceHash } from '../../lib/routes'
import { cn } from '../../lib/utils'
import { AntBrowserSettingsPanel } from '../antbrowser/AntBrowserSettingsPanel'
import { ProxyPoolModal } from '../proxypool/ProxyPoolModal'
import { KernelDownloadWidget } from './KernelDownloadWidget'
import { WindowControls } from '../layout/WindowControls'
import { WindowsControls } from '../layout/WindowsControls'
import { Badge } from '../ui/badge'
import { Button } from '../ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '../ui/card'
import { Dialog } from '../ui/dialog'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '../ui/dropdown-menu'
import { Input } from '../ui/input'
import {
  Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectSeparator,
  SelectTrigger, SelectValue,
} from '../ui/select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '../ui/table'
import { Tabs, TabsList, TabsTrigger } from '../ui/tabs'
import { toast } from '../ui/use-toast'
import { filterStores, storeFilters, type StoreFilter } from './storeFilters'

interface ManagementCenterProps {
  stores: StoreSummary[] | null
  error: string
  version: string
  hasUpdate: boolean
  darkMode: boolean
  onToggleDarkMode: () => void
  onOpenAccount: () => void
  onOpenUpdate: () => void
  onRefresh: () => void
  onCreate: () => void
  onEdit: (store: StoreSummary) => void
}

export function ManagementCenter({
  stores, error, version, hasUpdate, darkMode, onToggleDarkMode,
  onOpenAccount, onOpenUpdate, onRefresh, onCreate, onEdit,
}: ManagementCenterProps) {
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState<StoreFilter>('all')
  const [settings, setSettings] = useState(false)
  const [proxyPoolOpen, setProxyPoolOpen] = useState(false)
  const [antStatus, setAntStatus] = useState<AntBrowserStatusSnapshot | null>(null)
  const [proxyPool, setProxyPool] = useState<ProxyPoolStatus | null>(null)
  const [busyStoreId, setBusyStoreId] = useState<string | null>(null)
  const [updatingProxyStoreId, setUpdatingProxyStoreId] = useState<string | null>(null)
  const [checkingIPStoreId, setCheckingIPStoreId] = useState<string | null>(null)
  const [ipChecks, setIPChecks] = useState<Record<string, StoreIPCheckResult>>({})
  const autoDownloadChromeRef = useRef(false)
  const autoDownloadSingBoxRef = useRef(false)

  const visible = filterStores(stores ?? [], filter, query)
  const noDrag = { '--wails-draggable': 'no-drag', WebkitAppRegion: 'no-drag' } as CSSProperties

  useEffect(() => {
    try {
      sessionStorage.setItem('takealot_management_host', '1')
    } catch {
      // ignore storage errors in private mode
    }
  }, [])

  const refreshAntStatus = useCallback(async (signal?: AbortSignal) => {
    if (!stores) return
    try {
      const snap = await api.getAntBrowserStatus(signal)
      if (!signal?.aborted) setAntStatus(snap)
    } catch {
      // Keep last known snapshot when offline or unauthenticated.
    }
  }, [stores !== null])

  const refreshProxyPool = useCallback(async (signal?: AbortSignal) => {
    if (!stores) return
    try {
      const snap = await api.getProxyPoolStatus(signal)
      if (!signal?.aborted) setProxyPool(snap)
    } catch {
      // Keep last known proxy pool state.
    }
  }, [stores !== null])

  const kernelDownloading =
    antStatus?.kernel?.status === 'checking' ||
    antStatus?.kernel?.status === 'downloading' ||
    antStatus?.kernel?.status === 'extracting'

  const singBoxDownloading =
    proxyPool?.kernel?.status === 'checking' ||
    proxyPool?.kernel?.status === 'downloading' ||
    proxyPool?.kernel?.status === 'extracting'

  useEffect(() => {
    if (!stores) {
      setAntStatus(null)
      setProxyPool(null)
      return
    }
    const controller = new AbortController()
    refreshAntStatus(controller.signal)
    refreshProxyPool(controller.signal)
    const timer = setInterval(() => {
      if (!document.hidden) {
        refreshAntStatus(controller.signal)
        if (singBoxDownloading) refreshProxyPool(controller.signal)
      }
    }, kernelDownloading || singBoxDownloading ? 900 : 10000)
    return () => {
      controller.abort()
      clearInterval(timer)
    }
  }, [stores !== null, kernelDownloading, singBoxDownloading, refreshAntStatus, refreshProxyPool])

  const proxyNodesById = useMemo(() => {
    const map = new Map<string, ProxyNode>()
    for (const node of proxyPool?.nodes ?? []) {
      map.set(node.id, node)
    }
    return map
  }, [proxyPool?.nodes])

  const proxyGroups = useMemo(() => {
    const groups: Array<{ id: string; name: string; nodes: ProxyNode[] }> = []
    const bySub = new Map<string, { id: string; name: string; nodes: ProxyNode[] }>()
    for (const node of proxyPool?.nodes ?? []) {
      const gid = node.subscription_id || '_manual_'
      let grp = bySub.get(gid)
      if (!grp) {
        grp = { id: gid, name: node.subscription_name || '已导入节点', nodes: [] }
        bySub.set(gid, grp)
        groups.push(grp)
      }
      grp.nodes.push(node)
    }
    return groups
  }, [proxyPool?.nodes])

  const handleAssignProxy = async (store: StoreSummary, value: string) => {
    if (value === '__manage_pool__') {
      setProxyPoolOpen(true)
      return
    }
    if (updatingProxyStoreId) return

    const wasRunning = antStatus?.stores?.[store.id]?.running ?? false
    let patch: { id: string; proxy_node_id: string; proxy_url?: string }
    let label: string

    if (value === '__direct__') {
      patch = {
        id: store.id,
        proxy_node_id: '',
        ...(store.has_manual_proxy ? { proxy_url: '' } : {}),
      }
      label = '直连（本机网络）'
    } else if (value === '__manual__') {
      patch = { id: store.id, proxy_node_id: '' }
      label = '手动代理'
    } else if (value.startsWith('node:')) {
      const nodeId = value.slice(5)
      const node = proxyNodesById.get(nodeId)
      if (!node) {
        toast.error('所选代理节点不存在', '请刷新代理池或重新导入订阅')
        return
      }
      patch = { id: store.id, proxy_node_id: nodeId }
      label = `${node.name} (${node.type.toUpperCase()})`
    } else {
      return
    }

    setUpdatingProxyStoreId(store.id)
    try {
      await api.updateStore({
        ...patch,
        expected_proxy: {
          proxy_node_id: store.proxy_node_id ?? '',
          has_manual_proxy: !!store.has_manual_proxy,
        },
      })
      setIPChecks(prev => {
        if (!prev[store.id]) return prev
        const next = { ...prev }
        delete next[store.id]
        return next
      })
      toast.success(
        `已为「${store.name}」切换代理出口`,
        wasRunning ? `${label} · 运行中的浏览器实例已重置，重新启动后生效` : label
      )
      await Promise.all([Promise.resolve(onRefresh()), refreshAntStatus(), refreshProxyPool()])
    } catch (err) {
      toast.error('切换代理失败', err instanceof Error ? err.message : String(err))
    } finally {
      setUpdatingProxyStoreId(null)
    }
  }

  const handleDownloadChromeKernel = useCallback(async (useProxy: boolean, silent = false) => {
    try {
      await api.downloadAntBrowserKernel({ proxy: useProxy })
      await refreshAntStatus()
    } catch (err) {
      if (!silent) {
        toast.error('下载指纹浏览器内核失败', err instanceof Error ? err.message : String(err))
      }
    }
  }, [refreshAntStatus])

  const handleDownloadSingBoxKernel = useCallback(async (useProxy: boolean, silent = false) => {
    try {
      await api.downloadSingBoxKernel({ proxy: useProxy })
      await refreshProxyPool()
    } catch (err) {
      if (!silent) {
        toast.error('下载 sing-box 内核失败', err instanceof Error ? err.message : String(err))
      }
    }
  }, [refreshProxyPool])

  // Auto-download missing kernels when opening Management Center so beginners
  // never have to hunt for setup buttons. Progress shows in the bottom-right widget.
  useEffect(() => {
    if (!antStatus?.kernel || autoDownloadChromeRef.current) return
    if (!antStatus.kernel.installed && antStatus.kernel.status === 'idle') {
      autoDownloadChromeRef.current = true
      handleDownloadChromeKernel(true, true)
    }
  }, [antStatus?.kernel?.installed, antStatus?.kernel?.status, handleDownloadChromeKernel])

  useEffect(() => {
    if (!proxyPool?.kernel || autoDownloadSingBoxRef.current) return
    if (!proxyPool.kernel.installed && proxyPool.kernel.status === 'idle') {
      autoDownloadSingBoxRef.current = true
      handleDownloadSingBoxKernel(true, true)
    }
  }, [proxyPool?.kernel?.installed, proxyPool?.kernel?.status, handleDownloadSingBoxKernel])

  const handleCheckStoreIP = async (store: StoreSummary) => {
    if (checkingIPStoreId) return
    setCheckingIPStoreId(store.id)
    try {
      const { result } = await api.checkStoreIP(store.id)
      setIPChecks(prev => ({ ...prev, [store.id]: result }))
      const loc = [result.country, result.city].filter(Boolean).join(' · ')
      toast.success(
        `「${store.name}」出口 IP 正常`,
        `${result.ip}${loc ? ` (${loc})` : ''} · ${result.latency_ms}ms · ${result.proxy_label}`
      )
    } catch (err) {
      toast.error(`「${store.name}」出口 IP 检测失败`, err instanceof Error ? err.message : String(err))
    } finally {
      setCheckingIPStoreId(null)
    }
  }

  const handleLaunchAnt = async (store: StoreSummary, target: 'default' | 'seller' | 'check' = 'default') => {
    if (busyStoreId) return
    setBusyStoreId(store.id)
    try {
      const { result } = await api.launchAntBrowser(store.id, target)
      toast.success(
        target === 'seller'
          ? '已在独立指纹浏览器打开卖家后台'
          : target === 'check'
            ? '已在独立指纹浏览器打开 IP / 指纹检测页'
            : result.created ? '已创建并启动独立指纹浏览器实例' : '已启动独立指纹浏览器实例',
        `${store.name} · ${result.launch_code || result.profile_name}`
      )
      await Promise.all([refreshAntStatus(), Promise.resolve(onRefresh())])
    } catch (err) {
      toast.error('无法启动指纹浏览器实例', err instanceof Error ? err.message : String(err))
    } finally {
      setBusyStoreId(null)
    }
  }

  const handleStopAnt = async (store: StoreSummary) => {
    if (busyStoreId) return
    setBusyStoreId(store.id)
    try {
      await api.stopAntBrowser(store.id)
      toast.info('已停止指纹浏览器实例', store.name)
      await refreshAntStatus()
    } catch (err) {
      toast.error('停止指纹浏览器实例失败', err instanceof Error ? err.message : String(err))
    } finally {
      setBusyStoreId(null)
    }
  }

  const handleVerifyAnt = async (store: StoreSummary) => {
    if (busyStoreId) return
    setBusyStoreId(store.id)
    try {
      const res = await api.verifyAntBrowser(store.id)
      toast.success('指纹浏览器验证已恢复', `${store.name} · ${res.message}`)
      await Promise.all([refreshAntStatus(), Promise.resolve(onRefresh())])
    } catch (err) {
      toast.error('指纹浏览器会话检查未通过', err instanceof Error ? err.message : String(err))
    } finally {
      setBusyStoreId(null)
    }
  }

  const totalCount = stores?.length ?? 0
  const runningRepriceCount = stores ? stores.filter(storeFilters.running.matches).length : 0
  const pendingApiCount = stores ? stores.filter(storeFilters.pending.matches).length : 0
  const runningBrowserCount = antStatus
    ? Object.values(antStatus.stores).filter(st => st.running).length
    : 0

  const quickTabValue = filter === 'all' || filter === 'running' || filter === 'pending' ? filter : ''

  return (
    <>
      <header
        className="sticky top-0 z-40 flex h-14 shrink-0 items-center justify-between gap-3 border-b border-border bg-background/95 backdrop-blur-sm px-4 sm:px-6 select-none"
        style={{ '--wails-draggable': 'drag', WebkitAppRegion: 'drag' } as CSSProperties}
        onDoubleClick={() => (window as any).runtime?.WindowToggleMaximise?.()}
      >
        <div className="flex items-center gap-2.5 min-w-0" style={noDrag} onDoubleClick={e => e.stopPropagation()}>
          <WindowControls />
          <div className="flex h-8 w-8 items-center justify-center shrink-0 rounded-lg border border-border bg-muted/60 text-foreground font-semibold text-xs shadow-xs">
            <Store className="h-4 w-4 text-primary" />
          </div>
          <div className="hidden sm:flex items-center gap-2 text-sm min-w-0">
            <span className="font-semibold tracking-tight text-foreground truncate">Takealot 掌柜</span>
            <span className="text-muted-foreground/40">/</span>
            <span className="text-xs font-medium text-muted-foreground">管理中心</span>
          </div>
          <Badge
            variant="secondary"
            onClick={onOpenUpdate}
            className="hidden lg:inline-flex text-[10px] font-mono px-1.5 h-5 cursor-pointer hover:bg-muted/80 transition-colors"
            title="点击查看更新"
          >
            v{version.replace(/^v/, '')}
          </Badge>
        </div>

        <nav className="flex items-center gap-1.5 shrink-0" style={noDrag} onDoubleClick={e => e.stopPropagation()}>
          <Button
            variant="outline"
            size="sm"
            onClick={() => setProxyPoolOpen(true)}
            className="h-8 gap-1.5 text-xs font-normal border-border/80"
            title={proxyPool?.kernel?.installed
              ? `sing-box ${proxyPool.kernel.version || ''} 已就绪 · 共 ${proxyPool.nodes.length} 个代理节点`
              : '打开 sing-box 代理池管理（导入订阅、选择节点）'}
          >
            <span className={cn('h-2 w-2 rounded-full', proxyPool?.kernel?.installed ? 'bg-emerald-500' : 'bg-amber-500')} />
            <Network className="h-3.5 w-3.5 text-muted-foreground" />
            <span className="hidden md:inline text-foreground">代理池</span>
            {(proxyPool?.nodes?.length ?? 0) > 0 && (
              <Badge variant="secondary" className="text-[10px] font-mono px-1.5 h-4">
                {proxyPool?.nodes.length}
              </Badge>
            )}
          </Button>
          {antStatus && (
            <Button
              variant="outline"
              size="sm"
              onClick={() => setSettings(true)}
              className="h-8 gap-2 text-xs font-normal border-border/80"
              title={antStatus.connected
                ? '内置 Fingerprint Chromium 内核已就绪'
                : (antStatus.error || '指纹浏览器内核尚未安装，点击配置')}
            >
              <span className={cn('h-2 w-2 rounded-full', antStatus.connected ? 'bg-emerald-500' : 'bg-amber-500')} />
              <Globe className="h-3.5 w-3.5 text-muted-foreground" />
              <span className="hidden md:inline text-foreground">
                {antStatus.connected
                  ? '指纹内核已就绪'
                  : kernelDownloading
                    ? `下载中 ${antStatus.kernel?.percent ?? 0}%`
                    : '需下载内核'}
              </span>
            </Button>
          )}
          <Button variant="ghost" size="sm" className="h-8 text-xs gap-1.5" asChild>
            <a href={workspaceHash('all')}>
              <ChartNoAxesCombined className="h-3.5 w-3.5" />
              <span className="hidden sm:inline">跨店汇总</span>
            </a>
          </Button>
          <Button variant="ghost" size="sm" className="h-8 text-xs gap-1.5" onClick={onOpenAccount} aria-label="会员">
            <UserRound className="h-3.5 w-3.5" />
            <span className="hidden sm:inline">会员</span>
          </Button>
          <Button
            variant="ghost"
            size="icon"
            className="h-8 w-8 text-muted-foreground hover:text-foreground"
            onClick={onToggleDarkMode}
            title={darkMode ? '切换为明亮模式' : '切换为暗色模式'}
            aria-label={darkMode ? '切换为明亮模式' : '切换为暗色模式'}
          >
            {darkMode ? <Sun className="h-3.5 w-3.5" /> : <Moon className="h-3.5 w-3.5" />}
          </Button>
          <Button variant="ghost" size="sm" className="h-8 text-xs gap-1.5 relative" onClick={() => setSettings(true)} aria-label="全局设置">
            <Settings className="h-3.5 w-3.5" />
            <span className="hidden sm:inline">全局设置</span>
            {hasUpdate && <span className="h-1.5 w-1.5 rounded-full bg-primary" title="有新版本" />}
          </Button>
          <WindowsControls />
        </nav>
      </header>

      <main className="flex-1 overflow-y-auto bg-background">
        <div className="mx-auto max-w-[1280px] px-4 py-6 sm:px-6 lg:px-8 space-y-6">
          {/* Page Header */}
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-4">
            <div>
              <h1 className="text-xl sm:text-2xl font-bold tracking-tight text-foreground">
                店铺实例管理中心
              </h1>
              <p className="text-xs sm:text-sm text-muted-foreground mt-1">
                每个 Takealot 店铺独立运行 1:1 内置指纹浏览器实例，独立指纹、Cookie 与代理出口。
              </p>
            </div>
            <div className="flex items-center gap-2 shrink-0">
              <Button
                variant="outline"
                size="sm"
                className="h-9 text-xs gap-1.5"
                onClick={() => setProxyPoolOpen(true)}
              >
                <Network className="h-3.5 w-3.5" />
                <span>代理池{(proxyPool?.nodes?.length ?? 0) > 0 ? ` (${proxyPool?.nodes.length})` : ''}</span>
              </Button>
              <Button
                variant="outline"
                size="sm"
                className="h-9 text-xs gap-1.5"
                onClick={() => { onRefresh(); refreshAntStatus(); refreshProxyPool() }}
              >
                <RefreshCw className="h-3.5 w-3.5" />
                <span>刷新状态</span>
              </Button>
              <Button size="sm" className="h-9 text-xs gap-1.5 shadow-sm" onClick={onCreate}>
                <Plus className="h-3.5 w-3.5" />
                <span>新建店铺</span>
              </Button>
            </div>
          </div>

          {error && (
            <Card role="alert" className="border-destructive/40 bg-destructive/5 shadow-none">
              <CardContent className="flex items-center justify-between gap-3 p-4 text-sm text-destructive">
                <span>{error}</span>
                <Button size="sm" variant="outline" onClick={onRefresh}>重试</Button>
              </CardContent>
            </Card>
          )}

          {!stores ? (
            !error && (
              <Card className="border-dashed">
                <CardContent role="status" className="py-16 text-center text-sm text-muted-foreground">
                  正在加载店铺…
                </CardContent>
              </Card>
            )
          ) : !stores.length ? (
            <Card className="border-dashed">
              <CardContent className="flex flex-col items-center text-center px-6 py-16">
                <div className="flex h-12 w-12 items-center justify-center rounded-xl border border-border bg-muted/50 text-primary mb-4">
                  <Store className="h-6 w-6" />
                </div>
                <h2 className="font-semibold text-base text-foreground">还没有 Takealot 店铺</h2>
                <p className="text-xs sm:text-sm text-muted-foreground mt-1 mb-5 max-w-sm">
                  为第一家店铺起个别名即可创建，每个店铺都会自动分配独立的指纹浏览器环境。
                </p>
                <Button size="sm" onClick={onCreate} className="gap-1.5">
                  <Plus className="h-4 w-4" />
                  <span>创建第一家店铺</span>
                </Button>
              </CardContent>
            </Card>
          ) : (
            <>
              {/* KPI Metrics Row - shadcn + Base UI Nova Style */}
              <div className="grid grid-cols-2 lg:grid-cols-4 gap-4" role="group" aria-label="店铺概览指标">
                <Card
                  onClick={() => setFilter('all')}
                  className={cn(
                    'cursor-pointer transition-colors hover:border-primary/40',
                    filter === 'all' && 'border-primary/60 bg-primary/[0.02]'
                  )}
                >
                  <CardHeader className="p-4 pb-1">
                    <div className="flex items-center justify-between text-xs font-medium text-muted-foreground">
                      <span>全部店铺</span>
                      <Store className="h-4 w-4 text-primary" />
                    </div>
                  </CardHeader>
                  <CardContent className="p-4 pt-1">
                    <div className="text-2xl font-bold font-mono tabular-nums text-foreground">{totalCount}</div>
                    <p className="text-[11px] text-muted-foreground mt-1.5">每店独立 1:1 浏览器环境</p>
                  </CardContent>
                </Card>

                <Card
                  onClick={() => setFilter('running')}
                  className={cn(
                    'cursor-pointer transition-colors hover:border-primary/40',
                    filter === 'running' && 'border-primary/60 bg-primary/[0.02]'
                  )}
                >
                  <CardHeader className="p-4 pb-1">
                    <div className="flex items-center justify-between text-xs font-medium text-muted-foreground">
                      <span>跟价运行中</span>
                      <Activity className="h-4 w-4 text-emerald-500" />
                    </div>
                  </CardHeader>
                  <CardContent className="p-4 pt-1">
                    <div className="text-2xl font-bold font-mono tabular-nums text-foreground">{runningRepriceCount}</div>
                    <p className="text-[11px] text-muted-foreground mt-1.5">正在自动巡检与抢占 Buy Box</p>
                  </CardContent>
                </Card>

                <Card className="transition-colors hover:border-border">
                  <CardHeader className="p-4 pb-1">
                    <div className="flex items-center justify-between text-xs font-medium text-muted-foreground">
                      <span>浏览器实例运行</span>
                      <Globe className="h-4 w-4 text-blue-500" />
                    </div>
                  </CardHeader>
                  <CardContent className="p-4 pt-1">
                    <div className="text-2xl font-bold font-mono tabular-nums text-foreground">
                      {runningBrowserCount}
                      <span className="text-sm font-normal text-muted-foreground"> / {totalCount}</span>
                    </div>
                    <p className="text-[11px] text-muted-foreground mt-1.5">
                      {antStatus?.connected ? '内置 Fingerprint Chromium 已就绪' : '等待下载内置指纹内核'}
                    </p>
                  </CardContent>
                </Card>

                <Card
                  onClick={() => setFilter('pending')}
                  className={cn(
                    'cursor-pointer transition-colors hover:border-primary/40',
                    filter === 'pending' && 'border-primary/60 bg-primary/[0.02]'
                  )}
                >
                  <CardHeader className="p-4 pb-1">
                    <div className="flex items-center justify-between text-xs font-medium text-muted-foreground">
                      <span>API 待配置</span>
                      <KeyRound className="h-4 w-4 text-amber-500" />
                    </div>
                  </CardHeader>
                  <CardContent className="p-4 pt-1">
                    <div className="text-2xl font-bold font-mono tabular-nums text-foreground">{pendingApiCount}</div>
                    <p className="text-[11px] text-muted-foreground mt-1.5">配置卖家 API 后可开启自动跟价</p>
                  </CardContent>
                </Card>
              </div>

              {/* Store Instances Directory Card */}
              <Card className="overflow-hidden border-border shadow-sm">
                <CardHeader className="p-4 sm:px-5 border-b border-border/80 space-y-3">
                  <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
                    <div>
                      <CardTitle className="text-sm font-semibold">店铺与指纹实例列表</CardTitle>
                      <CardDescription className="text-xs mt-0.5">
                        启动实例后将直接打开该店铺专属工作台与卖家后台，互不干扰。
                      </CardDescription>
                    </div>
                    <Tabs
                      value={quickTabValue}
                      onValueChange={val => { if (val) setFilter(val as StoreFilter) }}
                    >
                      <TabsList className="h-8">
                        <TabsTrigger value="all" className="text-xs px-2.5 h-6">全部 ({totalCount})</TabsTrigger>
                        <TabsTrigger value="running" className="text-xs px-2.5 h-6">运行中 ({runningRepriceCount})</TabsTrigger>
                        <TabsTrigger value="pending" className="text-xs px-2.5 h-6">待配置 ({pendingApiCount})</TabsTrigger>
                      </TabsList>
                    </Tabs>
                  </div>

                  <div className="flex flex-wrap items-center gap-2">
                    <div className="relative flex-1 min-w-[200px] max-w-sm">
                      <Search className="absolute left-2.5 top-2 h-4 w-4 text-muted-foreground pointer-events-none" />
                      <Input
                        type="search"
                        aria-label="搜索店铺名称或分组"
                        placeholder="搜索店铺名称或分组..."
                        value={query}
                        onChange={e => setQuery(e.target.value)}
                        className="pl-8 h-8 text-xs"
                      />
                    </div>
                    <Select value={filter} onValueChange={val => setFilter(val as StoreFilter)}>
                      <SelectTrigger aria-label="状态筛选" className="h-8 w-[148px] text-xs">
                        <SelectValue placeholder="筛选状态" />
                      </SelectTrigger>
                      <SelectContent>
                        {Object.entries(storeFilters).map(([key, item]) => (
                          <SelectItem key={key} value={key} className="text-xs">
                            {key === 'all' ? '全部状态' : item.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                </CardHeader>

                <Table className="md:table-fixed">
                  <TableHeader className="hidden md:table-header-group bg-muted/30">
                    <TableRow className="hover:bg-transparent">
                      <TableHead className="pl-5 text-xs">店铺 / 分组</TableHead>
                      <TableHead className="w-[205px] text-xs">代理节点</TableHead>
                      <TableHead className="w-[10%] text-xs">API 授权</TableHead>
                      <TableHead className="w-[11%] text-xs">自动跟价</TableHead>
                      <TableHead className="w-[16%] text-xs">指纹浏览器实例</TableHead>
                      <TableHead className="w-[255px] text-right pr-5 text-xs">操作</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {visible.map(store => {
                      const instance = antStatus?.stores?.[store.id]
                      const running = instance?.running ?? false
                      const launchCode = instance?.launch_code || store.ant_launch_code
                      const bound = Boolean(instance?.bound || store.ant_profile_id)
                      const busy = busyStoreId === store.id
                      const proxyBusy = updatingProxyStoreId === store.id
                      const assignedNode = store.proxy_node_id ? proxyNodesById.get(store.proxy_node_id) : undefined
                      const missingAssignedNode = Boolean(store.proxy_node_id && proxyPool && !assignedNode)
                      const selectProxyValue = store.proxy_node_id
                        ? `node:${store.proxy_node_id}`
                        : store.has_manual_proxy
                          ? '__manual__'
                          : '__direct__'
                      return (
                        <TableRow key={store.id} className="max-md:grid max-md:grid-cols-2 max-md:p-2">
                          <TableCell className="pl-5 py-3.5 max-md:col-span-2 max-md:p-3">
                            <div className="flex items-center gap-3">
                              <span
                                aria-hidden="true"
                                className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-border bg-muted/50 text-foreground text-xs font-semibold"
                              >
                                {Array.from(store.name)[0]?.toUpperCase()}
                              </span>
                              <div className="min-w-0">
                                <div className="truncate font-semibold text-sm text-foreground" title={store.name}>
                                  {store.name}
                                </div>
                                <div className="flex items-center gap-1.5 text-xs text-muted-foreground mt-0.5 truncate">
                                  <span>{store.group || '未分组'}</span>
                                </div>
                              </div>
                            </div>
                          </TableCell>

                          <TableCell className="max-md:col-span-2">
                            <span className="md:hidden block mb-1 text-[11px] text-muted-foreground">代理节点</span>
                            <div
                              className="w-full max-w-[200px]"
                              title={store.status.is_running
                                ? '请先停止该店铺跟价后再更换代理'
                                : assignedNode
                                  ? `${assignedNode.name} (${assignedNode.type.toUpperCase()} · ${assignedNode.server}:${assignedNode.port})`
                                  : missingAssignedNode
                                    ? '原绑定的代理节点已被删除，请重新选择'
                                    : store.has_manual_proxy
                                      ? '使用店铺设置中的手动代理'
                                      : '直连本机网络'}
                            >
                              <Select
                                value={selectProxyValue}
                                onValueChange={val => handleAssignProxy(store, val)}
                                disabled={proxyBusy || store.status.is_running}
                              >
                                <SelectTrigger
                                  aria-label={`选择 ${store.name} 的代理节点`}
                                  className={cn(
                                    'h-8 text-xs px-2.5',
                                    missingAssignedNode && 'border-destructive/60 text-destructive'
                                  )}
                                >
                                  <SelectValue placeholder="选择代理" />
                                </SelectTrigger>
                                <SelectContent className="max-h-72 w-[260px]">
                                  <SelectItem value="__direct__" className="text-xs">
                                    直连（本机网络）
                                  </SelectItem>
                                  {store.has_manual_proxy && (
                                    <SelectItem value="__manual__" className="text-xs">
                                      手动代理（店铺设置）
                                    </SelectItem>
                                  )}
                                  {missingAssignedNode && store.proxy_node_id && (
                                    <SelectItem value={`node:${store.proxy_node_id}`} className="text-xs text-destructive">
                                      原代理节点已移除（请重选）
                                    </SelectItem>
                                  )}
                                  {proxyGroups.length > 0 && <SelectSeparator />}
                                  {proxyGroups.map(group => (
                                    <SelectGroup key={group.id}>
                                      <SelectLabel className="text-[11px] text-muted-foreground font-medium py-1">
                                        {group.name}
                                      </SelectLabel>
                                      {group.nodes.map(node => (
                                        <SelectItem key={node.id} value={`node:${node.id}`} className="text-xs">
                                          {node.name} · {node.type.toUpperCase()}
                                          {node.latency_ms > 0 ? ` (${node.latency_ms}ms)` : ''}
                                        </SelectItem>
                                      ))}
                                    </SelectGroup>
                                  ))}
                                  <SelectSeparator />
                                  <SelectItem value="__manage_pool__" className="text-xs text-primary font-medium">
                                    + 管理代理池 / 导入订阅…
                                  </SelectItem>
                                </SelectContent>
                              </Select>
                              {ipChecks[store.id] && (
                                <div
                                  className="mt-1 flex items-center gap-1 text-[11px] font-mono text-emerald-600 dark:text-emerald-400 truncate"
                                  title={[ipChecks[store.id].ip, ipChecks[store.id].country, ipChecks[store.id].city, ipChecks[store.id].isp].filter(Boolean).join(' · ')}
                                >
                                  <span className="h-1.5 w-1.5 rounded-full bg-emerald-500 shrink-0" />
                                  <span className="truncate">
                                    {ipChecks[store.id].ip}
                                    {ipChecks[store.id].country_code ? ` · ${ipChecks[store.id].country_code}` : ''}
                                    {` · ${ipChecks[store.id].latency_ms}ms`}
                                  </span>
                                </div>
                              )}
                            </div>
                          </TableCell>

                          <TableCell>
                            <span className="md:hidden block mb-1 text-[11px] text-muted-foreground">API 授权</span>
                            <Badge dot variant={store.api_configured ? 'success' : 'warning'} className="text-[11px] font-medium">
                              {store.api_configured ? '已配置' : '待配置'}
                            </Badge>
                          </TableCell>

                          <TableCell>
                            <span className="md:hidden block mb-1 text-[11px] text-muted-foreground">自动跟价</span>
                            {!store.status.is_running ? (
                              <Badge dot variant="secondary" className="text-[11px] font-medium">已停止</Badge>
                            ) : store.status.is_paused ? (
                              <Badge dot variant="warning" className="text-[11px] font-medium">
                                {store.status.membership_verification_required
                                  ? '待会员验证'
                                  : store.status.verification_required
                                    ? '待网页验证'
                                    : '已暂停'}
                              </Badge>
                            ) : (
                              <Badge dot variant="success" className="text-[11px] font-medium">运行中</Badge>
                            )}
                          </TableCell>

                          <TableCell>
                            <span className="md:hidden block mb-1 text-[11px] text-muted-foreground">指纹浏览器实例</span>
                            <div className="flex flex-col items-start gap-1">
                              {!antStatus ? (
                                <Badge variant="outline" className="text-[11px] font-normal">检测中</Badge>
                              ) : !antStatus.connected ? (
                                <Badge dot variant="warning" className="text-[11px] font-medium">需下载内核</Badge>
                              ) : instance?.needs_verification ? (
                                <Badge dot variant="warning" className="text-[11px] font-medium">待验证</Badge>
                              ) : running ? (
                                <Badge dot variant="success" className="text-[11px] font-medium">
                                  运行中{instance?.debug_port ? ` :${instance.debug_port}` : ''}
                                </Badge>
                              ) : bound ? (
                                <Badge dot variant="secondary" className="text-[11px] font-medium">已就绪</Badge>
                              ) : (
                                <Badge variant="outline" className="text-[11px] font-normal text-muted-foreground">未启动</Badge>
                              )}
                              {launchCode && (
                                <span
                                  className="font-mono text-[11px] text-muted-foreground truncate max-w-full"
                                  title={[instance?.profile_name || launchCode, instance?.device_summary].filter(Boolean).join(' · ')}
                                >
                                  {launchCode}
                                  {instance?.device_summary ? ` · ${instance.device_summary}` : ''}
                                </span>
                              )}
                            </div>
                          </TableCell>

                          <TableCell className="pr-5 max-md:col-span-2">
                            <div className="flex items-center justify-end gap-1.5">
                              {instance?.needs_verification && (
                                <Button
                                  variant="outline"
                                  size="sm"
                                  loading={busy}
                                  disabled={!!busyStoreId && !busy}
                                  onClick={() => handleVerifyAnt(store)}
                                  className="h-7 px-2.5 text-xs border-amber-500 text-amber-700 dark:text-amber-300"
                                  title={instance.verification_message || `检查并恢复 ${store.name} 的指纹浏览器会话`}
                                >
                                  <ShieldCheck className="h-3.5 w-3.5" />恢复
                                </Button>
                              )}

                              {running ? (
                                <>
                                  <Button
                                    variant="outline"
                                    size="sm"
                                    loading={busy}
                                    disabled={!!busyStoreId && !busy}
                                    onClick={() => handleLaunchAnt(store, 'default')}
                                    className="h-7 px-2.5 text-xs"
                                    title={`在 ${store.name} 的独立指纹浏览器实例中打开页面`}
                                  >
                                    <Globe className="h-3.5 w-3.5" />打开
                                  </Button>
                                  <Button
                                    variant="ghost"
                                    size="sm"
                                    disabled={!!busyStoreId}
                                    onClick={() => handleStopAnt(store)}
                                    className="h-7 px-2 text-xs text-destructive hover:text-destructive hover:bg-destructive/10"
                                    title={`停止 ${store.name} 的指纹浏览器实例`}
                                    aria-label={`停止 ${store.name} 的指纹浏览器实例`}
                                  >
                                    <Square className="h-3 w-3 fill-current" />停止
                                  </Button>
                                </>
                              ) : (
                                <Button
                                  variant="default"
                                  size="sm"
                                  loading={busy}
                                  disabled={!!busyStoreId && !busy}
                                  onClick={() => handleLaunchAnt(store, 'default')}
                                  className="h-7 px-2.5 text-xs"
                                  title={`为 ${store.name} 启动独立指纹浏览器实例`}
                                  aria-label={`启动 ${store.name} 的指纹浏览器实例`}
                                >
                                  <Play className="h-3 w-3 fill-current" />启动实例
                                </Button>
                              )}

                              <Button variant="secondary" size="sm" className="h-7 px-2.5 text-xs" asChild>
                                <a href={workspaceHash(store.id)}>
                                  工作台<ArrowUpRight className="h-3.5 w-3.5" />
                                </a>
                              </Button>

                              <DropdownMenu>
                                <DropdownMenuTrigger asChild>
                                  <Button
                                    variant="ghost"
                                    size="icon"
                                    className="h-7 w-7 text-muted-foreground hover:text-foreground"
                                    aria-label={`更多操作：${store.name}`}
                                  >
                                    <MoreHorizontal className="h-4 w-4" />
                                  </Button>
                                </DropdownMenuTrigger>
                                <DropdownMenuContent align="end" className="w-44">
                                  <DropdownMenuItem onSelect={() => onEdit(store)} className="text-xs gap-2 cursor-pointer">
                                    <SlidersHorizontal className="h-3.5 w-3.5" />
                                    <span>编辑店铺配置</span>
                                  </DropdownMenuItem>
                                  <DropdownMenuItem
                                    onSelect={() => handleLaunchAnt(store, 'seller')}
                                    disabled={!!busyStoreId}
                                    className="text-xs gap-2 cursor-pointer"
                                  >
                                    <ExternalLink className="h-3.5 w-3.5" />
                                    <span>打开卖家后台</span>
                                  </DropdownMenuItem>
                                  <DropdownMenuItem
                                    onSelect={() => handleCheckStoreIP(store)}
                                    disabled={checkingIPStoreId === store.id}
                                    className="text-xs gap-2 cursor-pointer"
                                  >
                                    <Radar className="h-3.5 w-3.5" />
                                    <span>{checkingIPStoreId === store.id ? '检测出口 IP 中…' : '检测出口 IP'}</span>
                                  </DropdownMenuItem>
                                  <DropdownMenuItem
                                    onSelect={() => handleLaunchAnt(store, 'check')}
                                    disabled={!!busyStoreId || !antStatus?.connected}
                                    className="text-xs gap-2 cursor-pointer"
                                  >
                                    <Fingerprint className="h-3.5 w-3.5" />
                                    <span>打开指纹检测页</span>
                                  </DropdownMenuItem>
                                  <DropdownMenuItem
                                    onSelect={() => handleVerifyAnt(store)}
                                    disabled={!!busyStoreId || !antStatus?.connected}
                                    className="text-xs gap-2 cursor-pointer"
                                  >
                                    <ShieldCheck className="h-3.5 w-3.5" />
                                    <span>检查并恢复会话</span>
                                  </DropdownMenuItem>
                                  {running && (
                                    <>
                                      <DropdownMenuSeparator />
                                      <DropdownMenuItem
                                        onSelect={() => handleStopAnt(store)}
                                        disabled={!!busyStoreId}
                                        className="text-xs gap-2 cursor-pointer text-destructive focus:text-destructive"
                                      >
                                        <Square className="h-3 w-3 fill-current" />
                                        <span>停止浏览器实例</span>
                                      </DropdownMenuItem>
                                    </>
                                  )}
                                </DropdownMenuContent>
                              </DropdownMenu>
                            </div>
                          </TableCell>
                        </TableRow>
                      )
                    })}
                  </TableBody>
                </Table>

                {!visible.length && (
                  <div className="py-12 text-center text-xs text-muted-foreground space-y-2">
                    <p>没有匹配的店铺</p>
                    <Button variant="outline" size="sm" className="h-7 text-xs" onClick={() => { setQuery(''); setFilter('all') }}>
                      重置筛选条件
                    </Button>
                  </div>
                )}

                <div className="flex items-center justify-between border-t border-border/80 bg-muted/20 px-5 py-2.5 text-xs text-muted-foreground" role="status">
                  <span>显示 {visible.length} / {stores.length} 家店铺</span>
                  <span className="font-mono text-[11px]">
                    运行实例 {runningBrowserCount} · 自动跟价 {runningRepriceCount}
                  </span>
                </div>
              </Card>
            </>
          )}
        </div>
      </main>

      <Dialog open={settings} onOpenChange={setSettings} title="全局设置" description="外观、内置指纹浏览器和软件版本适用于全部店铺。" maxWidth="md">
        <div className="space-y-4 max-h-[75vh] overflow-y-auto p-1">
          <div className="flex items-center justify-between text-sm">
            <span className="text-muted-foreground">外观主题</span>
            <Button size="sm" variant="outline" className="h-8 text-xs gap-1.5" onClick={onToggleDarkMode}>
              {darkMode ? <Sun className="h-3.5 w-3.5" /> : <Moon className="h-3.5 w-3.5" />}
              {darkMode ? '切换至浅色' : '切换至深色'}
            </Button>
          </div>
          <div className="flex items-center justify-between text-sm">
            <span className="text-muted-foreground">
              当前版本 <span className="font-mono text-foreground font-medium">v{version.replace(/^v/, '')}</span>
            </span>
            <Button size="sm" variant="outline" className="h-8 text-xs" onClick={() => { setSettings(false); onOpenUpdate() }}>
              {hasUpdate ? '查看新版本' : '检查更新'}
            </Button>
          </div>
          <AntBrowserSettingsPanel onUpdated={() => { refreshAntStatus() }} />
        </div>
      </Dialog>

      <ProxyPoolModal
        open={proxyPoolOpen}
        onOpenChange={setProxyPoolOpen}
        status={proxyPool}
        onStatusChange={next => {
          setProxyPool(next)
          refreshAntStatus()
        }}
        onRefresh={async () => {
          await refreshProxyPool()
          await refreshAntStatus()
        }}
      />

      <KernelDownloadWidget
        chromeKernel={antStatus?.kernel}
        singBoxKernel={proxyPool?.kernel}
        onRetryChrome={useProxy => handleDownloadChromeKernel(useProxy, false)}
        onRetrySingBox={useProxy => handleDownloadSingBoxKernel(useProxy, false)}
      />
    </>
  )
}
