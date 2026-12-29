import type { CSSProperties } from 'react'
import { busy, label, span, useApi, type State, type Version } from './api'

// Mark shows a state as a road sign: green to go, an orange diamond where work
// is going on, a red octagon for stop. The shapes differ, so colour isn't needed.
export function Mark({ state }: { state: State }) {
  return (
    <svg className={'mark ' + state} viewBox="0 0 20 20" aria-hidden="true">
      {state === 'live' && (
        <>
          <circle cx="10" cy="10" r="9.5" />
          <path d="M5.8 10.4l2.9 2.9 5.6-6" />
        </>
      )}
      {(state === 'waiting' || state === 'building' || state === 'starting') && <rect x="3.4" y="3.4" width="13.2" height="13.2" rx="1.8" transform="rotate(45 10 10)" />}
      {(state === 'failed' || state === 'crashed') && (
        <>
          <path className="shape" d="M6.2.8h7.6l5.4 5.4v7.6l-5.4 5.4H6.2L.8 13.8V6.2z" />
          <path d="M6.8 6.8l6.4 6.4M13.2 6.8l-6.4 6.4" />
        </>
      )}
      {(state === 'old' || state === 'skipped') && <circle className="hollow" cx="10" cy="10" r="6" />}
    </svg>
  )
}

export function Status({ state }: { state: State }) {
  return (
    <span className={'status ' + state}>
      <Mark state={state} />
      {label[state]}
    </span>
  )
}

export const message = (v: Version) => v.message || (v.state === 'waiting' ? 'Waiting for its turn' : 'Getting the code')

type Stretch = { version?: Version; seconds: number; tries: Version[] }

// stretches works out what visitors saw over time: which version was live, for
// how long, and which versions were tried meanwhile without ever going live.
function stretches(versions: Version[]): Stretch[] {
  const list: Stretch[] = [{ seconds: 0, tries: [] }]
  for (const v of [...versions].sort((a, b) => a.number - b.number)) {
    const last = list[list.length - 1]!
    if (!v.liveAt) {
      last.tries.push(v)
      continue
    }
    if (last.version) last.seconds = v.liveAt - last.version.liveAt
    list.push({ version: v, seconds: Date.now() / 1000 - v.liveAt, tries: [] })
  }
  return list.filter((s) => s.version || s.tries.length)
}

// Road is a project's history, drawn as the road its visitors drove on. The
// newest version is on the right.
export function Road({ versions, picked, pick, most = 7 }: { versions: Version[]; picked?: number; pick?: (v: Version) => void; most?: number }) {
  const list = stretches(versions).slice(-most)
  if (!list.length) return null
  return (
    <ol className={pick ? 'road' : 'road small'} aria-label="What visitors saw, oldest first">
      {list.map((s, i) => {
        const live = s.version?.state === 'live'
        // The square root keeps a version that ran for a month from hiding the rest.
        const style = { '--grow': Math.min(12, 1 + Math.sqrt(s.seconds / 7200)) } as CSSProperties
        const text = s.version ? `Version ${s.version.number}, live for ${span(s.seconds)}` : 'Nothing was live yet'
        return (
          <li key={s.version?.id ?? 'none' + i} style={style} className={live ? 'live' : s.version ? '' : 'none'}>
            {pick && s.version ? (
              <button className="lane" aria-label={text} title={text} aria-pressed={picked === s.version.id} onClick={() => pick(s.version!)}>
                {s.version.number}
              </button>
            ) : (
              <span className="lane" title={text}>
                {s.version?.number}
              </span>
            )}
            <span className="under">
              {s.tries.slice(-3).map((v) =>
                pick ? (
                  <button key={v.id} aria-label={`Version ${v.number}: ${label[v.state]}`} title={`Version ${v.number}: ${label[v.state]}`} aria-pressed={picked === v.id} onClick={() => pick(v)}>
                    <Mark state={v.state} />
                    {v.number}
                  </button>
                ) : (
                  <span key={v.id} title={`Version ${v.number}: ${label[v.state]}`}>
                    <Mark state={v.state} />
                  </span>
                ),
              )}
              {pick && !s.tries.length && s.version && <small>{span(s.seconds)}</small>}
            </span>
          </li>
        )
      })}
    </ol>
  )
}

export const siteURL = (domain: string) => `//${domain}${location.port && ':' + location.port}`

// Sign says what visitors see right now. It's the only big green thing in the
// dashboard, so green always means "open to visitors".
export function SignText({ live }: { live?: Version }) {
  if (!live) return <p className="seen">Nothing is live yet</p>
  return (
    <p className="seen" key={live.id}>
      <b>Version {live.number}</b>
      <span>{live.message}</span>
      <small>Live for {span(Date.now() / 1000 - live.liveAt)}</small>
    </p>
  )
}

export function Site({ domain }: { domain: string }) {
  const { demo } = useApi()
  if (demo) return <span className="site">{domain}</span>
  return (
    <a className="site" href={siteURL(domain)} target="_blank" rel="noreferrer">
      {domain}
      <svg viewBox="0 0 16 16" aria-hidden="true">
        <path d="M4 12L12 4M5.5 4H12v6.5" />
      </svg>
      <span className="hidden"> (opens in a new tab)</span>
    </a>
  )
}

export function Problem({ text }: { text: string }) {
  if (!text) return null
  return (
    <p className="problem" role="alert">
      {text}
    </p>
  )
}

export const inProgress = (versions: Version[]) => versions.find((v) => v.state === 'building' || v.state === 'starting') ?? versions.find(busy)
