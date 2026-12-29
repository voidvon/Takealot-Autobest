import { getPreferences, savePreferences } from './preferences'
import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { api } from './api/client'
import { WorkspaceProvider } from './api/workspace'
import type { AccountStatus, StoreSummary, UpdateInfo } from './types'
import { workspaceRoute } from './lib/routes'
import { ManagementCenter } from './components/management/ManagementCenter'
import { AddStoreModal } from './components/layout/AddStoreModal'
import { AccountModal } from './components/account/AccountModal'
import { UpdateModal } from './components/updater/UpdateModal'
import { Toaster } from './components/ui/toaster'
import { toast } from './components/ui/use-toast'

const Workspace = lazy(() => import('./Workspace'))

export function App() {
  const [route, setRoute] = useState(() => workspaceRoute(window.location.hash))
  const [version, setVersion] = useState('0.2.2')
  const [stores, setStores] = useState<StoreSummary[] | null>(null)
  const [listError, setListError] = useState('')
  const [editor, setEditor] = useState<StoreSummary | 'create' | null>(null)
  const [lastCreated, setLastCreated] = useState('')
  const pendingList = useRef<AbortController>()

  // Account State
  const [accountStatus, setAccountStatus] = useState<AccountStatus | null>(null)
  const [isAccountModalOpen, setIsAccountModalOpen] = useState(false)
  const membershipRequired = accountStatus?.eligible === false

  // Auto Updater State
  const [updateInfo, setUpdateInfo] = useState<UpdateInfo | null>(null)
  const [isUpdateModalOpen, setIsUpdateModalOpen] = useState(false)

  useEffect(() => {
    const syncRoute = () => {
      const next = workspaceRoute(window.location.hash)
      setEditor(null)
      setRoute(next)
    }
    syncRoute()
    window.addEventListener('hashchange', syncRoute)
    return () => window.removeEventListener('hashchange', syncRoute)
  }, [])

  // Dark mode
  const [darkMode, setDarkMode] = useState(() => {
    const saved = getPreferences().theme
    if (saved !== 'system') return saved === 'dark'
    return window.matchMedia('(prefers-color-scheme: dark)').matches
  })

  // Apply dark mode class to document
  useEffect(() => {
    if (darkMode) {
      document.documentElement.classList.add('dark')
    } else {
      document.documentElement.classList.remove('dark')
    }
    savePreferences({ theme: darkMode ? 'dark' : 'light' })
  }, [darkMode])

  const loadStores = useCallback(async () => {
    pendingList.current?.abort()
    if (membershipRequired) {
      setStores(null)
      setEditor(null)
      setListError('请登录并开通有效会员后查看店铺')
      setIsAccountModalOpen(true)
      return
    }
    const request = new AbortController()
    pendingList.current = request
    try {
      const result = await api.getStores(request.signal)
      if (request.signal.aborted) return
      setStores(result.stores)
      setListError('')
    } catch (err) {
      if (!request.signal.aborted) setListError(err instanceof Error ? err.message : '加载店铺失败')
    }
  }, [membershipRequired])

  useEffect(() => {
    loadStores()
    if (route || membershipRequired) return () => pendingList.current?.abort()
    const refresh = () => { if (!document.hidden) loadStores() }
    const timer = setInterval(refresh, 15000)
    document.addEventListener('visibilitychange', refresh)
    return () => {
      pendingList.current?.abort()
      clearInterval(timer)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [loadStores, route?.id, membershipRequired])

  // Load account status
  const loadAccountStatus = async () => {
    try {
      const res = await api.getAccountStatus()
      setAccountStatus(res)
    } catch (err) {
      console.error('Failed to load account status:', err)
    }
  }

  // Fetch version and account status
  useEffect(() => {
    loadAccountStatus()
    const accountTimer = setInterval(() => {
      api.getAccountStatus().then(setAccountStatus).catch(() => setAccountStatus(null))
    }, 5000)

    api.getVersion().then((res) => {
      if (res.version) setVersion(res.version)
    }).catch(() => {})

    return () => clearInterval(accountTimer)
  }, [])

  // 检查版本更新
  const checkForUpdate = async (manual = false) => {
    try {
      const res = await api.checkUpdate(manual)
      setUpdateInfo(res)
      if (res.has_update) {
        setIsUpdateModalOpen(true)
        if (manual) {
          toast.info('发现新版本', `检测到新版本 ${res.tag_name}，可立即更新`)
        }
      } else if (manual) {
        toast.success('已是最新版本', `当前版本 v${(res.current_version || version).replace(/^v/, '')} 已是官方最新版本`)
      }
    } catch (err: any) {
      if (manual) {
        toast.error('检查更新失败', err.message || '网络连接超时')
      }
    }
  }

  // 启动静默检查以及每日早上 10:00 自动检查更新
  useEffect(() => {
    // 1. 软件启动 2.5 秒后静默检查一次
    const initialTimer = setTimeout(() => {
      checkForUpdate(false)
    }, 2500)

    // 2. 每日早上 10:00 定时检查逻辑（具备抗休眠唤醒漂移机制）
    let lastCheckedDate = ''
    const checkDailyTenAM = () => {
      const now = new Date()
      const year = now.getFullYear()
      const month = String(now.getMonth() + 1).padStart(2, '0')
      const day = String(now.getDate()).padStart(2, '0')
      const todayDateStr = `${year}-${month}-${day}`

      // 当本地时间到达或超过 10:00 且当天尚未触发过时执行
      if (now.getHours() >= 10 && lastCheckedDate !== todayDateStr) {
        lastCheckedDate = todayDateStr
        checkForUpdate(false)
      }
    }

    // 每分钟轮询一次时间，无性能损耗且能有效应对挂机休眠恢复
    const dailyTimer = setInterval(checkDailyTenAM, 60 * 1000)

    return () => {
      clearTimeout(initialTimer)
      clearInterval(dailyTimer)
    }
  }, [version])

  const openUpdate = () => {
    if (updateInfo?.has_update) setIsUpdateModalOpen(true)
    else checkForUpdate(true)
  }
  const openAccount = () => setIsAccountModalOpen(true)
  const openCreate = () => setEditor('create')
  const toggleDarkMode = () => setDarkMode(prev => !prev)

  function handleSaved(store: StoreSummary) {
    pendingList.current?.abort()
    setEditor(null)
    setListError('')
    if (editor === 'create') {
      setStores(prev => [store, ...(prev ?? []).filter(row => row.id !== store.id)])
      setLastCreated(store.id)
      window.location.hash = '#/'
      toast.success('已创建店铺', store.name)
    } else {
      setStores(prev => prev?.map(row => row.id === store.id ? store : row) ?? null)
      toast.success('已保存店铺配置', store.name)
    }
  }

  return (
    <div className="h-screen w-screen flex flex-col bg-background text-foreground overflow-hidden">
      <Toaster />
      {!route ? (
        <ManagementCenter
          key={lastCreated}
          stores={stores}
          error={listError}
          version={version}
          hasUpdate={Boolean(updateInfo?.has_update)}
          darkMode={darkMode}
          onToggleDarkMode={toggleDarkMode}
          onOpenAccount={openAccount}
          onOpenUpdate={openUpdate}
          onRefresh={loadStores}
          onCreate={openCreate}
          onEdit={setEditor}
        />
      ) : stores && (route.id === 'all' || stores.some(store => store.id === route.id)) ? (
        <WorkspaceProvider key={route.id} id={route.id}>
          <Suspense fallback={<p className="m-auto" role="status">正在加载工作台…</p>}>
            <Workspace
              activeTab={route.tab}
              stores={stores}
              refreshList={loadStores}
              accountStatus={accountStatus}
              version={version}
              updateInfo={updateInfo}
              darkMode={darkMode}
              onToggleDarkMode={toggleDarkMode}
              onOpenAccount={openAccount}
              onOpenUpdate={openUpdate}
              onCheckUpdate={() => checkForUpdate(true)}
              onCreate={openCreate}
            />
          </Suspense>
        </WorkspaceProvider>
      ) : (
        <main className="m-auto text-center space-y-3">
          <p role="status">{listError || (stores ? '店铺不存在或已移除' : '正在加载店铺…')}</p>
          <a className="inline-block text-primary hover:underline" href="#/">返回全部 Takealot</a>
        </main>
      )}

      {/* Global Account Modal */}
      <AccountModal
        open={isAccountModalOpen}
        onOpenChange={setIsAccountModalOpen}
        status={accountStatus}
        onAuthenticated={setAccountStatus}
        version={version}
        updateInfo={updateInfo}
        onOpenUpdate={() => setIsUpdateModalOpen(true)}
        onCheckUpdate={() => checkForUpdate(true)}
      />

      {editor && (
        <AddStoreModal store={editor === 'create' ? undefined : editor}
          onClose={() => setEditor(null)} onSuccess={handleSaved} />
      )}

      {/* Global Automatic Update Modal */}
      <UpdateModal
        open={isUpdateModalOpen}
        onOpenChange={setIsUpdateModalOpen}
        updateInfo={updateInfo}
        currentVersion={version}
      />
    </div>
  )
}

export default App
