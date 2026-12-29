import '@fontsource-variable/inter'
import '@fontsource-variable/space-grotesk'
import { StrictMode, useEffect, useState, type FormEvent } from 'react'
import { createRoot } from 'react-dom/client'
import { call } from './api'
import { ProjectList } from './ProjectList'
import { ProjectPage } from './ProjectPage'
import './style.css'

function App() {
  const [signedOut, setSignedOut] = useState(false)
  const [path, setPath] = useState(location.pathname)
  useEffect(() => {
    const back = () => setPath(location.pathname)
    addEventListener('popstate', back)
    return () => removeEventListener('popstate', back)
  }, [])
  const go = (to: string) => {
    history.pushState(null, '', to)
    setPath(to)
  }
  if (signedOut) return <SignIn done={() => setSignedOut(false)} />
  const name = path.match(/^\/projects\/([\w-]+)$/)?.[1]
  const signOut = () => setSignedOut(true)
  return (
    <>
      <header>
        <a
          href="/"
          onClick={(e) => {
            e.preventDefault()
            go('/')
          }}
        >
          Projects
        </a>
        <button className="plain" onClick={() => call('/logout', 'POST').then(signOut, signOut)}>
          Sign out
        </button>
      </header>
      <main>
        {name ? <ProjectPage key={name} name={name} go={go} signOut={signOut} /> : <ProjectList go={go} signOut={signOut} />}
      </main>
    </>
  )
}

function SignIn({ done }: { done: () => void }) {
  const [password, setPassword] = useState('')
  const [problem, setProblem] = useState('')
  const submit = (e: FormEvent) => {
    e.preventDefault()
    call('/login', 'POST', { password }).then(done, (e: Error) => setProblem(e.message))
  }
  return (
    <main className="signin">
      <h1>Sign in</h1>
      <form onSubmit={submit}>
        <label htmlFor="password">Password</label>
        <input id="password" type="password" autoComplete="current-password" autoFocus value={password} onChange={(e) => setPassword(e.target.value)} />
        {problem && <p className="problem" role="alert">{problem}</p>}
        <button>Sign in</button>
      </form>
    </main>
  )
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
  </StrictMode>,
)
