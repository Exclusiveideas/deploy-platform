import { useState, type FormEvent } from 'react'
import { ago, busy, plain, useApi, type Row } from './api'
import { Link, useNav, useTitle } from './nav'
import { inProgress, message, Problem, Road, SignText, Site, Status } from './parts'
import { useLoad } from './useLoad'

type Data = { projects: Row[]; appsDomain: string }

export function Projects({ signOut }: { signOut: () => void }) {
  const { call } = useApi()
  const { data, problem } = useLoad(() => call<Data>('/projects'), signOut, (d) => (d?.projects.some((p) => busy(p.versions[0])) ? 1000 : 3000))
  const [adding, setAdding] = useState(false)
  useTitle('Projects')
  if (!data) return <p className="loading">{problem || 'Loading your projects'}</p>
  if (adding || !data.projects.length) return <AddProject appsDomain={data.appsDomain} cancel={data.projects.length ? () => setAdding(false) : undefined} />
  return (
    <>
      <div className="title">
        <h1>Projects</h1>
        <button onClick={() => setAdding(true)}>Add a project</button>
      </div>
      <Problem text={problem} />
      <ul className="projects">
        {data.projects.map((p) => (
          <ProjectRow key={p.name} project={p} />
        ))}
      </ul>
    </>
  )
}

function ProjectRow({ project: p }: { project: Row }) {
  const live = p.versions.find((v) => v.id === p.live)
  const working = inProgress(p.versions)
  const latest = working ?? p.versions[0]
  return (
    <li>
      <div className={live ? 'sign' : 'sign off'}>
        <h2>
          <Link to={`/projects/${p.name}`}>{p.name}</Link>
        </h2>
        <Site domain={p.domain} />
        <SignText live={live} />
      </div>
      <div className="recent">
        <Road versions={p.versions} most={6} />
        {latest && latest.id !== p.live ? (
          <p>
            <Status state={latest.state} />
            <span>
              Version {latest.number}: {message(latest)}
              <small>{latest.reason && !working ? plain(latest.reason) : ago(latest.createdAt)}</small>
            </span>
          </p>
        ) : (
          <p className="quiet">The newest version is the one that’s live.</p>
        )}
      </div>
    </li>
  )
}

function AddProject({ appsDomain, cancel }: { appsDomain: string; cancel?: () => void }) {
  const { call, base } = useApi()
  const { go } = useNav()
  const [form, setForm] = useState({ repo: '', name: '', branch: 'main', domain: '', port: '3000', healthPath: '/' })
  const [problem, setProblem] = useState('')
  const [sending, setSending] = useState(false)
  const set = (key: keyof typeof form) => (e: { target: { value: string } }) => setForm({ ...form, [key]: e.target.value })
  // Suggest a name from the end of the repository's address.
  const suggested = (form.repo.trim().replace(/(\.git)?\/*$/, '').split('/')[4] ?? '').toLowerCase().replace(/[^a-z0-9-]/g, '-')
  const name = form.name || suggested
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setSending(true)
    setProblem('')
    try {
      await call('/projects', 'POST', { ...form, repo: form.repo.trim(), name, port: Number(form.port) })
      go(`${base}/projects/${name}`)
    } catch (e) {
      setProblem((e as Error).message)
      setSending(false)
    }
  }
  return (
    <div className="add">
      <form onSubmit={submit}>
        <h1>{cancel ? 'Add a project' : 'Add your first project'}</h1>
        <label>
          GitHub repository
          <input required autoFocus inputMode="url" autoComplete="off" spellCheck={false} placeholder="https://github.com/you/project" value={form.repo} onChange={set('repo')} />
        </label>
        <label>
          Name
          <input required autoComplete="off" spellCheck={false} value={name} onChange={set('name')} />
        </label>
        <details>
          <summary>Branch, address and port</summary>
          <label>
            Branch
            <input autoComplete="off" spellCheck={false} value={form.branch} onChange={set('branch')} />
          </label>
          <label>
            Web address
            <input autoComplete="off" spellCheck={false} placeholder={`${name || 'name'}.${appsDomain}`} value={form.domain} onChange={set('domain')} />
          </label>
          <label>
            Port the app listens on
            <input inputMode="numeric" value={form.port} onChange={set('port')} />
          </label>
          <label>
            Page to check before going live
            <input spellCheck={false} value={form.healthPath} onChange={set('healthPath')} />
          </label>
        </details>
        <Problem text={problem} />
        <div className="actions">
          <button className="work" disabled={sending}>
            {sending ? 'Adding it' : 'Build and put online'}
          </button>
          {cancel && (
            <button type="button" className="quiet-button" onClick={cancel}>
              Cancel
            </button>
          )}
        </div>
      </form>
      <aside>
        {/* The sign fills in while you type, so you see the address you'll get. */}
        <div className="sign off">
          <h2>{name || 'Your project'}</h2>
          <span className="site">{form.domain || `${name || 'name'}.${appsDomain}`}</span>
          <p className="seen">Turns green when it’s live</p>
        </div>
        <h2>What it can build</h2>
        <ul>
          <li>Anything with a Dockerfile</li>
          <li>A Node.js app with a start script</li>
          <li>A website with a build script</li>
          <li>A folder with an index.html</li>
        </ul>
        <p className="quiet">The app should listen on the port in its PORT setting. Files it saves in /storage are still there in the next version.</p>
      </aside>
    </div>
  )
}
