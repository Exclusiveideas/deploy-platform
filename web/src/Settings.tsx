import { useRef, useState, type FormEvent, type ReactNode } from 'react'
import { useApi, type Project } from './api'
import { useNav } from './nav'
import { Problem } from './parts'

type Props = { project: Project; names: string[]; previewNames: string[]; saved: () => Promise<void> }

export function Settings({ project, names, previewNames, saved }: Props) {
  return (
    <div className="settings">
      <Variables title="Settings and passwords" path={`/projects/${project.name}/env`} names={names} saved={saved}>
        Your app reads these as environment variables. Nobody can read a value here after you save it.
      </Variables>
      <Variables title="Settings for previews" path={`/projects/${project.name}/preview-env`} names={previewNames} saved={saved}>
        Previews never get the settings above, so code you’re still checking can’t touch real data. Give them their own here, such as a test database.
      </Variables>
      <Pushes project={project} />
      <section>
        <div>
          <h2>How it runs</h2>
          <p className="quiet">These are fixed when you add the project.</p>
        </div>
        <dl>
          <dt>Branch</dt>
          <dd>{project.branch}</dd>
          <dt>Port the app listens on</dt>
          <dd>{project.port}</dd>
          <dt>Page checked before going live</dt>
          <dd>{project.healthPath}</dd>
          <dt>Folder that keeps its files</dt>
          <dd>/storage</dd>
        </dl>
      </section>
      <Delete project={project} />
    </div>
  )
}

type VariablesProps = { title: string; path: string; names: string[]; saved: () => Promise<void>; children: ReactNode }

function Variables({ title, path, names, saved, children }: VariablesProps) {
  const box = useRef<HTMLInputElement>(null)
  const { call } = useApi()
  const [key, setKey] = useState('')
  const [value, setValue] = useState('')
  const [note, setNote] = useState('')
  const [problem, setProblem] = useState('')
  const save = async (k: string, v: string) => {
    setProblem('')
    setNote('')
    try {
      await call(path, 'PUT', { [k]: v })
      if (v) {
        setKey('')
        setValue('')
      }
      setNote(`${v ? 'Saved' : 'Removed'} ${k}. It takes effect with the next version.`)
      await saved()
    } catch (e) {
      setProblem((e as Error).message)
    }
  }
  return (
    <section>
      <div>
        <h2>{title}</h2>
        <p className="quiet">{children}</p>
      </div>
      <div>
        {names.length > 0 && (
          <ul className="names">
            {names.map((n) => (
              <li key={n}>
                <code>{n}</code>
                <button className="quiet-button" aria-label={`Change ${n}`} onClick={() => (setKey(n), box.current?.focus())}>
                  Change
                </button>
                <button className="quiet-button" aria-label={`Remove ${n}`} onClick={() => save(n, '')}>
                  Remove
                </button>
              </li>
            ))}
          </ul>
        )}
        <form
          className="pair"
          onSubmit={(e: FormEvent) => {
            e.preventDefault()
            void save(key.trim(), value)
          }}
        >
          <label>
            Name
            <input required autoComplete="off" spellCheck={false} placeholder="API_KEY" value={key} onChange={(e) => setKey(e.target.value)} />
          </label>
          <label>
            Value
            <input ref={box} required type="password" autoComplete="new-password" value={value} onChange={(e) => setValue(e.target.value)} />
          </label>
          <button>Save</button>
        </form>
        <Problem text={problem} />
        <p role="status" className="quiet">
          {note}
        </p>
      </div>
    </section>
  )
}

function Pushes({ project }: { project: Project }) {
  const { demo } = useApi()
  const hook = `${demo ? 'https://deploy.example.com' : location.origin}/hooks/github`
  const [copied, setCopied] = useState(false)
  return (
    <section>
      <div>
        <h2>Go live on every push</h2>
        <p className="quiet">Add a webhook once, and GitHub tells the platform about each push to {project.branch}, and about pull requests that need a preview.</p>
      </div>
      <dl>
        <dt>Where</dt>
        <dd>{demo ? 'The repository’s Settings, then Webhooks' : <a href={`${project.repo}/settings/hooks/new`}>Add a webhook on GitHub</a>}</dd>
        <dt>Payload URL</dt>
        <dd>
          <code>{hook}</code>
          <button
            className="quiet-button"
            onClick={() =>
              navigator.clipboard.writeText(hook).then(() => {
                setCopied(true)
                setTimeout(() => setCopied(false), 1500)
              })
            }
          >
            {copied ? 'Copied' : 'Copy'}
          </button>
        </dd>
        <dt>Content type</dt>
        <dd>
          <code>application/json</code>
        </dd>
        <dt>Secret</dt>
        <dd>
          <span>
            <code>WEBHOOK_SECRET</code> from <code>deploy/.env</code> on the server
          </span>
        </dd>
        <dt>Events</dt>
        <dd>Choose “Let me select individual events”, then Pushes and Pull requests</dd>
      </dl>
    </section>
  )
}

function Delete({ project }: { project: Project }) {
  const { call, base } = useApi()
  const { go } = useNav()
  const dialog = useRef<HTMLDialogElement>(null)
  const [typed, setTyped] = useState('')
  const [problem, setProblem] = useState('')
  const [doing, setDoing] = useState(false)
  const remove = async (e: FormEvent) => {
    e.preventDefault()
    setDoing(true)
    try {
      await call(`/projects/${project.name}`, 'DELETE')
      go(base || '/')
    } catch (e) {
      setProblem((e as Error).message)
      setDoing(false)
    }
  }
  return (
    <section>
      <div>
        <h2>Delete this project</h2>
        <p className="quiet">Its address stops working, and its stored files, versions, logs and settings are gone for good. The code on GitHub stays.</p>
      </div>
      <div>
        <button className="danger" onClick={() => dialog.current?.showModal()}>
          Delete {project.name}
        </button>
      </div>
      <dialog ref={dialog} aria-labelledby="sure" onClose={() => (setTyped(''), setProblem(''))}>
        <form onSubmit={remove}>
          <h2 id="sure">Take {project.domain} offline?</h2>
          <p>You can’t undo this.</p>
          <label>
            <span>
              Type <b>{project.name}</b> to confirm
            </span>
            <input autoFocus autoComplete="off" spellCheck={false} value={typed} onChange={(e) => setTyped(e.target.value)} />
          </label>
          <Problem text={problem} />
          <div className="actions">
            <button className="danger full" disabled={typed !== project.name || doing}>
              {doing ? 'Deleting' : 'Delete it'}
            </button>
            <button type="button" className="quiet-button" onClick={() => dialog.current?.close()}>
              Keep it
            </button>
          </div>
        </form>
      </dialog>
    </section>
  )
}
