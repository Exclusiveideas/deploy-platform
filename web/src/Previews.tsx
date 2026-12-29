import { ago, busy, type Project, type Row } from './api'
import { Link } from './nav'
import { Site, Status } from './parts'

// Previews lists the pull requests that are online at their own address.
export function Previews({ project, previews }: { project: Project; previews: Row[] }) {
  if (!previews.length)
    return (
      <div className="empty">
        <h2>See a change before it goes live</h2>
        <p>
          Open a pull request into <b>{project.branch}</b>, and it gets its own address here. Each push updates it. It goes away when you merge or close the pull request.
        </p>
        <p className="quiet">
          Nothing happening? In the <Link to={`/projects/${project.name}/settings`}>webhook on GitHub</Link>, Pull requests must be ticked. Pull requests from forks and bots don’t get a preview, because their
          code would run on this server before anyone has read it.
        </p>
      </div>
    )
  return (
    <section aria-label="Previews">
      <ul className="previews">
        {previews.map((p) => {
          const latest = p.versions[0]
          return (
            <li key={p.name}>
              <b>#{p.pull}</b>
              <div>
                <h2>
                  <Link to={`/projects/${p.name}`}>{p.title}</Link>
                </h2>
                {p.live ? <Site domain={p.domain} /> : <span className="quiet">{busy(latest) ? 'Online when the build is done' : 'Not online yet'}</span>}
              </div>
              {latest && (
                <p className="meta">
                  <Status state={latest.state} /> {ago(latest.createdAt)}
                </p>
              )}
            </li>
          )
        })}
      </ul>
      <p className="quiet">The three newest previews on this server stay online. An older one comes back with its next push.</p>
    </section>
  )
}
