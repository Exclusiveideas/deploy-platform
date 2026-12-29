import { useEffect, useRef, useState, type FormEvent } from 'react'
import { clock, server, stream, type Upload } from './api'
import { Link, useTitle } from './nav'
import { Mark, Problem } from './parts'
import { useLoad } from './useLoad'

type Status = { open: boolean; app: Upload | null }

const working = (a?: Upload | null) => !!a && ['queued', 'building', 'starting'].includes(a.state)

// Anyone can put their own app online here, for a while.
export function Try() {
  useTitle('Put your own app online')
  const { data, problem, refresh } = useLoad(() => server.call<Status>('/try'), () => {}, (d) => (working(d?.app) ? 1000 : 10000))
  const [again, setAgain] = useState('') // the finished upload they've moved on from
  if (!data) return <main className="dashboard"><p className="loading">{problem || 'Loading'}</p></main>
  const app = data.app && data.app.id !== again ? data.app : null
  return (
    <main className="dashboard">
      <Problem text={problem} />
      {app ? <Yours app={app} refresh={refresh} another={() => setAgain(app.id)} open={data.open} /> : <Choose open={data.open} done={refresh} />}
    </main>
  )
}

function Choose({ open, done }: { open: boolean; done: () => Promise<void> }) {
  const [file, setFile] = useState<File>()
  const [link, setLink] = useState('')
  const [over, setOver] = useState(false)
  const [problem, setProblem] = useState('')
  const [sending, setSending] = useState(false)
  const pick = (f?: File) => {
    if (!f) return
    setLink('')
    const fine = /\.zip$/i.test(f.name)
    setFile(fine && f.size <= 10 * 1024 * 1024 ? f : undefined)
    setProblem(!fine ? 'Choose a zip file. On most computers, right-click the folder to compress it.' : f.size > 10 * 1024 * 1024 ? 'That file is larger than 10 MB. Leave out node_modules and large pictures.' : '')
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!file && !link.trim()) return setProblem('Choose a zip file or paste a GitHub link')
    if (file) void send('file', file)
    else void send('link', link.trim())
  }
  const send = async (what: 'file' | 'link' | 'sample', value: File | string) => {
    const form = new FormData()
    form.append(what, value)
    setSending(true)
    setProblem('')
    try {
      await server.call('/try', 'POST', form)
      await done()
    } catch (e) {
      setProblem((e as Error).message)
    }
    setSending(false)
  }
  if (!open)
    return (
      <div className="shut">
        <h1>Uploads are closed right now</h1>
        <p>I open them now and then, so visitors can put their own app on my server for a while. The demo is always open.</p>
        <Link className="button" to="/demo">
          Open the demo dashboard
        </Link>
      </div>
    )
  return (
    <div className="add">
      <form onSubmit={submit}>
        <h1>Put your own app online</h1>
        <p>Upload an app and it gets its own address that you can share with anyone. It stays for at least an hour, and up to a day when there’s room.</p>
        <label
          className={over ? 'drop over' : 'drop'}
          onDragOver={(e) => {
            e.preventDefault()
            setOver(true)
          }}
          onDragLeave={() => setOver(false)}
          onDrop={(e) => {
            e.preventDefault()
            setOver(false)
            pick(e.dataTransfer.files[0])
          }}
        >
          <input type="file" accept=".zip,application/zip" className="hidden" onChange={(e) => pick(e.target.files?.[0])} />
          <span>{file ? file.name : 'Choose a zip file, or drop it here'}</span>
          <small>{file ? `${(file.size / 1024 / 1024).toFixed(1)} MB` : 'Up to 10 MB, without node_modules'}</small>
        </label>
        <label>
          Or paste a public GitHub link
          <input
            inputMode="url"
            autoComplete="off"
            spellCheck={false}
            placeholder="https://github.com/you/project"
            value={link}
            onChange={(e) => {
              setLink(e.target.value)
              setFile(undefined)
            }}
          />
        </label>
        <Problem text={problem} />
        <div className="actions">
          <button className="work" disabled={sending}>
            {sending ? 'Checking it' : 'Check and put online'}
          </button>
        </div>
        <fieldset className="samples" disabled={sending}>
          <legend>No app at hand? Use one of mine</legend>
          {samples.map(([name, title, text]) => (
            <button key={name} type="button" onClick={() => void send('sample', name)}>
              <b>{title}</b>
              <small>{text}</small>
            </button>
          ))}
        </fieldset>
      </form>
      <aside>
        <h2>What works</h2>
        <ul>
          <li>A folder with an index.html</li>
          <li>A website with a build script, such as Vite</li>
          <li>A Node.js app with a start script, such as Express or Next.js</li>
        </ul>
        <h2>What doesn’t</h2>
        <ul>
          <li>Asking for passwords or card numbers</li>
          <li>Calling other websites from the app’s server</li>
          <li>Keeping data: an app that nobody visits goes to sleep and starts fresh</li>
        </ul>
        <p className="quiet">Every upload is checked first. If something looks risky, you’ll see the file and the reason. A server app gets 256 MB of memory and should listen on the port in its PORT setting.</p>
      </aside>
    </div>
  )
}

const samples = [
  ['drawing', 'Drawing board', 'A website. It’s online in a second or two.'],
  ['guestbook', 'Guestbook', 'A Node.js server. You can watch it being built.'],
  ['login', 'Fake sign-in page', 'It asks for a password, so it gets refused.'],
] as const

const titles: Record<Upload['state'], string> = {
  queued: 'is waiting for its turn',
  building: 'is being built',
  starting: 'is starting',
  live: 'is online',
  asleep: 'is online',
  refused: 'can’t go online',
  failed: 'didn’t work',
  expired: 'has ended',
  removed: 'was removed',
}

function Yours({ app: a, refresh, another, open }: { app: Upload; refresh: () => Promise<void>; another: () => void; open: boolean }) {
  const [problem, setProblem] = useState('')
  const [copied, setCopied] = useState(false)
  const online = a.state === 'live' || a.state === 'asleep'
  const remove = () =>
    server.call(`/try/${a.id}`, 'DELETE').then(refresh, (e: Error) => setProblem(e.message))
  return (
    <div className="yours">
      <div className={online ? 'sign big' : 'sign off'} role="status">
        <h1>
          {a.name} {titles[a.state]}
        </h1>
        {online && (
          <>
            <a className="site" href={a.url} target="_blank" rel="noreferrer">
              {a.url.replace(/^https?:\/\//, '')}
            </a>
            <p className="seen">
              <b>Here until {clock(a.sureTo)}</b>
              <small>After that it stays while there’s room, until {clock(a.endsAt)} tomorrow at the latest.</small>
            </p>
          </>
        )}
        {a.state === 'queued' && <p className="seen">{a.ahead === 0 ? 'It’s next.' : a.ahead === 1 ? 'One app is before it.' : `${a.ahead} apps are before it.`}</p>}
        {!online && !working(a) && a.state !== 'refused' && <p className="seen">{a.reason}</p>}
      </div>
      {a.findings.length > 0 && (
        <ul className="findings">
          {a.findings.map((f, i) => (
            <li key={i}>
              <Mark state="failed" />
              <div>
                <h2>{f.title}</h2>
                <code>
                  {f.file}
                  {f.line > 0 && `, line ${f.line}`}
                </code>
                <p>{f.why}</p>
              </div>
            </li>
          ))}
        </ul>
      )}
      <Problem text={problem} />
      <div className="actions">
        {online && (
          <a className="button" href={a.url} target="_blank" rel="noreferrer">
            Open it
          </a>
        )}
        {online && (
          <button
            className="quiet-button"
            onClick={() =>
              navigator.clipboard.writeText(a.url).then(() => {
                setCopied(true)
                setTimeout(() => setCopied(false), 1500)
              })
            }
          >
            {copied ? 'Copied' : 'Copy the link'}
          </button>
        )}
        {online || working(a) ? (
          <button className="danger" onClick={remove}>
            {online ? 'Remove it' : 'Cancel'}
          </button>
        ) : (
          open && <button onClick={another}>Upload again</button>
        )}
      </div>
      {a.state !== 'refused' && a.state !== 'queued' && <Lines key={a.id} id={a.id} working={working(a)} />}
    </div>
  )
}

function Lines({ id, working }: { id: string; working: boolean }) {
  const [lines, setLines] = useState<string[]>([])
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    setLines([])
    return stream(`/api/try/${id}/logs`, (more) => setLines((l) => [...l, ...more]))
  }, [id])
  useEffect(() => {
    if (box.current) box.current.scrollTop = box.current.scrollHeight
  }, [lines])
  if (!lines.length) return null
  return (
    <div className="log">
      <div className="lines" ref={box} tabIndex={0} role="region" aria-label="Log">
        <div className="raw">
          {lines.map((text, i) => (
            <p key={i} data-line={i + 1}>
              {text}
            </p>
          ))}
        </div>
        {working && <i className="cursor" aria-hidden="true" />}
      </div>
    </div>
  )
}
