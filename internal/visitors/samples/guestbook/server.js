const http = require('http')

const messages = ['Hello from the server!']
const safe = (text) => text.replace(/[&<>"]/g, (c) => `&#${c.charCodeAt(0)};`)

const page = () => `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width">
<title>Guestbook</title>
<style>
  body { max-width: 32em; margin: 8vh auto; padding: 0 16px 48px; font: 18px/1.5 system-ui, sans-serif; color: #17201b; }
  form { display: flex; gap: 8px; }
  input, button { min-height: 44px; padding: 0 14px; border: 1px solid #7d8983; border-radius: 6px; font: inherit; }
  input { flex: 1; min-width: 0; }
  button { background: #006b45; color: #fff; }
  li { margin: 10px 0; }
</style>
<h1>Guestbook</h1>
<form method="post">
  <input name="message" aria-label="Your message" placeholder="Leave a message" maxlength="200" required>
  <button>Sign it</button>
</form>
<ul>${messages.map((m) => `<li>${safe(m)}</li>`).join('')}</ul>
</html>`

http
  .createServer(async (req, res) => {
    if (req.method === 'POST') {
      let body = ''
      for await (const part of req) {
        body += part
        if (body.length > 2000) return res.writeHead(413).end()
      }
      const message = new URLSearchParams(body).get('message')?.trim().slice(0, 200)
      if (message) messages.unshift(message)
      messages.length = Math.min(messages.length, 50)
      return res.writeHead(303, { Location: '/' }).end()
    }
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(page())
  })
  .listen(process.env.PORT, () => console.log('The guestbook is open'))
