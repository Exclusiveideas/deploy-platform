import { useEffect, useMemo, useRef, useState } from 'react'
import { busy, useApi, type Version } from './api'
import { findCause, readLog, type Step } from './readLog'

export function Log({ version }: { version: Version }) {
  const { logs } = useApi()
  const [raw, setRaw] = useState<string[]>([])
  const [everything, setEverything] = useState(false)
  const [find, setFind] = useState('')
  const [copied, setCopied] = useState(false)
  const box = useRef<HTMLDivElement>(null)
  // Follow new lines, unless you scrolled up to read something.
  const [follow, setFollow] = useState(true)
  const working = busy(version)

  useEffect(() => {
    setRaw([])
    return logs(version.id, (more) => setRaw((l) => [...l, ...more]))
  }, [logs, version.id])

  const steps = useMemo(() => readLog(raw), [raw])
  const cause = useMemo(() => (version.state === 'failed' || version.state === 'crashed' ? findCause(steps) : undefined), [steps, version.state])
  const wanted = find.trim().toLowerCase()

  useEffect(() => {
    if (follow && box.current) box.current.scrollTop = box.current.scrollHeight
  }, [steps, follow])

  const jump = () => {
    setEverything(false)
    setFind('')
    setFollow(false)
    requestAnimationFrame(() => {
      const row = box.current?.querySelector<HTMLElement>(`[data-line="${cause?.number}"]`)
      if (row && box.current) box.current.scrollTop = row.offsetTop - box.current.clientHeight / 3
      row?.classList.add('found')
      setTimeout(() => row?.classList.remove('found'), 1600)
    })
  }

  return (
    <div className="log">
      {cause && (
        <button className="cause" onClick={jump}>
          <code>{cause.text.trim()}</code>
          <span>Show line {cause.number}</span>
        </button>
      )}
      <div className="tools">
        <input type="search" aria-label="Find in the log" placeholder="Find in the log" value={find} onChange={(e) => setFind(e.target.value)} />
        <label>
          <input type="checkbox" checked={everything} onChange={(e) => setEverything(e.target.checked)} />
          Every line
        </label>
        <button
          className="quiet-button"
          onClick={() =>
            navigator.clipboard.writeText(raw.join('\n')).then(() => {
              setCopied(true)
              setTimeout(() => setCopied(false), 1500)
            })
          }
        >
          {copied ? 'Copied' : 'Copy log'}
        </button>
      </div>
      <div
        className="lines"
        ref={box}
        tabIndex={0}
        role="region"
        aria-label="Log"
        onScroll={(e) => {
          const b = e.currentTarget
          setFollow(b.scrollHeight - b.scrollTop - b.clientHeight < 30)
        }}
      >
        {!raw.length && <p className="quiet">{working ? 'Waiting for the first line' : 'This version has no log.'}</p>}
        {everything || wanted ? <Raw lines={raw} wanted={wanted} /> : steps.map((s, i) => <StepLines key={i} step={s} />)}
        {working && raw.length > 0 && <i className="cursor" aria-hidden="true" />}
      </div>
      {working && !follow && (
        <button className="newest" onClick={() => setFollow(true)}>
          Follow the newest lines
        </button>
      )}
    </div>
  )
}

function StepLines({ step }: { step: Step }) {
  if (step.quiet) return null
  return (
    <div className={step.bad ? 'step bad' : 'step'}>
      <h3>
        <span>{step.title}</span>
        {step.took && <small>{step.took}</small>}
      </h3>
      {step.lines.map((l) => (
        <p key={l.number} data-line={l.number} className={l.bad ? 'bad' : ''}>
          {l.text}
        </p>
      ))}
    </div>
  )
}

function Raw({ lines, wanted }: { lines: string[]; wanted: string }) {
  const found = lines.map((text, i) => ({ text, number: i + 1 })).filter((l) => l.text.toLowerCase().includes(wanted))
  if (!found.length && lines.length) return <p className="quiet">No line contains “{wanted}”.</p>
  return (
    <div className="raw">
      {found.map((l) => (
        <p key={l.number} data-line={l.number}>
          {l.text || ' '}
        </p>
      ))}
    </div>
  )
}
