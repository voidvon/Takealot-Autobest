import { useEffect, useMemo, useState, type FormEvent } from 'react'
import {
  CheckCircle2, Download, FolderCog, Gauge, Link2, Network, Plus, RefreshCw,
  Search, Trash2, Upload, Zap,
} from 'lucide-react'
import { api } from '../../api/client'
import type { ProxyNode, ProxyPoolStatus } from '../../types'
import { cn } from '../../lib/utils'
import { Badge } from '../ui/badge'
import { Button } from '../ui/button'
import { Card, CardContent } from '../ui/card'
import { Dialog } from '../ui/dialog'
import { Input } from '../ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../ui/select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '../ui/table'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '../ui/tabs'
import { toast } from '../ui/use-toast'

interface ProxyPoolModalProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  status: ProxyPoolStatus | null
  onStatusChange: (next: ProxyPoolStatus) => void
  onRefresh: () => Promise<void>
}

export function formatLatencyBadge(node: ProxyNode) {
  if (node.latency_ms > 0) {
    if (node.latency_ms < 250) {
      return { variant: 'success' as const, label: `${node.latency_ms} ms` }
    }
    if (node.latency_ms < 600) {
      return { variant: 'warning' as const, label: `${node.latency_ms} ms` }
    }
    return { variant: 'destructive' as const, label: `${node.latency_ms} ms` }
  }
  if (node.latency_ms < 0) {
    return { variant: 'destructive' as const, label: '不可用' }
  }
  return { variant: 'outline' as const, label: '未测速' }
}

export function ProxyPoolModal({
  open,
  onOpenChange,
  status,
  onStatusChange,
  onRefresh,
}: ProxyPoolModalProps) {
  const [importTab, setImportTab] = useState<'url' | 'content'>('url')
  const [subName, setSubName] = useState('')
  const [subURL, setSubURL] = useState('')
  const [pasteName, setPasteName] = useState('')
  const [pasteContent, setPasteContent] = useState('')
  const [importing, setImporting] = useState(false)

  const [showCustomPath, setShowCustomPath] = useState(false)
  const [customPath, setCustomPath] = useState('')
  const [savingPath, setSavingPath] = useState(false)
  const [downloadingKernel, setDownloadingKernel] = useState(false)

  const [refreshingSubId, setRefreshingSubId] = useState<string | null>(null)
  const [deletingSubId, setDeletingSubId] = useState<string | null>(null)
  const [testingNodeId, setTestingNodeId] = useState<string | null>(null)
  const [testingAll, setTestingAll] = useState(false)

  const [searchQuery, setSearchQuery] = useState('')
  const [selectedSubId, setSelectedSubId] = useState<string>('all')

  const kernel = status?.kernel
  const kernelBusy =
    kernel?.status === 'checking' ||
    kernel?.status === 'downloading' ||
    kernel?.status === 'extracting'

  useEffect(() => {
    if (open && status) {
      setCustomPath(status.singbox_path || '')
    }
  }, [open, status?.singbox_path])

  useEffect(() => {
    if (!open || !kernelBusy) return
    const timer = setInterval(() => {
      onRefresh()
    }, 800)
    return () => clearInterval(timer)
  }, [open, kernelBusy, onRefresh])

  const filteredNodes = useMemo(() => {
    const nodes = status?.nodes ?? []
    const q = searchQuery.trim().toLowerCase()
    return nodes.filter(node => {
      if (selectedSubId !== 'all' && node.subscription_id !== selectedSubId) {
        return false
      }
      if (!q) return true
      return (
        node.name.toLowerCase().includes(q) ||
        node.type.toLowerCase().includes(q) ||
        node.server.toLowerCase().includes(q) ||
        node.subscription_name.toLowerCase().includes(q)
      )
    })
  }, [status?.nodes, searchQuery, selectedSubId])

  const handleDownloadKernel = async (useProxy: boolean) => {
    setDownloadingKernel(true)
    try {
      await api.downloadSingBoxKernel({ proxy: useProxy })
      toast.info('已开始下载 sing-box 内核', '安装完成后即可为任意店铺分配代理池节点')
      await onRefresh()
    } catch (err) {
      toast.error('下载 sing-box 失败', err instanceof Error ? err.message : String(err))
    } finally {
      setDownloadingKernel(false)
    }
  }

  const handleSaveCustomPath = async () => {
    setSavingPath(true)
    try {
      const res = await api.updateProxyPoolConfig({ singbox_path: customPath.trim() })
      onStatusChange(res.status)
      toast.success('sing-box 路径已更新', res.status.kernel.installed ? `检测到版本 ${res.status.kernel.version || '已就绪'}` : '未在该路径找到 sing-box')
    } catch (err) {
      toast.error('保存路径失败', err instanceof Error ? err.message : String(err))
    } finally {
      setSavingPath(false)
    }
  }

  const handleImportURL = async (e: FormEvent) => {
    e.preventDefault()
    if (!subURL.trim()) {
      toast.error('请填写订阅链接')
      return
    }
    setImporting(true)
    try {
      const res = await api.importProxySubscription({
        name: subName.trim(),
        url: subURL.trim(),
      })
      onStatusChange(res.status)
      setSubName('')
      setSubURL('')
      toast.success(
        `订阅「${res.result.subscription.name}」导入成功`,
        `成功导入 ${res.result.imported} 个节点${res.result.skipped > 0 ? `（跳过 ${res.result.skipped} 条）` : ''}`
      )
    } catch (err) {
      toast.error('导入订阅失败', err instanceof Error ? err.message : String(err))
    } finally {
      setImporting(false)
    }
  }

  const handleImportContent = async (e: FormEvent) => {
    e.preventDefault()
    if (!pasteContent.trim()) {
      toast.error('请粘贴节点链接、Clash YAML 或 sing-box JSON')
      return
    }
    setImporting(true)
    try {
      const res = await api.importProxySubscription({
        name: pasteName.trim(),
        content: pasteContent.trim(),
      })
      onStatusChange(res.status)
      setPasteName('')
      setPasteContent('')
      toast.success(
        `节点组「${res.result.subscription.name}」导入成功`,
        `成功导入 ${res.result.imported} 个节点${res.result.skipped > 0 ? `（跳过 ${res.result.skipped} 条）` : ''}`
      )
    } catch (err) {
      toast.error('解析节点失败', err instanceof Error ? err.message : String(err))
    } finally {
      setImporting(false)
    }
  }

  const handleRefreshSub = async (id: string, name: string) => {
    setRefreshingSubId(id)
    try {
      const res = await api.refreshProxySubscription(id)
      onStatusChange(res.status)
      toast.success(`订阅「${name}」已更新`, `当前共 ${res.result.imported} 个可用节点`)
    } catch (err) {
      toast.error(`刷新订阅「${name}」失败`, err instanceof Error ? err.message : String(err))
    } finally {
      setRefreshingSubId(null)
    }
  }

  const handleDeleteSub = async (id: string, name: string) => {
    if (!confirm(`确定删除订阅「${name}」及其全部代理节点吗？`)) return
    setDeletingSubId(id)
    try {
      const res = await api.deleteProxySubscription(id)
      onStatusChange(res.status)
      if (selectedSubId === id) setSelectedSubId('all')
      toast.info(`已删除订阅「${name}」`)
    } catch (err) {
      toast.error('删除订阅失败', err instanceof Error ? err.message : String(err))
    } finally {
      setDeletingSubId(null)
    }
  }

  const handleDeleteNode = async (node: ProxyNode) => {
    try {
      const res = await api.deleteProxyNode(node.id)
      onStatusChange(res.status)
      toast.info('已移除代理节点', node.name)
    } catch (err) {
      toast.error('移除节点失败', err instanceof Error ? err.message : String(err))
    }
  }

  const handleTestSingleNode = async (node: ProxyNode) => {
    setTestingNodeId(node.id)
    try {
      const res = await api.testProxyNodes({ node_id: node.id })
      onStatusChange(res.status)
      const first = res.results[0]
      if (first?.ok) {
        toast.success(`节点 ${node.name} 连通正常`, `延迟 ${first.latency_ms} ms`)
      } else {
        toast.error(`节点 ${node.name} 测速失败`, first?.error || '连接超时')
      }
    } catch (err) {
      toast.error('节点测速失败', err instanceof Error ? err.message : String(err))
    } finally {
      setTestingNodeId(null)
    }
  }

  const handleTestBatch = async () => {
    setTestingAll(true)
    try {
      const res = await api.testProxyNodes(
        selectedSubId !== 'all' ? { subscription_id: selectedSubId } : {}
      )
      onStatusChange(res.status)
      const okCount = res.results.filter(r => r.ok).length
      toast.success('批量测速完成', `${okCount} / ${res.results.length} 个节点可用`)
    } catch (err) {
      toast.error('批量测速失败', err instanceof Error ? err.message : String(err))
    } finally {
      setTestingAll(false)
    }
  }

  const subscriptions = status?.subscriptions ?? []
  const totalNodes = status?.nodes?.length ?? 0

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title="sing-box 代理池管理"
      description="导入机场订阅或代理节点，通过内置 sing-box 内核为每个店铺实例分配独立代理出口。"
      maxWidth="4xl"
    >
      <div className="space-y-5 max-h-[78vh] overflow-y-auto pr-1">
        {/* 1. sing-box Kernel Status Bar */}
        <Card className={cn(
          'shadow-none',
          kernel?.installed
            ? 'border-border bg-muted/20'
            : 'border-amber-500/35 bg-amber-500/[0.04]'
        )}>
          <CardContent className="p-3.5 space-y-3">
            <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
              <div className="flex items-start gap-2.5 min-w-0">
                <div className={cn(
                  'flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border',
                  kernel?.installed
                    ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400'
                    : 'border-amber-500/30 bg-amber-500/10 text-amber-600 dark:text-amber-400'
                )}>
                  {kernel?.installed ? <CheckCircle2 className="h-4 w-4" /> : <Network className="h-4 w-4" />}
                </div>
                <div className="min-w-0 space-y-0.5">
                  <div className="flex items-center gap-2 flex-wrap">
                    <span className="text-xs font-semibold text-foreground">sing-box 内核</span>
                    {kernel?.installed ? (
                      <Badge dot variant="success" className="text-[10px] h-5">
                        已就绪{kernel.version ? ` v${kernel.version}` : ''}
                      </Badge>
                    ) : (
                      <Badge dot variant="warning" className="text-[10px] h-5">
                        未安装
                      </Badge>
                    )}
                    <span className="text-[11px] text-muted-foreground font-mono">
                      {kernel?.platform || ''}
                    </span>
                  </div>
                  <p className="text-[11px] text-muted-foreground truncate" title={kernel?.executable_path}>
                    {kernel?.installed
                      ? kernel.executable_path
                      : '支持 VLESS / VMess / Trojan / Shadowsocks / Hysteria2 / TUIC / SOCKS5 / HTTP 协议'}
                  </p>
                  {kernel?.status === 'error' && kernel.error && (
                    <p className="text-[11px] text-destructive">{kernel.error}</p>
                  )}
                </div>
              </div>

              <div className="flex items-center gap-1.5 shrink-0 flex-wrap">
                {!kernel?.installed && (
                  <>
                    <Button
                      size="sm"
                      className="h-7 text-xs gap-1.5"
                      loading={downloadingKernel || kernelBusy}
                      onClick={() => handleDownloadKernel(true)}
                    >
                      <Download className="h-3.5 w-3.5" />
                      <span>一键下载（加速）</span>
                    </Button>
                    <Button
                      size="sm"
                      variant="outline"
                      className="h-7 text-xs"
                      disabled={downloadingKernel || kernelBusy}
                      onClick={() => handleDownloadKernel(false)}
                    >
                      GitHub 直连
                    </Button>
                  </>
                )}
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-7 text-xs gap-1 text-muted-foreground"
                  onClick={() => setShowCustomPath(v => !v)}
                >
                  <FolderCog className="h-3.5 w-3.5" />
                  <span>自定义路径</span>
                </Button>
              </div>
            </div>

            {kernelBusy && kernel && (
              <div className="space-y-1">
                <div className="flex justify-between text-[11px] text-muted-foreground font-mono">
                  <span className="font-sans">{kernel.message || '正在下载…'}</span>
                  <span>{kernel.percent}%{kernel.speed ? ` · ${kernel.speed}` : ''}</span>
                </div>
                <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                  <div className="h-full bg-primary transition-all duration-300" style={{ width: `${Math.max(4, kernel.percent)}%` }} />
                </div>
              </div>
            )}

            {showCustomPath && (
              <div className="flex items-center gap-2 pt-1 border-t border-border/60">
                <Input
                  value={customPath}
                  onChange={e => setCustomPath(e.target.value)}
                  placeholder="留空自动检测（支持 sing-box 可执行文件或目录路径）"
                  className="h-8 text-xs font-mono flex-1"
                />
                <Button size="sm" variant="outline" className="h-8 text-xs shrink-0" loading={savingPath} onClick={handleSaveCustomPath}>
                  保存路径
                </Button>
              </div>
            )}
          </CardContent>
        </Card>

        {/* 2. Import Subscription / Nodes */}
        <Card className="shadow-none border-border">
          <CardContent className="p-3.5">
            <Tabs value={importTab} onValueChange={v => setImportTab(v as 'url' | 'content')}>
              <div className="flex items-center justify-between gap-2 mb-3 flex-wrap">
                <TabsList className="h-8">
                  <TabsTrigger value="url" className="text-xs h-6 gap-1.5 px-2.5">
                    <Link2 className="h-3.5 w-3.5" />
                    <span>订阅链接导入</span>
                  </TabsTrigger>
                  <TabsTrigger value="content" className="text-xs h-6 gap-1.5 px-2.5">
                    <Upload className="h-3.5 w-3.5" />
                    <span>粘贴节点 / 配置</span>
                  </TabsTrigger>
                </TabsList>
                <span className="text-[11px] text-muted-foreground">
                  兼容 Base64 订阅、Clash YAML、sing-box JSON 与单条分享链接
                </span>
              </div>

              <TabsContent value="url" className="mt-0">
                <form onSubmit={handleImportURL} className="grid grid-cols-1 sm:grid-cols-12 gap-2">
                  <Input
                    value={subName}
                    onChange={e => setSubName(e.target.value)}
                    placeholder="订阅别名（可选，如 南非专线）"
                    className="h-8 text-xs sm:col-span-3"
                    disabled={importing}
                  />
                  <Input
                    value={subURL}
                    onChange={e => setSubURL(e.target.value)}
                    placeholder="https://example.com/api/v1/client/subscribe?token=..."
                    className="h-8 text-xs font-mono sm:col-span-7"
                    disabled={importing}
                  />
                  <Button type="submit" size="sm" className="h-8 text-xs gap-1.5 sm:col-span-2" loading={importing}>
                    <Plus className="h-3.5 w-3.5" />
                    <span>导入订阅</span>
                  </Button>
                </form>
              </TabsContent>

              <TabsContent value="content" className="mt-0">
                <form onSubmit={handleImportContent} className="space-y-2">
                  <div className="flex gap-2">
                    <Input
                      value={pasteName}
                      onChange={e => setPasteName(e.target.value)}
                      placeholder="分组名称（可选，如 自建节点）"
                      className="h-8 text-xs flex-1"
                      disabled={importing}
                    />
                    <Button type="submit" size="sm" className="h-8 text-xs gap-1.5 shrink-0" loading={importing}>
                      <Plus className="h-3.5 w-3.5" />
                      <span>解析并导入</span>
                    </Button>
                  </div>
                  <textarea
                    value={pasteContent}
                    onChange={e => setPasteContent(e.target.value)}
                    rows={3}
                    disabled={importing}
                    placeholder="粘贴多行 vless:// / vmess:// / trojan:// / ss:// / hysteria2:// / socks5:// 链接，或直接粘贴 Clash YAML / sing-box JSON 配置..."
                    className="w-full rounded-md border border-input bg-background px-3 py-2 text-xs font-mono placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring resize-y"
                  />
                </form>
              </TabsContent>
            </Tabs>
          </CardContent>
        </Card>

        {/* 3. Imported Subscriptions Strip */}
        {subscriptions.length > 0 && (
          <div className="space-y-2">
            <div className="text-xs font-semibold text-foreground">已导入订阅 ({subscriptions.length})</div>
            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2.5">
              {subscriptions.map(sub => (
                <div
                  key={sub.id}
                  className={cn(
                    'flex items-center justify-between gap-2 rounded-lg border px-3 py-2 text-xs transition-colors',
                    selectedSubId === sub.id
                      ? 'border-primary/60 bg-primary/[0.03]'
                      : 'border-border bg-card'
                  )}
                >
                  <button
                    type="button"
                    className="min-w-0 text-left flex-1"
                    onClick={() => setSelectedSubId(selectedSubId === sub.id ? 'all' : sub.id)}
                  >
                    <div className="flex items-center gap-1.5">
                      <span className="font-medium text-foreground truncate">{sub.name}</span>
                      <Badge variant="secondary" className="text-[10px] px-1.5 h-4 font-mono shrink-0">
                        {sub.node_count}
                      </Badge>
                    </div>
                    <div className="text-[11px] text-muted-foreground truncate mt-0.5">
                      {sub.last_error
                        ? <span className="text-destructive">{sub.last_error}</span>
                        : (sub.last_updated ? `更新于 ${sub.last_updated}` : '手动导入')}
                    </div>
                  </button>
                  <div className="flex items-center gap-1 shrink-0">
                    {sub.url && (
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        className="h-7 w-7"
                        disabled={refreshingSubId === sub.id}
                        onClick={() => handleRefreshSub(sub.id, sub.name)}
                        title="刷新订阅节点"
                      >
                        <RefreshCw className={cn('h-3.5 w-3.5', refreshingSubId === sub.id && 'animate-spin')} />
                      </Button>
                    )}
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      className="h-7 w-7 text-muted-foreground hover:text-destructive"
                      disabled={deletingSubId === sub.id}
                      onClick={() => handleDeleteSub(sub.id, sub.name)}
                      title="删除订阅"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </Button>
                  </div>
                </div>
              ))}
            </div>
          </div>
        )}

        {/* 4. Proxy Nodes Table */}
        <div className="space-y-2.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 flex-1 min-w-[220px]">
              <div className="relative flex-1 max-w-xs">
                <Search className="absolute left-2.5 top-2 h-3.5 w-3.5 text-muted-foreground pointer-events-none" />
                <Input
                  value={searchQuery}
                  onChange={e => setSearchQuery(e.target.value)}
                  placeholder="搜索节点名称、协议或域名..."
                  className="pl-8 h-8 text-xs"
                />
              </div>
              {subscriptions.length > 0 && (
                <Select value={selectedSubId} onValueChange={setSelectedSubId}>
                  <SelectTrigger className="h-8 w-[160px] text-xs">
                    <SelectValue placeholder="全部订阅" />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="all" className="text-xs">全部订阅 ({totalNodes})</SelectItem>
                    {subscriptions.map(sub => (
                      <SelectItem key={sub.id} value={sub.id} className="text-xs">
                        {sub.name} ({sub.node_count})
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              )}
            </div>

            <Button
              size="sm"
              variant="outline"
              className="h-8 text-xs gap-1.5"
              disabled={totalNodes === 0 || testingAll}
              loading={testingAll}
              onClick={handleTestBatch}
            >
              <Gauge className="h-3.5 w-3.5" />
              <span>{selectedSubId === 'all' ? '全部测速' : '测速当前订阅'}</span>
            </Button>
          </div>

          <div className="rounded-lg border border-border overflow-hidden">
            {filteredNodes.length === 0 ? (
              <div className="py-10 text-center text-xs text-muted-foreground">
                {totalNodes === 0
                  ? '暂无代理节点，请在上方导入订阅链接或粘贴节点配置'
                  : '没有匹配的代理节点'}
              </div>
            ) : (
              <div className="max-h-[300px] overflow-y-auto">
                <Table>
                  <TableHeader className="bg-muted/30 sticky top-0 z-10">
                    <TableRow className="hover:bg-transparent">
                      <TableHead className="text-xs pl-4">节点名称</TableHead>
                      <TableHead className="text-xs w-[100px]">协议</TableHead>
                      <TableHead className="text-xs w-[210px]">服务器</TableHead>
                      <TableHead className="text-xs w-[110px]">延迟</TableHead>
                      <TableHead className="text-xs w-[110px] text-right pr-4">操作</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {filteredNodes.map(node => {
                      const lat = formatLatencyBadge(node)
                      return (
                        <TableRow key={node.id}>
                          <TableCell className="pl-4 py-2.5">
                            <div className="flex items-center gap-2 min-w-0">
                              {node.running && (
                                <span
                                  className="h-2 w-2 rounded-full bg-emerald-500 shrink-0"
                                  title={`运行中 (127.0.0.1:${node.local_port})`}
                                />
                              )}
                              <div className="min-w-0">
                                <div className="text-xs font-medium text-foreground truncate max-w-[260px]" title={node.name}>
                                  {node.name}
                                </div>
                                <div className="text-[11px] text-muted-foreground truncate">
                                  {node.subscription_name}
                                  {node.running && node.local_port ? ` · :${node.local_port}` : ''}
                                </div>
                              </div>
                            </div>
                          </TableCell>
                          <TableCell className="py-2.5">
                            <Badge variant="secondary" className="text-[10px] font-mono uppercase">
                              {node.type}
                            </Badge>
                          </TableCell>
                          <TableCell className="py-2.5 font-mono text-[11px] text-muted-foreground truncate max-w-[210px]" title={`${node.server}:${node.port}`}>
                            {node.server}:{node.port}
                          </TableCell>
                          <TableCell className="py-2.5">
                            <Badge
                              variant={lat.variant}
                              className="text-[10px] font-mono"
                              title={node.test_error || (node.last_tested_at ? `测速于 ${node.last_tested_at}` : '点击右侧闪电图标测速')}
                            >
                              {lat.label}
                            </Badge>
                          </TableCell>
                          <TableCell className="py-2.5 pr-4 text-right">
                            <div className="flex items-center justify-end gap-1">
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon"
                                className="h-7 w-7"
                                loading={testingNodeId === node.id}
                                disabled={testingAll || (testingNodeId !== null && testingNodeId !== node.id)}
                                onClick={() => handleTestSingleNode(node)}
                                title="测试节点延迟"
                              >
                                <Zap className="h-3.5 w-3.5" />
                              </Button>
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon"
                                className="h-7 w-7 text-muted-foreground hover:text-destructive"
                                onClick={() => handleDeleteNode(node)}
                                title="删除节点"
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                              </Button>
                            </div>
                          </TableCell>
                        </TableRow>
                      )
                    })}
                  </TableBody>
                </Table>
              </div>
            )}
          </div>
        </div>
      </div>
    </Dialog>
  )
}
