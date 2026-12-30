import { useEffect, useRef, useState, type FormEvent } from 'react'
import { ExternalLink } from 'lucide-react'
import { api } from '../../api/client'
import type { StoreSummary } from '../../types'
import { Dialog, DialogFooter } from '../ui/dialog'
import { Button } from '../ui/button'
import { Input } from '../ui/input'
import { toast } from '../ui/use-toast'

interface AddStoreModalProps {
  store?: StoreSummary
  onClose: () => void
  onSuccess: (store: StoreSummary) => void
}

// Mounted only while open. Existing credentials never need to be fetched here.
export function AddStoreModal({ store, onClose, onSuccess }: AddStoreModalProps) {
  const mounted = useRef(false)
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])
  const [name, setName] = useState(store?.name ?? '')
  const [group, setGroup] = useState(store?.group ?? '')
  const [authorization, setAuthorization] = useState('')
  const [proxy, setProxy] = useState('')
  const [error, setError] = useState('')
  const [sellerName, setSellerName] = useState<string | null>(null)
  const [pricing, setPricing] = useState({ price_decrease_step: 1, price_increase_step: 1, interval_minutes: 5 })
  const [testing, setTesting] = useState(false)
  const [saving, setSaving] = useState(false)
  const busy = saving || testing
  const running = store?.status.is_running

  async function testAPI() {
    setTesting(true)
    setError('')
    setSellerName(null)
    try {
      const res = await api.testStore(authorization.trim(), proxy.trim())
      if (res.success) {
        setSellerName(res.display_name || '')
      } else {
        setError(res.message || '授权验证失败')
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : '授权验证失败')
    } finally {
      setTesting(false)
    }
  }

  async function save(event: FormEvent) {
    event.preventDefault()
    if (busy) return
    if (!name.trim()) {
      setError('请填写店铺别名')
      return
    }
    setError('')
    setSaving(true)
    const fields = {
      name: name.trim(),
      group: group.trim(),
      ...(authorization.trim() && !running ? { authorization: authorization.trim() } : {}),
    }
    try {
      const result = store
        ? await api.updateStore({ id: store.id, ...fields })
        : await api.createStore({ ...fields, ...pricing, proxy_url: proxy.trim(), seller_name: sellerName ?? '' })
      if (mounted.current) onSuccess(result.store)
    } catch (err) {
      setError(err instanceof Error ? err.message : '保存失败，请重试')
      setSaving(false)
    }
  }

  return (
    <Dialog
      open
      onOpenChange={open => { if (!open && !saving) onClose() }}
      title={store ? '配置店铺' : '新建 Takealot'}
      description={store ? '跟价参数和代理可在工作台的店铺设置中修改。' : '填写别名即可创建，卖家 API 可稍后配置。新店默认停止跟价。'}
      maxWidth="md"
    >
      <form onChange={() => setError('')} onSubmit={save} className="space-y-4 max-h-[70vh] overflow-y-auto p-1">
        <fieldset disabled={busy} className="space-y-4 text-sm">
          <label className="block space-y-1.5">
            <span className="font-medium">店铺别名</span>
            <Input required autoFocus value={name} maxLength={Math.max(42, store?.name.length ?? 0)}
              onChange={e => setName(e.target.value)} placeholder="如 Cape Town 家居店" />
          </label>
          <label className="block space-y-1.5">
            <span className="font-medium">分组<span className="text-muted-foreground">（可选）</span></span>
            <Input maxLength={30} value={group} onChange={e => setGroup(e.target.value)} placeholder="如 家居" />
          </label>
          <div className="space-y-1.5">
            <div className="flex justify-between items-center">
              <label htmlFor="store-api" className="font-medium">卖家 API 授权<span className="text-muted-foreground">（可选）</span></label>
              {store ? (
                <button
                  type="button"
                  onClick={() => {
                    api.launchAntBrowser(store.id, 'seller').catch(err =>
                      toast.error('无法打开卖家中心', err instanceof Error ? err.message : String(err))
                    )
                  }}
                  className="inline-flex items-center gap-1 text-primary text-xs hover:underline"
                >
                  在指纹浏览器打开卖家中心 <ExternalLink className="size-3" />
                </button>
              ) : (
                <span className="text-muted-foreground text-xs">创建后可在该店独立指纹浏览器中打开卖家中心</span>
              )}
            </div>
            <Input id="store-api" type="password" autoComplete="new-password" disabled={running}
              placeholder={store?.api_configured ? '已配置，留空保留原授权' : '稍后配置，或输入 Key …'}
              value={authorization} onChange={e => { setAuthorization(e.target.value); setSellerName(null) }} />
            {running && <p className="text-xs text-muted-foreground">请停止该店跟价后再更换授权。</p>}
          </div>
          {!store && (
            <>
              <details className="text-xs">
                <summary className="cursor-pointer font-medium text-muted-foreground">高级设置（代理与跟价参数）</summary>
                <label className="block space-y-1.5 mt-3">
                  <span>独立代理（可选）</span>
                  <Input value={proxy} autoComplete="off" placeholder="留空使用本机网络"
                    onChange={e => { setProxy(e.target.value); setSellerName(null) }} />
                </label>
                <div className="mt-3 grid grid-cols-3 gap-2">
                  {([
                    ['price_decrease_step', '降价步长 (R)'],
                    ['price_increase_step', '提价步长 (R)'],
                    ['interval_minutes', '巡检周期 (分)'],
                  ] as const).map(([key, label]) => (
                    <label key={key} className="space-y-1.5">
                      <span>{label}</span>
                      <Input type="number" min="1" value={pricing[key]}
                        onChange={e => setPricing({ ...pricing, [key]: Number(e.target.value) || 1 })} />
                    </label>
                  ))}
                </div>
              </details>
              {authorization.trim() && (
                <div className="flex items-center gap-2">
                  <Button type="button" size="sm" variant="outline" loading={testing} onClick={testAPI}>验证授权</Button>
                  {sellerName !== null && (
                    <span role="status" className="text-xs text-emerald-600">
                      验证通过{sellerName && ` · ${sellerName}`}
                    </span>
                  )}
                </div>
              )}
            </>
          )}
        </fieldset>
        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
        <DialogFooter className="gap-2 pt-1">
          <Button type="button" variant="outline" onClick={onClose} disabled={saving}>取消</Button>
          <Button type="submit" loading={saving} disabled={testing}>{store ? '保存配置' : '创建并返回列表'}</Button>
        </DialogFooter>
      </form>
    </Dialog>
  )
}
