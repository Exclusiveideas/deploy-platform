// A raw build log is mostly Docker talking to itself. readLog sorts the lines
// into steps, and finds the line that says what went wrong.

export type Line = { number: number; text: string; bad: boolean }
export type Step = { title: string; lines: Line[]; took?: string; bad: boolean; quiet: boolean }

const isBad = /(^|\s)\w*error\b|exited with code|exit code: [1-9]|not found$|npm err!|panic:|cannot find|stopped answering|no such file/i
const isSummary = /^(-+|Dockerfile:\d+|\s*\d+ \|.*|ERROR: .*| ?> .*|\d+\.\d+ .*)$/
const isNoise = /^(transferring|resolve|exporting|naming to|unpacking to|sha256:|extracting)/

export function readLog(raw: string[]) {
  const steps: Step[] = []
  const byNumber = new Map<string, Step>()
  const add = (title: string, quiet = false) => {
    const step: Step = { title, lines: [], bad: false, quiet }
    steps.push(step)
    return step
  }
  let ours: Step | undefined // lines from the platform itself, or from the app
  raw.forEach((original, i) => {
    const text = original.replace(/\x1b\[[\d;]*m/g, '')
    const put = (step: Step, line: string) => {
      const bad = isBad.test(line)
      step.lines.push({ number: i + 1, text: line, bad })
      if (bad) step.bad = true
    }
    const docker = text.match(/^#(\d+) (.*)$/)
    if (!docker) {
      if (/^app: /.test(text) || text === 'app:') {
        if (ours?.title !== 'What the app printed') ours = add('What the app printed')
        const said = text.slice(5)
        if (said.trim()) put(ours, said)
      } else if (byNumber.size && isSummary.test(text)) {
        return // Docker repeats the end of a failed build, and we already have those lines
      } else if (text.trim()) {
        ours = add(text[0]!.toUpperCase() + text.slice(1))
        ours.bad = /stopped answering|^the (build|app) |failed:/i.test(text)
      }
      return
    }
    ours = undefined
    const [, number, rest] = docker as unknown as [string, string, string]
    let step = byNumber.get(number)
    if (!step) {
      const title = rest.replace(/^\[(?:[\w-]+ )*\d+\/\d+\] /, '').replace(/@sha256:\w+/, '')
      step = add(title, /^\[internal\]|^building with|^exporting|^resolve/.test(rest))
      byNumber.set(number, step)
      return
    }
    const took = rest.match(/^DONE (.*)$/)
    if (took) step.took = took[1]
    else if (rest === 'CACHED') step.took = 'unchanged'
    else {
      const said = rest.replace(/^\d+\.\d+ ?/, '')
      if (said.trim() && !isNoise.test(said) && !step.title.startsWith(said)) put(step, said)
    }
  })
  return steps
}

// findCause returns the first line that names an error. That's nearly always
// the real one: the lines after it are the consequences.
export function findCause(steps: Step[]) {
  const lines = steps.filter((s) => !s.quiet).flatMap((s) => s.lines)
  return lines.find((l) => /^\s*(npm error|\w*(Error|Exception))\b.*[:!] /.test(l.text)) ?? lines.find((l) => l.bad)
}
