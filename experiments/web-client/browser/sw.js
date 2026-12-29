// App origin only. A suspended worker can rediscover its bridge on the next fetch.
self.addEventListener('install', event => event.waitUntil(self.skipWaiting()))
self.addEventListener('activate', event => event.waitUntil(self.clients.claim()))
self.addEventListener('fetch', event => {
  const req = event.request
  const url = new URL(req.url)
  if (url.origin !== location.origin) return event.respondWith(Response.error())
  if (['/_lab/bridge', '/_lab/bridge.js', '/sw.js'].includes(url.pathname)) return
  event.respondWith(throughPipe(req, url).catch(() => new Response('Pipe non disponibile', {status:502})))
})

async function throughPipe(req, url) {
  if (!['GET','POST'].includes(req.method)) return new Response(null, {status:405})
  const windows = await clients.matchAll({type:'window', includeUncontrolled:true})
  const bridge = windows.find(c => c.url === location.origin + '/_lab/bridge')
  if (!bridge) throw Error('No bridge')
  const body = req.body ? await limitedBody(req.body) : new Uint8Array()
  const {port1,port2} = new MessageChannel()
  const result = await new Promise((resolve, reject) => {
    const timer = setTimeout(() => { port1.close(); reject(Error('Timeout')) }, 20000)
    port1.onmessage = ({data}) => { clearTimeout(timer); port1.close(); resolve(data) }
    bridge.postMessage({method:req.method, path:url.pathname+url.search,
      type:req.headers.get('content-type') || '', body}, [port2,body.buffer])
  })
  if (result.error) return new Response('Accesso non disponibile', {status:502})
  const style = url.pathname.startsWith('/report/') ? "'self' 'unsafe-inline'" : "'self'"
  const headers = new Headers({
    'Content-Type': result.type || 'application/octet-stream',
    'Cache-Control':'no-store', 'X-Content-Type-Options':'nosniff', 'Referrer-Policy':'no-referrer',
    'Content-Security-Policy': `default-src 'none'; script-src 'self'; style-src ${style}; img-src 'self' data:; connect-src 'self'; worker-src 'none'; base-uri 'none'; form-action 'self'`
  })
  return new Response([204,205,304].includes(result.status) ? null : result.bytes, {status:result.status,headers})
}

async function limitedBody(stream) {
  const reader = stream.getReader(), buf = new Uint8Array(8192)
  let n = 0
  for (;;) {
    const {done,value} = await reader.read()
    if (done) return buf.slice(0,n)
    if (n + value.length > buf.length) { await reader.cancel(); throw Error('Body limit') }
    buf.set(value,n); n += value.length
  }
}
