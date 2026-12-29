import { readFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { once } from 'node:events'

// Separate loopback origins, neither can serve private application files.
export async function hosts(port,route) {
  const servers=[]
  const misses=[]
  const close=()=>servers.forEach(s=>s.close())
  async function listen(handler) {
    const server=createServer((req,res)=>{
      res.setHeader('Cache-Control','no-store')
      res.setHeader('X-Content-Type-Options','nosniff')
      if (req.method!=='GET'||req.headers.host!==`127.0.0.1:${server.address().port}`) return res.writeHead(403).end()
      handler(req.url,res)
    })
    servers.push(server)
    server.listen(0,'127.0.0.1');await once(server,'listening')
    return `http://127.0.0.1:${server.address().port}`
  }
  function serve(res,type,path) { res.writeHead(200,{'Content-Type':type}).end(readFileSync('dist/'+path)) }
  const files=new Map([['/','text/html'],['/wasm_exec.js','text/javascript'],['/client.js','text/javascript'],['/tubo.wasm','application/wasm']])
  let appOrigin
  const controller=await listen((path,res)=>{
    if (!appOrigin) return res.writeHead(503).end()
    res.setHeader('Content-Security-Policy',`default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; style-src 'unsafe-inline'; connect-src 'self' wss://127.0.0.1:${port}; frame-src ${appOrigin}; base-uri 'none'; form-action 'none'; frame-ancestors 'none'`)
    if (path==='/lab.json') return res.writeHead(200,{'Content-Type':'application/json'}).end(JSON.stringify({route,appOrigin}))
    if (!files.has(path)) return res.writeHead(404).end()
    serve(res,files.get(path),path==='/'?'index.html':path.slice(1))
  })
  appOrigin=await listen((path,res)=>{
    res.setHeader('Content-Security-Policy',`default-src 'none'; script-src 'self'; worker-src 'self'; frame-ancestors ${controller}; base-uri 'none'`)
    if (path==='/_lab/bridge') return res.writeHead(200,{'Content-Type':'text/html'}).end(`<!doctype html><html data-controller="${controller}"><script src="/_lab/bridge.js"></script></html>`)
    if (path==='/_lab/bridge.js') return serve(res,'text/javascript','bridge.js')
    if (path==='/sw.js') return serve(res,'text/javascript','sw.js')
    misses.push(path)
    res.writeHead(404).end()
  })
  return {url:controller+'/',appOrigin,misses,close}
}
