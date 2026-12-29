import { useCallback, useEffect, useRef, useState } from 'react'
import { SignedOut } from './api'

// useLoad fetches something now and again every few seconds.
export function useLoad<T>(load: () => Promise<T>, signOut: () => void, every = 2000) {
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
  useEffect(() => {
    void refresh()
    const timer = setInterval(() => document.hidden || void refresh(), every)
    return () => clearInterval(timer)
  }, [refresh, every])
  return { data, problem, refresh }
}
