import { useEffect, useRef, useState } from 'react'
import { ago, isGitHub, plain, span, useApi, type Details, type Project, type Version } from './api'
import { Log } from './Log'
import { Previews } from './Previews'
import { Link, useNav, useTitle } from './nav'
import { inProgress, message, Problem, Road, SignText, Site, Status } from './parts'
import { Settings } from './Settings'
import { useLoad } from './useLoad'

type Props = { name: string; tab: string; version?: number; signOut: () => void }

export function ProjectPage({ name, tab, version, signOut }: Props) {
  const { call, base, demo } = useApi()
  const { go } = useNav()
  const { data, problem, refresh } = useLoad(() => call<Details>(`/projects/${name}`), signOut, (d) => (d && inProgress(d.versions) ? 1000 : 3000))
  const [doing, setDoing] = useState('')
  const [failed, setFailed] = useState('')
  const working = data && inProgress(data.versions)
  useTitle(working ? `Building ${name}` : name)
  if (!data)
    return (
      <div className="loading">
        <p>{problem === 'Not found' ? `There’s no project called ${name}.` : problem || 'Loading the project'}</p>
        {problem && <Link to="">All projects</Link>}
      </div>
    )
  const { project, versions, settings, previewSettings, previews, parent } = data
  const live = versions.find((v) => v.id === project.live)
  const here = `${base}/projects/${name}`

  const act = async (what: string, work: () => Promise<unknown>) => {
    setDoing(what)
    setFailed('')
    try {
      await work()
      go(here)
      await refresh()
    } catch (e) {
      setFailed((e as Error).message)
    }
    setDoing('')
  }

  return (
    <>
      {parent && (
        <p className="preview-of">
          Preview of <Link to={`/projects/${parent}/previews`}>{parent}</Link>, from{' '}
          {demo || !isGitHub(project.repo) ? `pull request ${project.pull}` : <a href={`${project.repo}/pull/${project.pull}`}>pull request {project.pull}</a>}: {project.title}
        </p>
      )}
      <div className={live ? 'sign big' : 'sign big off'}>
        <div>
          <h1>{name}</h1>
          <Site domain={project.domain} />
        </div>
        <SignText live={live} />
      </div>
      {working && <Work version={working} live={live} />}
      <Road versions={versions} picked={tab === 'versions' ? (version ?? versions[0]?.number) && shown(versions, version)?.id : undefined} pick={(v) => go(`${here}/versions/${v.number}`)} />
      <div className="bar">
        <nav aria-label="Project">
          {[
            ['Versions', ''],
            ['App output', '/output'],
            ...(parent ? [] : [[previews.length ? `Previews ${previews.length}` : 'Previews', '/previews'], ['Settings', '/settings']]),
          ].map(([text, path]) => (
            <Link key={text} to={`/projects/${name}${path}`} aria-current={path === (tab === 'versions' ? '' : '/' + tab) ? 'page' : undefined}>
              {text}
            </Link>
          ))}
        </nav>
        <div className="source">
          <Source project={project} demo={!!demo} />
          <button className="work" disabled={!!doing} onClick={() => act('deploy', () => call(`/projects/${name}/deploy`, 'POST'))}>
            Deploy the newest code
          </button>
        </div>
      </div>
      <Problem text={failed || problem} />
      {tab === 'versions' && (
        <Versions
          project={project}
          versions={versions}
          version={shown(versions, version)}
          live={live}
          doing={doing}
          pick={(v) => go(`${here}/versions/${v.number}`)}
          goBack={(v) => act('back' + v.id, () => call(`/projects/${name}/rollback`, 'POST', { version: v.id }))}
        />
      )}
      {tab === 'output' && <Output name={name} live={live} />}
      {tab === 'previews' && !parent && <Previews project={project} previews={previews} />}
      {tab === 'settings' && !parent && <Settings project={project} names={settings} previewNames={previewSettings} saved={refresh} />}
    </>
  )
}

const shown = (versions: Version[], number?: number) => versions.find((v) => v.number === number) ?? versions[0]

function Source({ project, demo }: { project: Project; demo: boolean }) {
  const text = project.repo.replace('https://github.com/', '')
  return (
    <p>
      {demo || !isGitHub(project.repo) ? text : <a href={project.repo}>{text}</a>}
      <small>Branch {project.branch}</small>
    </p>
  )
}

// Work follows a version from a push until it's live.
function Work({ version: v, live }: { version: Version; live?: Version }) {
  const [, tick] = useState(0)
  useEffect(() => {
    const timer = setInterval(() => tick((n) => n + 1), 1000)
    return () => clearInterval(timer)
  }, [])
  const at = ['waiting', 'building', 'starting'].indexOf(v.state)
  return (
    <section className="works" aria-label="Work in progress">
      <div>
        <h2>
          Version {v.number}: {message(v)}
        </h2>
        <p>{live ? `Visitors stay on version ${live.number} until this one answers.` : 'It goes live when it answers.'}</p>
      </div>
      <ol>
        {['Wait', 'Build', 'Check', 'Open'].map((step, i) => (
          <li key={step} className={i < at ? 'done' : i === at ? 'now' : ''} aria-current={i === at ? 'step' : undefined}>
            {step}
          </li>
        ))}
      </ol>
      <time>{span(Date.now() / 1000 - v.createdAt)}</time>
    </section>
  )
}

type VersionsProps = {
  project: Project
  versions: Version[]
  version?: Version
  live?: Version
  doing: string
  pick: (v: Version) => void
  goBack: (v: Version) => void
}

function Versions({ project, versions, version, live, doing, pick, goBack }: VersionsProps) {
  const { demo } = useApi()
  const [all, setAll] = useState(false)
  const details = useRef<HTMLElement>(null)
  const show = all ? versions : versions.slice(0, 8)
  const choose = (v: Version) => {
    pick(v)
    // On a phone the log is under the list, so take people there.
    if (matchMedia('(max-width: 860px)').matches) details.current?.scrollIntoView({ block: 'start' })
  }
  if (!version) return <p className="quiet">No versions yet.</p>
  const commit = version.commit.slice(0, 7)
  return (
    <div className="columns">
      <section aria-label="Versions">
        <ol className="versions">
          {show.map((v) => (
            <li key={v.id}>
              <button aria-pressed={v.id === version.id} onClick={() => choose(v)}>
                <b>{v.number}</b>
                <span className="message">{message(v)}</span>
                <span className="meta">
                  <Status state={v.state} /> {ago(v.createdAt)}
                </span>
              </button>
            </li>
          ))}
        </ol>
        {versions.length > show.length && (
          <button className="quiet-button" onClick={() => setAll(true)}>
            Show {versions.length - show.length} older
          </button>
        )}
      </section>
      <section aria-label={`Version ${version.number}`} ref={details} className="version">
        <header>
          <div>
            <h2>
              Version {version.number}: {message(version)}
            </h2>
            <p className="meta">
              <Status state={version.state} />
              <span>{ago(version.createdAt)}</span>
              {version.liveAt > 0 && <span>Live after {span(version.liveAt - version.createdAt)}</span>}
              {commit && (demo || !isGitHub(project.repo) ? <code>{commit}</code> : <a href={`${project.repo}/commit/${version.commit}`}><code>{commit}</code></a>)}
            </p>
          </div>
          {version.canRollBack && (
            <button className={version.state === 'crashed' ? 'quiet-button' : ''} disabled={!!doing} onClick={() => goBack(version)}>
              {doing === 'back' + version.id ? `Going back to ${version.number}` : `Go back to version ${version.number}`}
            </button>
          )}
        </header>
        <Outcome version={version} live={live} />
        <Log key={version.id} version={version} />
      </section>
    </div>
  )
}

// Outcome says what a bad version meant for visitors. The log below says why.
function Outcome({ version: v, live }: { version: Version; live?: Version }) {
  if (!v.reason) return null
  if (v.state === 'skipped') return <p className="quiet">{plain(v.reason)}</p>
  const effect = v.state === 'failed' ? 'Visitors never saw this version.' : live && live.id !== v.id ? `Visitors are on version ${live.number} now.` : ''
  return (
    <p>
      {plain(v.reason)} {effect}
    </p>
  )
}

function Output({ name, live }: { name: string; live?: Version }) {
  const { call } = useApi()
  const [text, setText] = useState<string>()
  const [problem, setProblem] = useState('')
  const box = useRef<HTMLPreElement>(null)
  const liveID = live?.id
  useEffect(() => {
    if (!liveID) return
    const load = () =>
      document.hidden ||
      call<string>(`/projects/${name}/output`).then(
        (t) => {
          setText(t)
          setProblem('')
        },
        (e: Error) => setProblem(e.message),
      )
    void load()
    const timer = setInterval(load, 3000)
    return () => clearInterval(timer)
  }, [call, name, liveID])
  const follow = useRef(true)
  useEffect(() => {
    if (follow.current && box.current) box.current.scrollTop = box.current.scrollHeight
  }, [text])
  if (!live) return <p className="quiet">Nothing is live yet, so there is nothing to print.</p>
  return (
    <section className="version">
      <header>
        <div>
          <h2>What version {live.number} is printing</h2>
          <p className="meta">The last 200 lines, updated every few seconds</p>
        </div>
      </header>
      <Problem text={problem} />
      <pre
        className="output"
        ref={box}
        tabIndex={0}
        onScroll={(e) => {
          const b = e.currentTarget
          follow.current = b.scrollHeight - b.scrollTop - b.clientHeight < 30
        }}
      >
        {text === undefined ? 'Reading the output' : text || 'It hasn’t printed anything yet.'}
      </pre>
    </section>
  )
}
