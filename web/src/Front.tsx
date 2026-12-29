import { useEffect, useRef, useState } from 'react'
import dark from './dashboard-dark.webp'
import light from './dashboard-light.webp'
import { Mark } from './parts'
import { Link, useTitle } from './nav'
import { Traffic, type Action, type Lane, type View } from './traffic'

const code = 'https://github.com/Exclusiveideas/deploy-platform'

// The page everyone else sees. The dashboard needs a password, so this shows
// what the platform does.
export function Front({ open }: { open: boolean }) {
  useTitle('My own small Vercel, by Muftau Jimoh')
  return (
    <main className="front">
      <Hero open={open} />
      {open && <Uploads />}
      <section className="band">
        <h2>What visitors notice when something goes wrong</h2>
        <table className="wrong">
          <thead>
            <tr>
              <th>What happens</th>
              <th>What visitors see</th>
              <th>What the platform does</th>
            </tr>
          </thead>
          <tbody>
            {wrong.map(([what, see, does, file]) => (
              <tr key={what}>
                <th scope="row">{what}</th>
                <td>
                  <b className={see === 'Nothing' ? 'fine' : ''}>{see}</b>
                </td>
                <td>
                  {does} <a href={`${code}/blob/main/${file}`} aria-label={`Read the code: ${what}`}>Read the code</a>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
      <section className="band concrete">
        <div className="try">
          <div>
            <h2>Try the dashboard</h2>
            <p>
              My real one is behind a password, because it can start anything on my server. This copy runs in your browser, with logs recorded from real builds. Push a good change, a typo or
              a crash, then go back.
            </p>
            <Link className="button" to="/demo">
              Open the demo dashboard
            </Link>
          </div>
          <Link className="picture" to="/demo" aria-label="Open the demo dashboard">
            <picture>
              <source srcSet={dark} media="(prefers-color-scheme: dark)" />
              <img src={light} width="1400" height="900" alt="The dashboard: a green sign for the live version, the history of versions, and a build log with the error on top" />
            </picture>
          </Link>
        </div>
      </section>
      <section className="band">
        <h2>Two routes through one Go program</h2>
        <div className="routes">
          <Route title="A push" stops={push} />
          <Route title="A visit" stops={visit} />
        </div>
        <p className="made">
          It’s written in Go, with SQLite to remember every version and Docker to build and run them. The dashboard is TypeScript and React. Each pull request gets its own address before it goes live. The tests build real projects, and keep visiting an
          app while it’s replaced. <a href={code}>All of it is on GitHub</a>.
        </p>
      </section>
      <footer>
        <p>Built by Muftau Jimoh</p>
        <nav aria-label="More">
          <a href="https://muftau.dev">My other work</a>
          <a href={code}>Code</a>
        </nav>
      </footer>
    </main>
  )
}

function Uploads() {
  return (
    <section className="band concrete">
      <div className="guest">
        <div>
          <h2>Put your own app on my server</h2>
          <p>Upload one, or use a sample. You get a link that works for an hour to a day, and you don’t need an account.</p>
          <Link className="button" to="/try">
            Try it
          </Link>
        </div>
        <dl>
          {rules.map(([what, how]) => (
            <div key={what}>
              <dt>{what}</dt>
              <dd>{how}</dd>
            </div>
          ))}
        </dl>
      </div>
    </section>
  )
}

const rules = [
  ['Every file is read first', 'If something looks risky, you see the file, the line and the reason.'],
  ['It runs in a locked box', 'It can’t reach the internet, my other projects or the server’s files.'],
  ['It can only use a small share', '256 MB of memory and half a processor core. My own projects go first.'],
] as const

const wrong = [
  ['The build fails', 'Nothing', 'Keeps the old version running, and shows the line that broke the build.', 'internal/deploy/deploy.go'],
  ['The new version never answers', 'Nothing', 'Waits up to a minute, then removes it. It was never open to visitors.', 'internal/deploy/deploy.go'],
  ['It crashes after going live', 'An error page for a few seconds', 'Checks every two seconds. After three misses in a row, it goes back to the last good version.', 'internal/deploy/recover.go'],
  ['I push twice in a row', 'Nothing', 'Skips the older push if it’s still waiting, and builds the newest.', 'internal/deploy/deploy.go'],
  ['The server restarts', 'No answer until it’s back', 'Starts every live app again, and picks up any build that was cut short.', 'internal/deploy/recover.go'],
] as const

const push = [
  ['GitHub', 'Says there’s new code, and signs the message'],
  ['Queue', 'Saves the job in SQLite, so a restart can’t lose it'],
  ['Build', 'One at a time, with a limit on memory'],
  ['Check', 'Starts it beside the old one and waits for an answer'],
  ['Switch', 'Moves every new visit over in one step'],
] as const
const visit = [
  ['Visitor', 'Opens a project’s address'],
  ['Caddy', 'Handles HTTPS, with a certificate for each project'],
  ['Front door', 'Looks up which version is live'],
  ['App', 'Answers from its own container'],
] as const

function Route({ title, stops }: { title: string; stops: readonly (readonly [string, string])[] }) {
  return (
    <section>
      <h3>{title}</h3>
      <ol>
        {stops.map(([name, text]) => (
          <li key={name}>
            <b>{name}</b>
            <span>{text}</span>
          </li>
        ))}
      </ol>
    </section>
  )
}

const actions: [Action, string][] = [
  ['ship', 'Ship a new version'],
  ['broken', 'Ship a broken one'],
  ['crash', 'Crash the live one'],
  ['back', 'Go back'],
]

function Hero({ open }: { open: boolean }) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const traffic = useRef<Traffic>(null)
  const [view, setView] = useState<View>()
  const first = useRef(0)
  const [still] = useState(() => matchMedia('(prefers-reduced-motion: reduce)').matches)

  useEffect(() => {
    const t = new Traffic(canvas.current!, setView, still)
    traffic.current = t
    const resized = new ResizeObserver(() => t.resize())
    resized.observe(canvas.current!)
    // Stand still while nobody can see it.
    const seen = new IntersectionObserver(([e]) => (e?.isIntersecting ? t.start() : t.stop()))
    seen.observe(canvas.current!)
    // Show one switch without being asked, so the idea is clear straight away.
    first.current = window.setTimeout(() => void t.run('ship'), 1400)
    return () => {
      clearTimeout(first.current)
      resized.disconnect()
      seen.disconnect()
      t.stop()
    }
  }, [still])
  const press = (action: Action) => {
    clearTimeout(first.current)
    void traffic.current?.run(action)
  }

  return (
    <section className="hero">
      <div className="words">
        <h1>Change the road without stopping the traffic</h1>
        <div>
          <p>This is my own small Vercel. I push code, and it builds the new version beside the one visitors are using. It checks that it answers, then moves everyone over.</p>
          {open && (
            <Link className="button" to="/try">
              Put your own app online
            </Link>
          )}
        </div>
      </div>
      <div className="scene">
        <canvas ref={canvas} aria-hidden="true" />
        {view?.lanes.map((lane, i) => <LaneSign key={i} lane={lane} live={view.live === i} />)}
      </div>
      <div className="controls">
        <p role="status">{view?.text ?? 'Visitors are on version 4.'}</p>
        <div className="buttons">
          {actions.map(([action, text]) => (
            <button
              key={action}
              className={action === 'ship' ? 'work' : ''}
              aria-pressed={view?.next === action}
              disabled={(action === 'back' || action === 'crash') && view?.kept === false}
              onClick={() => press(action)}
            >
              {view?.next === action ? 'Up next' : text}
            </button>
          ))}
        </div>
        {/* Without movement, nobody arrives to be counted. */}
        <dl hidden={still}>
          <div>
            <dd>{view?.answered ?? 0}</dd>
            <dt>visits answered</dt>
          </div>
          <div className={view?.errors ? 'bad' : ''}>
            <dd>{view?.errors ?? 0}</dd>
            <dt>saw an error</dt>
          </div>
        </dl>
        <small>A drawing in your browser that follows the platform’s rules. Real builds take longer.</small>
      </div>
    </section>
  )
}

const says: Record<Lane['state'], string> = {
  empty: '',
  building: 'Being built',
  checking: 'Being checked',
  open: 'Open',
  closed: 'Kept',
  broken: 'Didn’t work',
  crashed: 'Crashed',
}

function LaneSign({ lane, live }: { lane: Lane; live: boolean }) {
  if (lane.state === 'empty') return null
  const text = lane.state === 'open' ? (live ? 'Open to visitors' : 'Finishing') : says[lane.state]
  return (
    <p className={'lane-sign ' + lane.state}>
      <Mark state={lane.state === 'open' ? (live ? 'live' : 'old') : lane.state === 'closed' ? 'old' : lane.state === 'building' || lane.state === 'checking' ? 'building' : 'failed'} />
      <b>Version {lane.version}</b> {text}
    </p>
  )
}
