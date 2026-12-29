// The road on the front page. It follows the same rules as internal/deploy:
// build next to the live version, check it, switch, let the old one finish.

export type Action = 'ship' | 'broken' | 'back' | 'crash'
export type Lane = { version: number; state: 'empty' | 'building' | 'checking' | 'open' | 'closed' | 'broken' | 'crashed' }
export type View = { lanes: [Lane, Lane]; live: 0 | 1; text: string; doing?: Action; kept: boolean; next?: Action; answered: number; errors: number }

type Car = { s: number; lane?: 0 | 1; speed: number; kind: number; lost?: number; stuck?: boolean }
type Point = { x: number; y: number; angle: number }

const kinds = [
  { length: 44, body: '#ffffff', roof: '#dfe5e1' },
  { length: 58, body: '#ffc72c', roof: '#ffc72c', stripes: true }, // a danfo, the Lagos minibus
  { length: 42, body: '#2f62b8', roof: '#4d7ccb' },
  { length: 44, body: '#a9c7d6', roof: '#c4dae5' },
  { length: 80, body: '#e9ece8', roof: '#c9d0cb', truck: true },
]
const order = [0, 1, 3, 2, 0, 4, 1, 3, 0, 2, 1]
const green = '#006b45'
const asphalt = '#2a302d'
const earth = '#b8763a'
const orange = '#ff8a1f'

const wait = (ms: number) => new Promise((done) => setTimeout(done, ms))

export class Traffic {
  private view: View = {
    lanes: [
      { version: 4, state: 'open' },
      { version: 3, state: 'closed' },
    ],
    live: 0,
    text: 'Visitors are on version 4.',
    kept: true,
    answered: 0,
    errors: 0,
  }
  private cars: Car[] = []
  private next = 0
  private built = 1 // how much of the new lane has its surface, from 0 to 1
  private inspector: number | undefined
  private width = 0
  private height = 0
  private scale = 1
  private paths: [Point[], Point[]] = [[], []]
  private frame = 0
  private last = 0
  private ctx: CanvasRenderingContext2D
  private newest = 4
  private good = [1, 2, 3, 4] // versions that worked, and the live one last

  constructor(
    private canvas: HTMLCanvasElement,
    private show: (v: View) => void,
    private still: boolean,
  ) {
    this.ctx = canvas.getContext('2d')!
  }

  start() {
    if (this.frame) return
    this.last = performance.now()
    const step = (now: number) => {
      this.frame = requestAnimationFrame(step)
      const dt = Math.min(0.05, (now - this.last) / 1000)
      this.last = now
      if (!this.still) this.move(dt)
      this.draw()
    }
    this.frame = requestAnimationFrame(step)
  }

  stop() {
    cancelAnimationFrame(this.frame)
    this.frame = 0
  }

  resize() {
    const { clientWidth: w, clientHeight: h } = this.canvas
    if (!w || (w === this.width && h === this.height)) return
    const dpr = Math.min(2, devicePixelRatio)
    this.canvas.width = w * dpr
    this.canvas.height = h * dpr
    this.ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    this.width = w
    this.height = h
    this.scale = w < 700 ? 0.62 : Math.min(1.15, w / 1250)
    this.paths = [this.path(-1), this.path(1)]
    this.cars = []
    // Start with a full road instead of an empty one.
    const gap = 150 * this.scale
    for (let s = this.length - 40; s > -40; s -= gap) this.cars.push(this.car(s))
  }

  private get length() {
    return this.paths[0].length
  }

  // Where the road splits, and where it joins again.
  private get split() {
    const w = this.width
    return w < 700 ? { a: w * 0.02, b: w * 0.3, c: w * 0.7, d: w * 0.98 } : { a: w * 0.14, b: w * 0.31, c: w * 0.69, d: w * 0.86 }
  }

  // path lists a point for every pixel along a lane, so a car knows where it is.
  private path(side: -1 | 1) {
    const { a, b, c, d } = this.split
    const mid = this.height / 2
    const off = side * this.height * 0.25
    const ease = (t: number) => t * t * (3 - 2 * t)
    const y = (x: number) => (x < a || x > d ? mid : x < b ? mid + off * ease((x - a) / (b - a)) : x > c ? mid + off * ease((d - x) / (d - c)) : mid + off)
    const points: Point[] = []
    let x = -120
    while (x < this.width + 120) {
      const slope = y(x + 0.5) - y(x - 0.5)
      points.push({ x, y: y(x), angle: Math.atan(slope) })
      x += 1 / Math.hypot(1, slope)
    }
    return points
  }

  private at(lane: 0 | 1, s: number) {
    const p = this.paths[lane]
    return p[Math.max(0, Math.min(p.length - 1, Math.round(s)))]!
  }

  private s(x: number) {
    return this.paths[0].findIndex((p) => p.x >= x)
  }

  private car(s: number): Car {
    const kind = order[this.next++ % order.length]!
    return { s, kind, speed: this.speed, lane: s > this.s(this.split.a) ? this.view.live : undefined }
  }

  private get speed() {
    return 150 * this.scale
  }

  private set(change: Partial<View>) {
    this.view = { ...this.view, ...change }
    this.show(this.view)
  }

  private lane(i: 0 | 1, change: Partial<Lane>) {
    const lanes = [...this.view.lanes] as [Lane, Lane]
    lanes[i] = { ...lanes[i], ...change }
    this.view = { ...this.view, lanes }
  }

  private move(dt: number) {
    const fork = this.s(this.split.a)
    const middle = this.s(this.width / 2)
    this.cars.sort((a, b) => b.s - a.s)
    let answered = 0
    let errors = 0
    this.cars.forEach((car, i) => {
      if (car.lost !== undefined) {
        car.lost += dt
        return
      }
      const size = kinds[car.kind]!.length * this.scale
      const ahead = this.cars.slice(0, i).findLast((c) => c.lost === undefined && (c.lane === undefined || car.lane === undefined || c.lane === car.lane))
      let room = Infinity
      if (ahead) room = ahead.s - car.s - (kinds[ahead.kind]!.length * this.scale + size) / 2 - 18 * this.scale
      // A crashed version has a hole in its road.
      const lane = car.lane === undefined ? undefined : this.view.lanes[car.lane]
      const hole = middle - 46 * this.scale - size / 2 - car.s
      if (lane?.state === 'crashed' && hole > -10) room = Math.min(room, hole)
      const want = this.speed * Math.max(0, Math.min(1, room / (50 * this.scale)))
      car.speed += (want - car.speed) * Math.min(1, dt * 7)
      car.s += car.speed * dt
      // The front door decides at the fork, for each visitor.
      if (car.lane === undefined && car.s >= fork) car.lane = this.view.live
      if (car.s > this.length - 20) answered++
      // Whoever reaches the hole gets an error, and so does the queue behind it.
      if (lane?.state !== 'crashed' || car.s > middle) return
      const back = this.view.live !== car.lane
      if (!car.stuck && (back || car.speed < 4)) {
        car.stuck = true
        errors++
      }
      if (back) car.lost = 0
    })
    this.cars = this.cars.filter((c) => c.s <= this.length - 20 && (c.lost ?? 0) < 0.5)
    const back = Math.min(this.length, ...this.cars.map((c) => c.s))
    if (back > 150 * this.scale) this.cars.push(this.car(back > 400 ? 0 : back - (120 + (this.next % 4) * 26) * this.scale))
    if (answered || errors) this.set({ answered: this.view.answered + answered, errors: this.view.errors + errors })
  }

  // glide runs a number from 0 to 1.
  private async glide(ms: number, to: (t: number) => void) {
    const begin = performance.now()
    for (;;) {
      const t = this.still ? 1 : Math.min(1, (performance.now() - begin) / ms)
      to(t)
      if (t === 1) return this.still ? wait(ms / 2) : undefined
      await new Promise(requestAnimationFrame)
    }
  }

  // run plays one action. If something is still going on, it's next in line.
  async run(action: Action) {
    if (this.view.doing) return this.set({ next: action })
    this.set({ doing: action, next: undefined })
    if (action === 'crash') await this.crash()
    else if (action === 'broken') await this.fail()
    else await this.open(action === 'back')
    const { next } = this.view
    this.set({ doing: undefined, kept: this.good.length > 1 })
    if (next && (this.good.length > 1 || next === 'ship' || next === 'broken')) void this.run(next)
    else this.set({ next: undefined })
  }

  private get sides() {
    const { live } = this.view
    return { live, other: live === 0 ? 1 : 0 } as const
  }

  // keep shows the last good version in the closed lane again.
  private keep(i: 0 | 1) {
    this.built = 1
    const version = this.good.at(-2)
    this.lane(i, version ? { version, state: 'closed' } : { version: 0, state: 'empty' })
  }

  private async build(to: number, ms: number) {
    const { live, other } = this.sides
    const version = ++this.newest
    this.built = 0
    this.lane(other, { version, state: 'building' })
    this.set({ text: `Building version ${version}. Visitors are still on version ${this.view.lanes[live].version}.` })
    await this.glide(ms, (t) => (this.built = t * to))
    return version
  }

  private async open(back: boolean) {
    const { live, other } = this.sides
    const from = this.view.lanes[live].version
    let version = this.view.lanes[other].version
    if (back) {
      this.lane(other, { state: 'checking' })
      this.set({ text: `Version ${version} was kept, so there’s nothing to build.` })
      this.good = [...this.good.filter((v) => v !== version), version]
    } else {
      version = await this.build(1, 2800)
      this.lane(other, { state: 'checking' })
      this.set({ text: `Checking that version ${version} answers.` })
      this.good.push(version)
    }
    const { a, d } = this.split
    const begin = this.s(a)
    const end = this.s(d)
    await this.glide(back ? 1100 : 1700, (t) => (this.inspector = begin + (end - begin) * t))
    this.inspector = undefined
    this.lane(other, { state: 'open' })
    this.set({ live: other, text: `Version ${version} is open. Visitors already on version ${from} get to finish.` })
    await wait(3000)
    this.lane(live, { state: 'closed' })
    this.set({ text: `Visitors are on version ${version}. Version ${from} is kept, in case you want to go back.` })
  }

  private async fail() {
    const { live, other } = this.sides
    const version = await this.build(0.52, 1900)
    this.lane(other, { state: 'broken' })
    this.set({ text: `The build failed, so version ${version} never opens. Nobody on version ${this.view.lanes[live].version} noticed.` })
    await wait(3200)
    this.keep(other)
  }

  private async crash() {
    const { live, other } = this.sides
    this.lane(live, { state: 'crashed' })
    this.set({ text: `Version ${this.view.lanes[live].version} has crashed. The platform checks it every two seconds.` })
    for (const missed of ['One check missed.', 'Two checks missed.', 'Three checks missed. That’s enough.']) {
      await wait(1200)
      this.set({ text: missed })
    }
    await wait(500)
    this.lane(other, { state: 'open' })
    this.set({ live: other, text: `Everyone is back on version ${this.view.lanes[other].version}. Nobody had to press anything.` })
    await wait(1200)
    this.lane(live, { state: 'broken' })
    this.good.pop()
    await wait(2200)
    this.keep(live)
  }

  private line(points: Point[], from: number, to: number) {
    const c = this.ctx
    c.beginPath()
    for (let i = Math.max(0, Math.round(from)); i < Math.min(points.length, to); i += 4) c.lineTo(points[i]!.x, points[i]!.y)
    const end = points[Math.min(points.length - 1, Math.round(to))]!
    c.lineTo(end.x, end.y)
  }

  private draw() {
    const c = this.ctx
    const k = this.scale
    const all = this.length
    if (!all) return
    c.clearRect(0, 0, this.width, this.height)
    this.trees()
    const { lanes, live } = this.view
    const a = this.s(this.split.a)
    const b = this.s(this.split.b)
    const cc = this.s(this.split.c)
    const d = this.s(this.split.d)
    // How far each lane's surface goes. A half-built one stops early.
    const reach = lanes.map((l) => l.state === 'empty' ? a : (l.state === 'building' ? a + (d - a) * this.built : l.state === 'broken' && this.built < 1 ? a + (d - a) * this.built : all))
    const wide = 62 * k
    c.lineJoin = 'round'
    c.lineCap = 'butt'
    // Earth first, then kerbs, then asphalt, so the junctions run together.
    lanes.forEach((_, i) => {
      if (reach[i] === all) return
      c.strokeStyle = earth
      c.lineWidth = wide
      this.line(this.paths[i as 0 | 1], a, d)
      c.stroke()
    })
    const part = (i: number, paint: () => void) => {
      const p = this.paths[i as 0 | 1]
      this.line(p, 0, Math.min(reach[i]!, all))
      paint()
      if (reach[i]! < all) {
        this.line(p, d, all)
        paint()
      }
    }
    for (const [colour, w] of [
      ['#00452c', wide + 14 * k],
      ['#ffffff', wide],
      [asphalt, wide - 7 * k],
    ] as const)
      lanes.forEach((_, i) => {
        part(i, () => {
          c.strokeStyle = colour
          c.lineWidth = w
          c.stroke()
        })
      })
    // Old lanes fade: they are kept, but nobody drives there.
    lanes.forEach((l, i) => {
      const p = this.paths[i as 0 | 1]
      if (l.state === 'closed' || l.state === 'checking') {
        c.strokeStyle = '#59635e'
        c.lineWidth = wide - 7 * k
        this.line(p, b, cc)
        c.stroke()
      }
    })
    if (lanes.some((l) => l.state === 'crashed')) this.hole(this.at(live, this.s(this.width / 2)))
    lanes.forEach((l, i) => {
      if (l.state === 'broken' && this.built === 1) this.hole(this.at(i as 0 | 1, this.s(this.width / 2)))
    })
    lanes.forEach((l, i) => {
      const lane = i as 0 | 1
      if (l.state === 'building' || (l.state === 'broken' && this.built < 1)) this.cones(this.paths[lane], b, cc)
      if (l.state !== 'open' && l.state !== 'crashed') {
        this.barrier(this.at(lane, a + (b - a) * 0.8), l.state)
        this.barrier(this.at(lane, d - (d - cc) * 0.8), l.state)
      }
      if (l.state === 'building') this.roller(this.at(lane, reach[i]!))
      if (l.state === 'checking' && this.inspector !== undefined) this.vehicle(this.at(lane, this.inspector), { length: 46, body: orange, roof: '#ffffff' }, 1)
    })
    for (const car of this.cars) this.vehicle(this.at(this.still ? live : (car.lane ?? live), car.s), kinds[car.kind]!, 1 - (car.lost ?? 0) * 2)
  }

  private place(p: Point, paint: () => void) {
    const c = this.ctx
    c.save()
    c.translate(p.x, p.y)
    c.rotate(p.angle)
    c.scale(this.scale, this.scale)
    paint()
    c.restore()
  }

  private box(x: number, y: number, w: number, h: number, r: number, colour: string) {
    this.ctx.fillStyle = colour
    this.ctx.beginPath()
    this.ctx.roundRect(x, y, w, h, r)
    this.ctx.fill()
  }

  private vehicle(p: Point, kind: (typeof kinds)[number], alpha: number) {
    const l = kind.length
    this.place(p, () => {
      this.ctx.globalAlpha = Math.max(0, alpha)
      this.box(-l / 2 + 3, -9, l, 24, 7, 'rgba(0,0,0,.35)')
      this.box(-l / 2, -12, l, 24, 7, kind.body)
      const glass = '#15201b'
      if (kind.truck) {
        this.box(l / 2 - 19, -9.5, 6, 19, 2, glass)
        this.box(-l / 2, -13, l - 24, 26, 2, kind.roof)
        for (let x = -l / 2 + 7; x < l / 2 - 28; x += 8) this.box(x, -13, 1.5, 26, 0, 'rgba(0,0,0,.16)')
        return
      }
      this.box(l / 2 - 16, -9.5, 7, 19, 2.5, glass)
      this.box(-l / 2 + 4, -9, 4.5, 18, 2, glass)
      this.box(-l / 2 + 11, -9.5, l - 29, 19, 3, kind.roof)
      if (kind.stripes) for (const y of [-5.5, 2.5]) this.box(-l / 2 + 9, y, l - 26, 3, 0, glass)
    })
  }

  private roller(p: Point) {
    this.place(p, () => {
      this.box(-34, -10, 30, 25, 4, 'rgba(0,0,0,.3)')
      this.box(-38, -13, 30, 26, 4, orange)
      this.box(-31, -9, 14, 18, 3, '#15201b')
      this.box(-8, -19, 14, 38, 3, '#c9d0cb')
      this.box(-4, -19, 3, 38, 0, '#9aa39e')
    })
  }

  private cones(path: Point[], from: number, to: number) {
    for (let s = from; s < to; s += 64 * this.scale)
      this.place(path[Math.round(s)]!, () => {
        const c = this.ctx
        for (const y of [-42, 42]) {
          this.box(-6, y - 6, 12, 12, 2, '#d96c0a')
          c.fillStyle = orange
          c.beginPath()
          c.arc(0, y, 5, 0, 7)
          c.fill()
          c.fillStyle = '#fff'
          c.beginPath()
          c.arc(0, y, 2.4, 0, 7)
          c.fill()
        }
      })
  }

  private barrier(p: Point, state: Lane['state']) {
    const stripe = state === 'broken' ? '#d0202a' : state === 'closed' ? '#8b9690' : orange
    this.place(p, () => {
      this.box(-2, -29, 10, 62, 2, 'rgba(0,0,0,.3)')
      this.box(-5, -32, 10, 64, 2, '#fff')
      for (let y = -32; y < 32; y += 16) this.box(-5, y, 10, 8, 0, stripe)
    })
  }

  private hole(p: Point) {
    this.place(p, () => {
      const c = this.ctx
      c.fillStyle = green
      c.beginPath()
      const edge = [-30, -36, -16, -22, -34, -8, -24, 8, -36, 22, -24, 36, 26, 36, 36, 20, 22, 6, 34, -10, 20, -22, 30, -36]
      for (let i = 0; i < edge.length; i += 2) c.lineTo(edge[i]!, edge[i + 1]!)
      c.fill()
      c.lineWidth = 4
      c.strokeStyle = '#d0202a'
      c.stroke()
    })
  }

  private trees() {
    const c = this.ctx
    const k = this.scale
    const spots = [0.04, 0.12, 0.075, 0.9, 0.94, 0.1, 0.975, 0.86, 0.9, 0.95, 0.02, 0.86]
    for (let i = 0; i < spots.length; i += 2) {
      const x = spots[i]! * this.width
      const y = spots[i + 1]! * this.height
      const r = (20 + ((i * 7) % 13)) * k
      for (const [dx, dy, size, colour] of [
        [6, 8, r, '#00452c'],
        [0, 0, r, '#0b7f54'],
        [-r * 0.22, -r * 0.22, r * 0.6, '#1c9767'],
      ] as const) {
        c.fillStyle = colour
        c.beginPath()
        c.arc(x + dx, y + dy, size, 0, 7)
        c.fill()
      }
    }
  }
}
