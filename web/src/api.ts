import { createContext, useContext } from 'react'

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
  // Only a preview has these.
  pull?: number
  title?: string
}

export type Row = Project & { versions: Version[] }
export type Details = { project: Project; versions: Version[]; settings: string[]; previewSettings: string[]; previews: Row[]; parent: string }

// Api is everything the pages need from the platform. The demo dashboard has
// its own one, which plays back recorded builds in the browser.
export type Api = {
  base: string // where the dashboard's pages start
  demo?: { push: (project: string, change: Change) => void }
  call: <T>(path: string, method?: string, body?: unknown) => Promise<T>
  // logs passes on each line of a version's log, and returns a way to stop.
  logs: (version: number, onLines: (lines: string[]) => void) => () => void
}
export type Change = 'good' | 'typo' | 'crash'

export class SignedOut extends Error {}

export const server: Api = {
  base: '',
  async call<T>(path: string, method = 'GET', body?: unknown) {
    let res: Response
    try {
      res = await fetch('/api' + path, { method, body: body === undefined || body instanceof FormData ? body : JSON.stringify(body) })
    } catch {
      throw new Error('I can’t reach the server. Check your connection.')
    }
    if (res.status === 401 && path !== '/login') throw new SignedOut()
    const isJSON = res.headers.get('Content-Type')?.includes('json')
    if (!res.ok) throw new Error(isJSON ? (await res.json()).error : 'The server isn’t answering. Try again.')
    return (isJSON ? await res.json() : await res.text()) as T
  },
  logs: (version, onLines) => stream(`/api/versions/${version}/logs`, onLines),
}

export function stream(url: string, onLines: (lines: string[]) => void) {
  const source = new EventSource(url)
  // Lines arrive in bursts. Pass them on once per frame, so long logs stay fast.
  let waiting: string[] = []
  let frame = 0
  source.onmessage = (e) => {
    waiting.push(JSON.parse(e.data) as string)
    frame ||= requestAnimationFrame(() => {
      onLines(waiting)
      waiting = []
      frame = 0
    })
  }
  source.addEventListener('end', () => source.close())
  return () => {
    source.close()
    cancelAnimationFrame(frame)
  }
}

export const ApiContext = createContext<Api>(server)
export const useApi = () => useContext(ApiContext)

export const isGitHub = (repo: string) => repo.startsWith('https://github.com/')

export const busy = (v?: Version | null) => !!v && ['waiting', 'building', 'starting'].includes(v.state)

export const label: Record<State, string> = {
  waiting: 'Waiting',
  building: 'Building',
  starting: 'Checking',
  live: 'Live',
  old: 'Replaced',
  failed: 'Failed',
  crashed: 'Crashed',
  skipped: 'Skipped',
}

const now = () => Date.now() / 1000

export function ago(seconds: number) {
  const s = Math.max(0, now() - seconds)
  if (s < 60) return 'just now'
  if (s < 7 * 86400) return `${span(s)} ago`
  return new Date(seconds * 1000).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })
}

// span writes a number of seconds the way people say it: "14 s", "3 h", "6 days".
export function span(s: number) {
  if (s < 60) return `${Math.max(1, Math.round(s))} s`
  if (s < 3600) return `${Math.floor(s / 60)} min`
  if (s < 86400) return `${Math.floor(s / 3600)} h`
  const days = Math.floor(s / 86400)
  return days === 1 ? '1 day' : `${days} days`
}

// plain turns the reasons that come from deep inside the platform into words.
export function plain(reason: string) {
  if (/^Stopped answering: .*(refused|timeout|deadline|EOF|reset)/i.test(reason)) return 'It went live, then stopped answering.'
  if (reason.startsWith('the build stopped')) return 'The build stopped with an error.'
  return reason && reason[0]!.toUpperCase() + reason.slice(1).replace(/([^.])$/, '$1.')
}

// An app that a visitor uploaded.
export type Upload = {
  id: string
  name: string
  kind: 'site' | 'server' | ''
  state: 'queued' | 'building' | 'starting' | 'live' | 'asleep' | 'refused' | 'failed' | 'expired' | 'removed'
  reason: string
  findings: { file: string; line: number; title: string; why: string }[]
  createdAt: number
  liveAt: number
  url: string
  ahead: number
  sureTo: number
  endsAt: number
  reports: number
}

export const clock = (seconds: number) => new Date(seconds * 1000).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' })
