import { useCallback, useEffect, useRef, useState } from 'react'
import { SignedOut } from './api'

// useLoad fetches something now and again every few seconds.
export function useLoad<T>(load: () => Promise<T>, signOut: () => void, every: (data?: T) => number) {
  const [data, setData] = useState<T>()
  const [problem, setProblem] = useState('')
  const latest = useRef({ load, signOut })
  latest.current = { load, signOut }
  const refresh = useCallback(async () => {
    try {
      setData(await latest.current.load())
      setProblem('')
    } catch (e) {
      if (e instanceof SignedOut) latest.current.signOut()
      else setProblem((e as Error).message)
    }
  }, [])
  const wait = every(data)
  useEffect(() => void refresh(), [refresh])
  useEffect(() => {
    const timer = setInterval(() => document.hidden || void refresh(), wait)
    // Catch up straight away when you come back to the tab.
    const seen = () => document.hidden || void refresh()
    document.addEventListener('visibilitychange', seen)
    return () => {
      clearInterval(timer)
      document.removeEventListener('visibilitychange', seen)
    }
  }, [refresh, wait])
  return { data, problem, refresh }
}
