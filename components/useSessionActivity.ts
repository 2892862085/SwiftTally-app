'use client'

import { useEffect } from 'react'
import { auth, type Session } from '@/lib/api'

const interactionEvents = ['pointerdown', 'pointermove', 'keydown', 'input', 'wheel', 'touchmove'] as const

// Only real input can extend an authenticated session. Loading, polling,
// changing tab visibility and updating the on-screen clock never do so.
export function useSessionActivity(session: Session) {
  useEffect(() => {
    const channel =
      typeof BroadcastChannel === 'undefined'
        ? null
        : new BroadcastChannel('swift:activity:' + session.user.id)
    let deadline = Date.parse(session.expires_at)
    let timer = 0
    let lastRequest = 0
    let pending = false
    let active = true

    function checkDeadline() {
      clearTimeout(timer)
      const remaining = deadline - Date.now()
      if (remaining > 0) {
        timer = window.setTimeout(checkDeadline, Math.min(remaining, 2147483647))
      } else if (active) {
        active = false
        window.dispatchEvent(new Event('swift:expired'))
      }
    }
    function extend(next: number) {
      if (!active || !Number.isFinite(next) || next <= deadline) return
      deadline = next
      checkDeadline()
    }
    if (channel) channel.onmessage = (event) => extend(event.data)
    async function interact(event: Event) {
      if (!active || !event.isTrusted || document.hidden) return
      if (
        event instanceof PointerEvent &&
        event.type === 'pointermove' &&
        !event.movementX &&
        !event.movementY
      )
        return
      const now = Date.now()
      if (now >= deadline) {
        checkDeadline()
        return
      }
      if (pending || now - lastRequest < 15000) return
      lastRequest = now
      pending = true
      try {
        const { expires_at } = await auth.recordActivity()
        if (!active) return
        const next = Date.parse(expires_at)
        extend(next)
        channel?.postMessage(next)
      } catch {
        // The API handles 401. Network errors keep the last confirmed deadline.
      } finally {
        pending = false
      }
    }
    checkDeadline()
    for (const type of interactionEvents)
      window.addEventListener(type, interact, { passive: true, capture: true })
    document.addEventListener('visibilitychange', checkDeadline)
    window.addEventListener('pageshow', checkDeadline)
    return () => {
      active = false
      clearTimeout(timer)
      channel?.close()
      for (const type of interactionEvents) window.removeEventListener(type, interact, true)
      document.removeEventListener('visibilitychange', checkDeadline)
      window.removeEventListener('pageshow', checkDeadline)
    }
  }, [session.user.id, session.expires_at])
}
