import { useState } from 'react'
import { ago, clock, server, type Upload } from './api'
import { useTitle } from './nav'
import { Mark, Problem } from './parts'
import { useLoad } from './useLoad'

type Complaint = { reason: string; note: string; createdAt: number }
type Data = { open: boolean; apps: (Upload & { complaints: Complaint[] })[] }

const says: Record<Upload['state'], string> = {
  queued: 'Waiting',
  building: 'Building',
  starting: 'Starting',
  live: 'Online',
  asleep: 'Asleep',
  refused: 'Refused',
  failed: 'Failed',
  expired: 'Ended',
  removed: 'Removed',
}
const online = (a: Upload) => ['queued', 'building', 'starting', 'live', 'asleep'].includes(a.state)
const mark = (a: Upload) => (a.state === 'live' || a.state === 'asleep' ? 'live' : online(a) ? 'building' : a.state === 'refused' || a.state === 'failed' ? 'failed' : 'old')

// Visitors is where I watch what other people put on my server.
export function Visitors({ signOut }: { signOut: () => void }) {
  useTitle('Visitors’ apps')
  const { data, problem, refresh } = useLoad(() => server.call<Data>('/visitors'), signOut, () => 3000)
  const [sure, setSure] = useState(false)
  const [failed, setFailed] = useState('')
  if (!data) return <p className="loading">{problem === 'Not found' ? 'Visitor uploads aren’t set up on this server.' : problem || 'Loading'}</p>
  const act = (path: string, method: string, body?: unknown) => {
    setSure(false)
    server.call(path, method, body).then(
      () => {
        setFailed('')
        void refresh()
      },
      (e: Error) => setFailed(e.message),
    )
  }
  const now = data.apps.filter(online).sort((a, b) => b.reports - a.reports)
  const before = data.apps.filter((a) => !online(a))
  return (
    <>
      <div className="title">
        <h1>Visitors’ apps</h1>
        {!data.open ? (
          <button onClick={() => act('/visitors/open', 'PUT', { open: true })}>Open to visitors</button>
        ) : sure ? (
          <div className="actions">
            <button className="danger full" onClick={() => act('/visitors/open', 'PUT', { open: false })}>
              Remove {now.length === 1 ? '1 app' : `${now.length} apps`} and close
            </button>
            <button className="quiet-button" onClick={() => setSure(false)}>
              Cancel
            </button>
          </div>
        ) : (
          <button className="danger" onClick={() => (now.length ? setSure(true) : act('/visitors/open', 'PUT', { open: false }))}>
            Switch everything off
          </button>
        )}
      </div>
      <Problem text={failed || problem} />
      <p className="quiet">{data.open ? `Anyone can upload an app. ${now.length} of 20 places are taken.` : 'Nobody can upload anything right now. When you open it, the front page invites people to put an app online for an hour to a day. You can switch it off here at any time, and that removes every app.'}</p>
      <List apps={now} remove={(id) => act(`/visitors/${id}`, 'DELETE')} />
      {before.length > 0 && (
        <>
          <h2 className="earlier">In the last week</h2>
          <List apps={before} />
        </>
      )}
    </>
  )
}

function List({ apps, remove }: { apps: Data['apps']; remove?: (id: string) => void }) {
  return (
    <ul className="guests">
      {apps.map((a) => (
        <li key={a.id}>
          <span className={'status ' + mark(a)}>
            <Mark state={mark(a)} />
            {says[a.state]}
          </span>
          <div>
            <b>{a.url ? <a href={a.url} target="_blank" rel="noreferrer">{a.name}</a> : a.name}</b>
            <small>
              Uploaded {ago(a.createdAt)}
              {a.sureTo > 0 && online(a) && `, here until ${clock(a.sureTo)} or later`}
              {a.reason && !online(a) && `. ${a.reason}`}
              {a.findings[0] && `. ${a.findings.map((f) => f.title).join(', ')}`}
            </small>
            {a.complaints.map((c, i) => (
              <p key={i} className="problem">
                Reported: {c.reason}
                {c.note && `. “${c.note}”`}
              </p>
            ))}
          </div>
          {remove && (
            <button className="danger" onClick={() => remove(a.id)} aria-label={`Remove ${a.name}`}>
              Remove
            </button>
          )}
        </li>
      ))}
    </ul>
  )
}
