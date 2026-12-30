import { useEffect, useRef, useState, type FormEvent } from 'react'
import { clock, server, stream, type Upload } from './api'
import { Link, useNav, useTitle } from './nav'
import { Mark, Problem } from './parts'
import { useLoad } from './useLoad'

type Status = { open: boolean; app: Upload | null }

const working = (a?: Upload | null) => !!a && ['queued', 'building', 'starting'].includes(a.state)

const online = (a: Upload) => a.state === 'live' || a.state === 'asleep'

// Anyone can put their own app online here, for a while.
export function Try() {
  useTitle('Put your own app online')
  const { data, problem, refresh } = useLoad(() => server.call<Status>('/try'), () => {}, (d) => (working(d?.app) ? 1000 : 10000))
  const [again, setAgain] = useState('') // the finished upload they've moved on from
  const { clicks } = useNav()
  const answered = useRef(0) // the last click on a link to this page that we dealt with
  const [told, setTold] = useState('') // the app we're telling them to remove first
  useEffect(() => {
    if (!data || answered.current === clicks) return
    answered.current = clicks
    if (!data.app) return
    if (working(data.app) || online(data.app)) setTold(data.app.id)
    else setAgain(data.app.id)
  }, [clicks, data])
  useEffect(() => {
    if (!told) return
    const timer = setTimeout(() => setTold(''), 7000)
    return () => clearTimeout(timer)
  }, [told, clicks])
  if (!data) return <main className="dashboard"><p className="loading">{problem || 'Loading'}</p></main>
  const app = data.app && data.app.id !== again ? data.app : null
  return (
    <main className="dashboard">
      <Problem text={problem} />
      {app ? <Yours app={app} refresh={refresh} another={() => setAgain(app.id)} open={data.open} /> : <Choose open={data.open} done={refresh} />}
      <div className="toast" role="status">
        {app?.id === told && (working(app) || online(app)) && (
          <p key={clicks}>
            One app per person. {online(app) ? 'Remove' : 'Cancel'} {app.name} first, then you can upload another.
          </p>
        )}
      </div>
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
          <small>Up to 10 MB of code, not counting its history</small>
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
        <p className="quiet">Every upload is checked first. If something looks risky, you’ll see the file and the reason. A server app should listen on the port in its PORT setting.</p>
        <p>
          <a href="#limits">See every limit, and why it’s there</a>
        </p>
      </aside>
      <section className="limits" id="limits" aria-labelledby="limits-title">
        <h2 id="limits-title">The limits, and why they’re there</h2>
        <p>This is one small server with 4 GB of memory, and it also runs my own projects. The limits leave room for everyone, and stop one app from slowing down or harming the rest.</p>
        <dl>
          {limits.map(([what, most, why]) => (
            <div key={what}>
              <dt>{what}</dt>
              <dd>
                <b>{most}</b>
              </dd>
              <dd>{why}</dd>
            </div>
          ))}
        </dl>
      </section>
    </div>
  )
}

// These numbers are set in internal/visitors, so change them there too.
const limits = [
  ['Upload', '10 MB, as a zip file or on GitHub', 'Source code is small. Larger uploads are usually packages or videos, and the build downloads the packages itself. The history of a GitHub project doesn’t count.'],
  ['Unpacked', '50 MB and 2,000 files', 'A tiny zip file can hold enough to fill a whole disk, so I count what really comes out.'],
  ['Finished app', '50 MB for a website, 400 MB for a Node.js app', 'Everyone’s apps share one disk. A Node.js app gets more because its packages stay with it.'],
  ['Building', '3 minutes and 1 GB of memory', 'The server builds one app at a time, so a build that hangs would keep everyone behind it waiting.'],
  ['Running', '256 MB of memory and half a processor core', 'A busy or broken app only slows itself down. A Node.js app has 30 seconds to start.'],
  ['Time online', '1 hour for sure, 24 hours at most', 'There are 20 places. After an hour, your app may have to make room for someone who’s waiting.'],
  ['Sleep', 'After 5 minutes without a visit', 'Only four Node.js apps run at once, and a sleeping one frees its memory. The next visit wakes it, but anything it kept in memory is gone.'],
  ['Apps', 'One for each person, three for each internet connection', 'So one person can’t take all the places. Remove your app and you can upload another.'],
  ['Visits', '40 at the same moment, and 2 GB sent in total', 'Enough to share with friends or in a job interview, but not to host films or files for a crowd.'],
  ['Internet', 'None, for the app’s own server', 'Otherwise an app could send spam or attack other websites from my address.'],
] as const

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
  const isOnline = online(a)
  const remove = () =>
    server.call(`/try/${a.id}`, 'DELETE').then(refresh, (e: Error) => setProblem(e.message))
  return (
    <div className="yours">
      <div className={isOnline ? 'sign big' : 'sign off'} role="status">
        <h1>
          {a.name} {titles[a.state]}
        </h1>
        {isOnline && (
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
        {!isOnline && !working(a) && a.state !== 'refused' && <p className="seen">{a.reason}</p>}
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
        {isOnline && (
          <a className="button" href={a.url} target="_blank" rel="noreferrer">
            Open it
          </a>
        )}
        {isOnline && (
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
        {isOnline || working(a) ? (
          <button className="danger" onClick={remove}>
            {isOnline ? 'Remove it' : 'Cancel'}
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
