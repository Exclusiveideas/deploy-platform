import { useEffect, useState, type FormEvent } from 'react'
import { server } from './api'
import { useTitle } from './nav'
import { Problem } from './parts'

const reasons = [
  ['tricks people', 'It pretends to be something else, or tricks people'],
  ['asks for private details', 'It asks for passwords, money or private details'],
  ['offensive', 'It’s offensive or shows something illegal'],
  ['something else', 'Something else'],
] as const

// The banner on every visitor's app links to this page.
export function Report({ id }: { id: string }) {
  useTitle('Report an app')
  const [app, setApp] = useState<{ name: string; online: boolean }>()
  const [reason, setReason] = useState('')
  const [note, setNote] = useState('')
  const [problem, setProblem] = useState('')
  const [sent, setSent] = useState(false)
  useEffect(() => {
    server.call<{ name: string; online: boolean }>(`/reports/${id}`).then(setApp, (e: Error) => setProblem(e.message))
  }, [id])
  const submit = (e: FormEvent) => {
    e.preventDefault()
    server.call(`/reports/${id}`, 'POST', { reason, note }).then(
      () => setSent(true),
      (e: Error) => setProblem(e.message),
    )
  }
  if (sent || (app && !app.online))
    return (
      <main className="signin">
        <div role="status">
          <h1>{sent ? 'Thank you' : 'This app is already offline'}</h1>
          <p>{sent ? 'I’ll look at it. If several people report an app, it goes offline by itself.' : 'There’s nothing left to report.'}</p>
        </div>
      </main>
    )
  return (
    <main className="signin">
      <form onSubmit={submit}>
        <h1>Report {app ? `“${app.name}”` : 'an app'}</h1>
        <p>A visitor made this app, not me. What’s wrong with it?</p>
        <fieldset>
          <legend className="hidden">Reason</legend>
          {reasons.map(([value, text]) => (
            <label key={value}>
              <input type="radio" name="reason" required checked={reason === value} onChange={() => setReason(value)} />
              {text}
            </label>
          ))}
        </fieldset>
        <label>
          Anything else (optional)
          <input maxLength={500} value={note} onChange={(e) => setNote(e.target.value)} />
        </label>
        <Problem text={problem} />
        <button disabled={!app}>Send the report</button>
      </form>
    </main>
  )
}
