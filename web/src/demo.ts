import type { Api, Change, Details, Project, State, Version } from './api'
import recordings from './recordings.json'

// The demo dashboard. It has the same pages as the real one, but everything
// happens in the visitor's browser. The logs were recorded from real builds of
// two small sample projects.

type Saved = Project & { versions: Version[]; settings: string[]; output: string; parent?: string }

const now = () => Math.floor(Date.now() / 1000)
const hours = 3600
const wait = (ms: number) => new Promise((done) => setTimeout(done, ms))

let lastID = 0
const lines = new Map<number, string[]>()
const listeners = new Map<number, Set<(lines: string[]) => void>>()

function version(number: number, state: State, age: number, commit: string, message: string, log: string[], more: Partial<Version> = {}): Version {
  const v = { id: ++lastID, number, state, commit, message, reason: '', createdAt: now() - age, liveAt: 0, ...more }
  if (['live', 'old', 'crashed'].includes(state)) v.liveAt = v.createdAt + 14
  lines.set(v.id, [...log])
  return v
}

const appStopped = 'the app stopped before it answered'
const buildStopped = 'the build stopped with an error. The lines above say why'
const wentQuiet = 'Stopped answering: Get "http://hello:3000/": dial tcp: connect: connection refused'

const hello = [
  version(5, 'live', 26 * hours, '3a8efb5', 'Back to version 2: Change the greeting', recordings.helloBack),
  version(4, 'crashed', 26 * hours + 40, '8b4ac3c', 'Save visits to a database', recordings.helloCrash, { reason: wentQuiet }),
  version(3, 'failed', 50 * hours, '905715e', 'Show the time', recordings.helloTypo, { reason: appStopped }),
  version(2, 'old', 120 * hours, '3a8efb5', 'Change the greeting', recordings.helloGood),
  version(1, 'old', 144 * hours, 'f2d06e0', 'Say hello', recordings.helloFirst),
]
const notes = [
  version(2, 'failed', 3 * hours, 'c1197a8', 'Rename the notes folder', recordings.notesBroken, { reason: buildStopped }),
  version(1, 'live', 73 * hours, '3ae7023', 'Publish my notes', recordings.notesFirst),
]
const about = { branch: 'main', port: 3000, healthPath: '/' }
let projects: Saved[] = [
  { ...about, name: 'hello', repo: 'https://github.com/example/hello', domain: 'hello.apps.example.com', live: hello[0]!.id, versions: hello, settings: ['GREETING_COLOR'],
    output: '> hello@1.0.0 start\n> node server.js\n\nListening on port 3000\nGET /\nGET /\nGET /' },
  { ...about, name: 'notes', repo: 'https://github.com/example/notes', domain: 'notes.apps.example.com', live: notes[1]!.id, versions: notes, settings: [], output: '' },
]

// A pull request on hello, online at its own address.
const idea = version(1, 'live', 2 * hours, '3a8efb5', 'Change the greeting', recordings.helloGood.map((line) => line.replace('hello.apps', 'hello-pr-6.apps')))
projects.push({ ...about, name: 'hello-pr-6', repo: 'https://github.com/example/hello', branch: 'new-greeting', domain: 'hello-pr-6.apps.example.com', live: idea.id, versions: [idea], settings: [],
  output: '> hello@1.0.0 start\n> node server.js\n\nListening on port 3000\nGET /', parent: 'hello', pull: 6, title: 'Say hello in a friendlier way' })

function say(v: Version, text: string) {
  lines.get(v.id)?.push(text)
  listeners.get(v.id)?.forEach((tell) => tell([text]))
}

function goLive(p: Saved, v: Version, before: State = 'old') {
  for (const old of p.versions) if (old.state === 'live') old.state = before
  Object.assign(v, { state: 'live', liveAt: now() })
  p.live = v.id
}

async function bringBack(p: Saved, to: Version, before: State = 'old') {
  const message = `Back to version ${to.number}: ${to.message.replace(/^Back to version \d+: /, '')}`
  const v = version(p.versions[0]!.number + 1, 'starting', 0, to.commit, message, [])
  p.versions.unshift(v)
  say(v, 'Starting the new version')
  await wait(1200)
  goLive(p, v, before)
  say(v, 'Live at ' + p.domain)
}

const changes: Record<Change, { commit: string; message: string; log: string[] }> = {
  good: { commit: '3a8efb5', message: 'Change the greeting', log: recordings.helloGood },
  typo: { commit: '905715e', message: 'Show the time', log: recordings.helloTypo },
  crash: { commit: '8b4ac3c', message: 'Save visits to a database', log: recordings.helloCrash },
}

let queue = Promise.resolve()

function push(p: Saved, change: Change) {
  for (const v of p.versions) if (v.state === 'waiting') Object.assign(v, { state: 'skipped', reason: 'A newer push replaced it' })
  const v = version(p.versions[0]!.number + 1, 'waiting', 0, '', '', [])
  p.versions.unshift(v)
  queue = queue.then(() => build(p, v, p.name === 'notes' && change === 'good' ? { commit: 'd04b1f7', message: 'Add a note', log: recordings.notesFirst } : changes[change]))
}

async function build(p: Saved, v: Version, { commit, message, log }: (typeof changes)[Change]) {
  if (v.state !== 'waiting') return
  await wait(500)
  v.state = 'building'
  for (const line of log) {
    if (line.startsWith('Live at')) break
    if (line.startsWith('Found')) Object.assign(v, { commit, message })
    if (line === 'Starting the new version') v.state = 'starting'
    say(v, line.replace('deploy-hello', 'deploy-' + p.name))
    if (line === 'Starting the new version') await wait(1800)
    else if (line.includes('RUN')) await wait(700)
    else if (!line.startsWith('app:')) await wait(line === '' ? 60 : 25)
  }
  if (log === recordings.helloTypo) {
    Object.assign(v, { state: 'failed', reason: appStopped })
    return
  }
  goLive(p, v)
  say(v, 'Live at ' + p.domain)
  if (log !== recordings.helloCrash) return
  // The platform checks a live app every two seconds. Three misses are enough.
  await wait(8000)
  if (p.live !== v.id) return
  const good = p.versions.find((old) => old.state === 'old')
  v.reason = wentQuiet
  for (const line of log.slice(log.indexOf(wentQuiet), -1)) say(v, line)
  if (!good) return
  say(v, `Going back to version ${good.number}`)
  await bringBack(p, good, 'crashed')
}

const previewSettings = new Map([['hello', ['GREETING_COLOR']]])
const show = (p: Saved) => p.versions.map((v) => ({ ...v, canRollBack: v.state === 'old' || v.state === 'crashed' }))

async function answer(path: string, method: string, body: unknown): Promise<unknown> {
  const [, , name, action] = path.split('/')
  if (!name) {
    if (method === 'POST') throw new Error('The demo can’t build your code. The real dashboard would start its first version now.')
    return { projects: projects.filter((p) => !p.parent).map((p) => ({ ...p, versions: show(p) })), appsDomain: 'apps.example.com' }
  }
  const p = projects.find((one) => one.name === name)
  if (!p) throw new Error('Not found')
  if (method === 'DELETE') projects = projects.filter((one) => one !== p && one.parent !== p.name)
  else if (action === 'deploy') push(p, 'good')
  else if (action === 'output') return p.output
  else if (action === 'rollback') {
    const to = p.versions.find((v) => v.id === (body as { version: number }).version)
    if (to) await bringBack(p, to)
  } else if (action === 'env' || action === 'preview-env') {
    for (const [key, value] of Object.entries(body as Record<string, string>)) {
      if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(key)) throw new Error(`"${key}" isn't a valid setting name`)
      const names = new Set(action === 'env' ? p.settings : previewSettings.get(name))
      if (value) names.add(key)
      else names.delete(key)
      if (action === 'env') p.settings = [...names]
      else previewSettings.set(name, [...names])
    }
  } else return { project: { ...p }, versions: show(p), settings: [...p.settings], previewSettings: [...(previewSettings.get(name) ?? [])], previews: projects.filter((one) => one.parent === name).map((one) => ({ ...one, versions: show(one) })), parent: p.parent ?? '' } satisfies Details
}

export const demo: Api = {
  base: '/demo',
  demo: {
    push(name, change) {
      const p = projects.find((one) => one.name === name)
      if (p) push(p, change)
    },
  },
  async call<T>(path: string, method = 'GET', body?: unknown) {
    return (await answer(path, method, body)) as T
  },
  logs(id, onLines) {
    onLines([...(lines.get(id) ?? [])])
    const all = listeners.get(id) ?? new Set()
    listeners.set(id, all.add(onLines))
    return () => all.delete(onLines)
  },
}
