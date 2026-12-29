// The only way in or out of a box. A box has no network at all, just a folder
// called /door with a socket in it that belongs to the platform.
const net = require('net')
const [what, port] = process.argv.slice(2)

const join = (a, b) => {
  a.pipe(b).pipe(a)
  for (const [x, y] of [[a, b], [b, a]]) x.on('error', () => y.destroy()).on('close', () => y.destroy())
}

// While building, npm thinks the package store is on this computer. We pass
// each request to the platform, which only fetches packages.
if (what === 'gate') net.createServer((c) => join(c, net.connect('/door/gate.sock'))).listen(4873, '127.0.0.1')

// While running, nobody can call us. Instead we keep a few calls to the platform
// open, and it answers one of them when there's a visitor.
if (what === 'door') for (let i = 0; i < 16; i++) wait()

function wait() {
  const c = net.connect('/door/app.sock')
  const retry = () => setTimeout(wait, 100)
  c.once('close', retry).on('error', () => {})
  c.once('readable', () => {
    c.off('close', retry)
    wait()
    reach(c, 300)
  })
}

// The app may still be starting, so try for thirty seconds.
function reach(c, tries) {
  if (c.destroyed) return
  const app = net.connect(+port, '127.0.0.1')
  app.once('connect', () => join(c, app.off('error', again)))
  app.on('error', again)
  function again() {
    app.destroy()
    if (tries > 0) setTimeout(reach, 100, c, tries - 1)
    else c.destroy()
  }
}
