import '@fontsource-variable/overpass'
import '@fontsource-variable/overpass-mono'
import { StrictMode, useEffect, useState, type FormEvent } from 'react'
import { createRoot } from 'react-dom/client'
import { ApiContext, server, SignedOut, useApi, type Api, type Change } from './api'
import { Front } from './Front'
import { Link, NavProvider, useNav, useTitle } from './nav'
import { Problem } from './parts'
import { ProjectPage } from './ProjectPage'
import { Projects } from './Projects'
import { Report } from './Report'
import { Try } from './Try'
import { Visitors } from './Visitors'
import './base.css'
import './dashboard.css'
import './front.css'
import './visitors.css'

// Only the server knows if you're signed in. This note in the browser saves
// other visitors from waiting for that answer before they see the front page.
const remember = (yes: boolean) => (yes ? localStorage.setItem('owner', 'yes') : localStorage.removeItem('owner'))

type Who = 'asking' | 'in' | 'out'

function App() {
  const { path, go } = useNav()
  const [who, setWho] = useState<Who>(() => (localStorage.getItem('owner') || path.startsWith('/projects/') || path === '/visitors' ? 'asking' : 'out'))
  const [demo, setDemo] = useState<Api>()
  const [open, setOpen] = useState(false)
  const inDemo = path === '/demo' || path.startsWith('/demo/')

  useEffect(() => {
    if (inDemo) void import('./demo').then((m) => setDemo(m.demo))
  }, [inDemo])
  useEffect(() => {
    if (who !== 'asking') return
    server.call('/projects').then(
      () => setWho('in'),
      // If the server is down, the dashboard says so better than a sign-in page.
      (e) => setWho(e instanceof SignedOut ? 'out' : 'in'),
    )
  }, [who])
  useEffect(() => {
    // Not every platform takes uploads, and mine can be switched off.
    server.call<{ open: boolean }>('/try').then(
      (t) => setOpen(t.open),
      () => {},
    )
  }, [path])
  const signOut = () => {
    remember(false)
    setWho('out')
  }

  if (inDemo) {
    if (!demo) return null
    return (
      <ApiContext value={demo}>
        <Dashboard path={path.slice(5)} signOut={() => {}} />
      </ApiContext>
    )
  }
  const reported = path.match(/^\/report\/(\w+)$/)?.[1]
  if (path === '/try' || reported)
    return (
      <>
        <PublicTop who={who} open={open} />
        {reported ? <Report id={reported} /> : <Try />}
      </>
    )
  if (who === 'asking') return null
  if (who === 'in' && path !== '/about') return <Dashboard path={path} signOut={signOut} />
  if (path === '/signin' || path.startsWith('/projects/') || path === '/visitors')
    return (
      <SignIn
        done={() => {
          remember(true)
          setWho('in')
          if (path === '/signin') go('/')
        }}
      />
    )
  return (
    <>
      <PublicTop who={who} open={open} />
      {path === '/' || path === '/about' ? <Front open={open} /> : <Lost />}
    </>
  )
}

function Lost() {
  useTitle('Page not found')
  return (
    <main className="dashboard loading">
      <h1>There’s no page here</h1>
      <Link to="">Go to the front page</Link>
    </main>
  )
}

function PublicTop({ who, open }: { who: Who; open: boolean }) {
  return (
    <header className="top on-green">
      <Link className="name" to="">
        <Logo />
        Deploy
      </Link>
      <nav aria-label="Main">
        {open && <Link to="/try">Upload an app</Link>}
        <Link to="/demo">Demo</Link>
        <a href="https://github.com/Exclusiveideas/deploy-platform">Code</a>
        {who === 'in' ? <Link to="">Dashboard</Link> : <Link to="/signin">Sign in</Link>}
      </nav>
    </header>
  )
}

function Logo() {
  return (
    <svg className="logo" viewBox="0 0 32 32" aria-hidden="true">
      <rect x="1" y="1" width="30" height="30" rx="6" />
      <path d="M10 27V5M10 21c0-6 12-4 12-12M17.5 12L22 7l4.5 5" />
    </svg>
  )
}

function Dashboard({ path, signOut }: { path: string; signOut: () => void }) {
  const { demo, call } = useApi()
  const [, name, tab = 'versions', version] = path.match(/^\/projects\/([\w-]+)(?:\/(versions|output|previews|settings)(?:\/(\d+))?)?\/?$/) ?? []
  return (
    <>
      <header className="top">
        <div className="crumbs">
          <Link className="name" to="">
            <Logo />
            Projects
          </Link>
          {name && <span aria-current="page">{name}</span>}
        </div>
        <nav aria-label="Main">
          {demo ? (
            <a href="/">Leave the demo</a>
          ) : (
            <>
              <Link to="/visitors">Visitors</Link>
              <Link to="/about">About</Link>
              <button className="quiet-button" onClick={() => call('/logout', 'POST').then(signOut, signOut)}>
                Sign out
              </button>
            </>
          )}
        </nav>
      </header>
      {demo && <DemoBar push={demo.push} />}
      <main className="dashboard">
        {path === '/visitors' && !demo ? <Visitors signOut={signOut} /> : name ? <ProjectPage key={name} name={name} tab={tab} version={version ? Number(version) : undefined} signOut={signOut} /> : <Projects signOut={signOut} />}
      </main>
    </>
  )
}

const changes: [Change, string][] = [
  ['good', 'Push a good change'],
  ['typo', 'Push a typo'],
  ['crash', 'Push one that crashes'],
]

function DemoBar({ push }: { push: (project: string, change: Change) => void }) {
  const { go } = useNav()
  return (
    <aside className="demo" aria-label="Demo">
      <p>
        <b>This is a demo.</b> The projects are samples, the logs come from real builds, and nothing you do reaches a server.
      </p>
      <div>
        {changes.map(([change, text]) => (
          <button
            key={change}
            onClick={() => {
              push('hello', change)
              go('/demo/projects/hello')
              scrollTo(0, 0)
            }}
          >
            {text}
          </button>
        ))}
      </div>
    </aside>
  )
}

function SignIn({ done }: { done: () => void }) {
  const [password, setPassword] = useState('')
  const [problem, setProblem] = useState('')
  const [sending, setSending] = useState(false)
  useTitle('Sign in')
  const submit = (e: FormEvent) => {
    e.preventDefault()
    setSending(true)
    server.call('/login', 'POST', { password }).then(done, (e: Error) => {
      setProblem(e.message)
      setSending(false)
    })
  }
  return (
    <main className="signin">
      <form onSubmit={submit}>
        <Logo />
        <h1>Sign in</h1>
        <label>
          Password
          <input type="password" name="password" autoComplete="current-password" required autoFocus value={password} onChange={(e) => setPassword(e.target.value)} />
        </label>
        <Problem text={problem} />
        <button disabled={sending}>Sign in</button>
        <p>
          Not Muftau? <Link to="/demo">Try the demo dashboard</Link> or <a href="/">see how it works</a>.
        </p>
      </form>
    </main>
  )
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <NavProvider>
      <App />
    </NavProvider>
  </StrictMode>,
)
