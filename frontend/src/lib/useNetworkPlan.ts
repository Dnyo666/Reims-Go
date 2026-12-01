import { useEffect, useState } from 'react'
import { parseAppError } from '../i18n'
import type { ParsedAppError } from '../i18n'
import type { VMNetworkPlan } from '../types'
import { api } from '../wails'

export function useNetworkPlan(name: string, mode: string, uplink: string, enabled: boolean, refreshKey?: unknown) {
  const [plan, setPlan] = useState<VMNetworkPlan | null>(null)
  const [planning, setPlanning] = useState(false)
  const [planError, setPlanError] = useState<ParsedAppError | null>(null)
  const requestKey = JSON.stringify([name, mode, uplink, enabled, refreshKey])
  const [settledKey, setSettledKey] = useState('')

  useEffect(() => {
    setPlan(null)
    setPlanError(null)
    if (!enabled || !name || (mode === 'bridge' && !uplink)) {
      setPlanning(false)
      return
    }
    let active = true
    let inFlight = false
    const poll = mode === 'bridge'
    let timer: ReturnType<typeof setTimeout> | undefined
    setPlanning(true)
    const refresh = async () => {
      if (!active || inFlight) return
      clearTimeout(timer)
      if (document.visibilityState === 'hidden') return
      inFlight = true
      try {
        const next = await api.GetVMNetworkPlan(name, mode, uplink)
        if (!active) return
        setPlan(next)
        setPlanError(null)
        setSettledKey(requestKey)
      } catch (err) {
        if (active) { setPlanError(parseAppError(err)); setSettledKey(requestKey) }
      } finally {
        inFlight = false
        if (active) {
          setPlanning(false)
          if (poll) timer = setTimeout(refresh, 2500)
        }
      }
    }
    const onVisible = () => { if (document.visibilityState === 'visible') void refresh() }
    window.addEventListener('focus', refresh)
    document.addEventListener('visibilitychange', onVisible)
    timer = setTimeout(refresh, 150)
    return () => {
      active = false
      clearTimeout(timer)
      window.removeEventListener('focus', refresh)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [name, mode, uplink, enabled, refreshKey, requestKey])

  const current = settledKey === requestKey
  const pending = !!enabled && !!name && (mode !== 'bridge' || !!uplink) && (!current || planning)
  return { plan: current ? plan : null, planning: pending, planError: current ? planError : null }
}
