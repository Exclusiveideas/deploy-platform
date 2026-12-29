import { useState, type FormEvent } from 'react'
import { ago, call, label, type Project } from './api'
import { useLoad } from './useLoad'

type Props = { go: (to: string) => void; signOut: () => void }

export function ProjectList({ go, signOut }: Props) {
  const { data, problem } = useLoad(() => call<{ projects: Project[]; appsDomain: string }>('/projects'), signOut)
  const [adding, setAdding] = useState(false)
  if (!data) return <p>{problem || 'Loading'}</p>
  const showForm = adding || data.projects.length === 0
  return (
    <>
      <div className="title">
        <h1>{data.projects.length ? 'Your projects' : 'Add your first project'}</h1>
        {!showForm && <button onClick={() => setAdding(true)}>Add a project</button>}
      </div>
      {problem && <p className="problem" role="alert">{problem}</p>}
      {showForm && <AddProject appsDomain={data.appsDomain} go={go} />}
      <ul className="projects">
        {data.projects.map((p) => (
          <li key={p.name}>
            <a
              href={`/projects/${p.name}`}
              onClick={(e) => {
                e.preventDefault()
                go(`/projects/${p.name}`)
              }}
            >
              {p.name}
            </a>
            <span className="quiet">{p.domain}</span>
            {p.latest && (
              <span>
                <b className={'state ' + p.latest.state}>{label[p.latest.state]}</b> <span className="quiet">{ago(p.latest.createdAt)}</span>
              </span>
            )}
          </li>
        ))}
      </ul>
    </>
  )
}

function AddProject({ appsDomain, go }: { appsDomain: string; go: (to: string) => void }) {
  const [form, setForm] = useState({ repo: '', name: '', branch: 'main', domain: '', port: '3000', healthPath: '/' })
  const [problem, setProblem] = useState('')
  const [sending, setSending] = useState(false)
  const set = (key: keyof typeof form) => (e: { target: { value: string } }) => setForm({ ...form, [key]: e.target.value })
  // Suggest a name from the end of the repository's address.
  const suggested = (form.repo.replace(/(\.git)?\/*$/, '').split('/')[4] ?? '').toLowerCase().replace(/[^a-z0-9-]/g, '-')
  const name = form.name || suggested
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setSending(true)
    try {
      await call('/projects', 'POST', { ...form, name, port: Number(form.port) })
      go(`/projects/${name}`)
    } catch (e) {
      setProblem((e as Error).message)
      setSending(false)
    }
  }
  return (
    <form className="panel" onSubmit={submit}>
      <label>
        GitHub repository
        <input required placeholder="https://github.com/you/project" value={form.repo} onChange={set('repo')} />
      </label>
      <label>
        Name
        <input required value={name} onChange={set('name')} />
      </label>
      <details>
        <summary>More settings</summary>
        <label>
          Branch
          <input value={form.branch} onChange={set('branch')} />
        </label>
        <label>
          Web address
          <input placeholder={`${name || 'name'}.${appsDomain}`} value={form.domain} onChange={set('domain')} />
        </label>
        <label>
          Port the app listens on
          <input inputMode="numeric" value={form.port} onChange={set('port')} />
        </label>
        <label>
          Page to check before going live
          <input value={form.healthPath} onChange={set('healthPath')} />
        </label>
      </details>
      {problem && <p className="problem" role="alert">{problem}</p>}
      <button disabled={sending}>Put it online</button>
    </form>
  )
}
