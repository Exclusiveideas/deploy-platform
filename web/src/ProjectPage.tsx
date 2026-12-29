import { useEffect, useRef, useState, type FormEvent } from 'react'
import { ago, busy, call, label, type Project, type Version } from './api'
import { useLoad } from './useLoad'

type Data = { project: Project; versions: Version[]; settings: string[] }
type Props = { name: string; go: (to: string) => void; signOut: () => void }

export function ProjectPage({ name, go, signOut }: Props) {
  const { data, problem, refresh } = useLoad(() => call<Data>(`/projects/${name}`), signOut)
  const [picked, setPicked] = useState<number>()
  const [doing, setDoing] = useState('')
  const [failed, setFailed] = useState('')
  if (!data) return <p>{problem || 'Loading'}</p>
  const { project, versions, settings } = data
  const live = versions.find((v) => v.id === project.live)
  const shown = versions.find((v) => v.id === picked) ?? versions[0]

  const act = async (what: string, work: () => Promise<unknown>) => {
    setDoing(what)
    setFailed('')
    try {
      await work()
      setPicked(undefined)
      await refresh()
    } catch (e) {
      setFailed((e as Error).message)
    }
    setDoing('')
  }
  const remove = () => {
    if (prompt(`This takes ${project.domain} offline and deletes its history. Type ${name} to confirm.`) !== name) return
    void act('delete', async () => {
      await call(`/projects/${name}`, 'DELETE')
      go('/')
    })
  }

  return (
    <>
      <div className="title">
        <div>
          <h1>{name}</h1>
          <p className="quiet">
            <a href={`//${project.domain}${location.port && ':' + location.port}`} target="_blank" rel="noreferrer">
              {project.domain}
            </a>{' '}
            from {project.repo.replace('https://github.com/', '')}, branch {project.branch}
          </p>
        </div>
        <button disabled={!!doing} onClick={() => act('deploy', () => call(`/projects/${name}/deploy`, 'POST'))}>
          Deploy the newest code
        </button>
      </div>
      {(failed || problem) && <p className="problem" role="alert">{failed || problem}</p>}
      <p className="now">
        {live ? (
          <>
            Visitors see <b>version {live.number}</b>: {live.message}
          </>
        ) : (
          'Nothing is live yet.'
        )}
      </p>
      <div className="columns">
        <section aria-label="Versions">
          <h2>Versions</h2>
          <ol className="versions">
            {versions.map((v) => (
              <li key={v.id} className={v.id === shown?.id ? 'picked' : ''}>
                <button className="row" aria-pressed={v.id === shown?.id} onClick={() => setPicked(v.id)}>
                  <span>
                    <b>{v.number}</b> {v.message || 'Getting the code'}
                  </span>
                  <span className="quiet">
                    <b className={'state ' + v.state}>{label[v.state]}</b> {ago(v.createdAt)} {v.commit.slice(0, 7)}
                  </span>
                </button>
                {v.canRollBack && (
                  <button className="small" disabled={!!doing} onClick={() => act('back' + v.id, () => call(`/projects/${name}/rollback`, 'POST', { version: v.id }))}>
                    {doing === 'back' + v.id ? 'Going back' : 'Go back to this'}
                  </button>
                )}
              </li>
            ))}
          </ol>
        </section>
        {shown && <Log key={shown.id} version={shown} />}
      </div>
      <Settings name={name} names={settings} saved={refresh} />
      <Output name={name} />
      <button className="danger" disabled={!!doing} onClick={remove}>
        Delete this project
      </button>
    </>
  )
}

function Log({ version }: { version: Version }) {
  const [lines, setLines] = useState<string[]>([])
  const box = useRef<HTMLPreElement>(null)
  useEffect(() => {
    setLines([])
    const source = new EventSource(`/api/versions/${version.id}/logs`)
    source.onmessage = (e) => setLines((l) => [...l, JSON.parse(e.data) as string])
    source.addEventListener('end', () => source.close())
    return () => source.close()
  }, [version.id])
  // Follow new lines, unless you scrolled up to read something.
  const follow = useRef(true)
  useEffect(() => {
    if (follow.current && box.current) box.current.scrollTop = box.current.scrollHeight
  }, [lines])
  return (
    <section aria-label="Log">
      <h2>
        Version {version.number} {busy(version) && <span className="quiet">in progress</span>}
      </h2>
      {version.reason && <p className={version.state === 'skipped' ? 'quiet' : 'problem'}>{version.reason}</p>}
      <pre
        ref={box}
        tabIndex={0}
        onScroll={(e) => {
          const b = e.currentTarget
          follow.current = b.scrollHeight - b.scrollTop - b.clientHeight < 30
        }}
      >
        {lines.join('\n') || 'Waiting for the first line'}
      </pre>
    </section>
  )
}

function Settings({ name, names, saved }: { name: string; names: string[]; saved: () => void }) {
  const [key, setKey] = useState('')
  const [value, setValue] = useState('')
  const [note, setNote] = useState('')
  const save = async (k: string, v: string) => {
    try {
      await call(`/projects/${name}/env`, 'PUT', { [k]: v })
      setKey('')
      setValue('')
      setNote('Saved. It takes effect with the next version.')
      saved()
    } catch (e) {
      setNote((e as Error).message)
    }
  }
  return (
    <details className="panel">
      <summary>Settings and passwords ({names.length})</summary>
      <p className="quiet">Your app reads these as environment variables. Values are never shown again.</p>
      <ul className="names">
        {names.map((n) => (
          <li key={n}>
            <code>{n}</code>
            <button className="small" onClick={() => save(n, '')}>
              Remove
            </button>
          </li>
        ))}
      </ul>
      <form
        className="pair"
        onSubmit={(e: FormEvent) => {
          e.preventDefault()
          if (value) void save(key, value)
        }}
      >
        <input required aria-label="Setting name" placeholder="API_KEY" value={key} onChange={(e) => setKey(e.target.value)} />
        <input required aria-label="Value" type="password" autoComplete="off" placeholder="Value" value={value} onChange={(e) => setValue(e.target.value)} />
        <button>Save</button>
      </form>
      {note && <p role="status">{note}</p>}
    </details>
  )
}

function Output({ name }: { name: string }) {
  const [text, setText] = useState('')
  const load = () => call<string>(`/projects/${name}/output`).then((t) => setText(t || 'It hasn’t printed anything.'), (e: Error) => setText(e.message))
  return (
    <details className="panel" onToggle={(e) => e.currentTarget.open && void load()}>
      <summary>What the live app is printing</summary>
      <pre tabIndex={0}>{text}</pre>
      <button className="small" onClick={load}>
        Refresh
      </button>
    </details>
  )
}
