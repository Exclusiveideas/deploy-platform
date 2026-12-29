export type State = 'waiting' | 'building' | 'starting' | 'live' | 'old' | 'failed' | 'crashed' | 'skipped'

export type Version = {
  id: number
  number: number
  commit: string
  message: string
  state: State
  reason: string
  createdAt: number
  liveAt: number
  canRollBack?: boolean
}

export type Project = {
  name: string
  repo: string
  branch: string
  domain: string
  port: number
  healthPath: string
  live: number
  latest?: Version | null
}

export class SignedOut extends Error {}

export async function call<T>(path: string, method = 'GET', body?: unknown): Promise<T> {
  const res = await fetch('/api' + path, { method, body: body === undefined ? undefined : JSON.stringify(body) })
  if (res.status === 401 && path !== '/login') throw new SignedOut()
  const isJSON = res.headers.get('Content-Type')?.includes('json')
  if (!res.ok) throw new Error(isJSON ? (await res.json()).error : 'The server isn’t answering. Try again.')
  return (isJSON ? await res.json() : await res.text()) as T
}

export const busy = (v?: Version | null) => !!v && ['waiting', 'building', 'starting'].includes(v.state)

export const label: Record<State, string> = {
  waiting: 'Waiting',
  building: 'Building',
  starting: 'Starting',
  live: 'Live',
  old: 'Replaced',
  failed: 'Failed',
  crashed: 'Crashed',
  skipped: 'Skipped',
}

export function ago(seconds: number) {
  const s = Math.max(0, Date.now() / 1000 - seconds)
  if (s < 60) return 'just now'
  if (s < 3600) return `${Math.floor(s / 60)} min ago`
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`
  return new Date(seconds * 1000).toLocaleDateString()
}
