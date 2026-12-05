import { useEffect } from 'react'
import { useBlocker } from 'react-router-dom'

export function keepsSettingsDraft(pathname: string): boolean {
  if (pathname === '/settings') return true
  if (!pathname.startsWith('/settings/')) return false
  return !pathname.startsWith('/settings/agent/')
}

export function useSettingsLeaveGuard(isDirty: boolean) {
  const blocker = useBlocker(
    ({ nextLocation }) => isDirty && !keepsSettingsDraft(nextLocation.pathname),
  )

  useEffect(() => {
    if (!isDirty) return
    const onBeforeUnload = (event: BeforeUnloadEvent) => {
      event.preventDefault()
      event.returnValue = ''
    }
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => window.removeEventListener('beforeunload', onBeforeUnload)
  }, [isDirty])

  return {
    isBlocked: blocker.state === 'blocked',
    stay: () => {
      if (blocker.state === 'blocked') blocker.reset()
    },
    discard: () => {
      if (blocker.state === 'blocked') blocker.proceed()
    },
  }
}
