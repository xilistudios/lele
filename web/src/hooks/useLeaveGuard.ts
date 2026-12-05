import { useEffect } from 'react'
import { useBlocker } from 'react-router-dom'

type LeaveGuardOptions = {
  isDirty: boolean
  keepsDraft: (nextPathname: string) => boolean
  onLeave?: () => void
}

export type LeaveGuard = {
  isBlocked: boolean
  stay: () => void
  discard: () => void
}

export function useLeaveGuard({ isDirty, keepsDraft, onLeave }: LeaveGuardOptions): LeaveGuard {
  const blocker = useBlocker(({ nextLocation }) => isDirty && !keepsDraft(nextLocation.pathname))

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
      if (blocker.state !== 'blocked') return
      onLeave?.()
      blocker.proceed()
    },
  }
}
