import { chromium } from 'playwright'
import { spawn } from 'node:child_process'
import { createReadStream, statSync } from 'node:fs'
import { hosts } from './hosts.mjs'
import { exercise } from './exercise.mjs'
import { once } from 'node:events'
import { createInterface } from 'node:readline'
import assert from 'node:assert/strict'

const remote = process.argv.includes('--oripi')
const demo = process.argv.includes('--demo')
const ssh = ['-T', '-S', 'none', '-oBatchMode=yes', '-oStrictHostKeyChecking=yes', '-oUpdateHostKeys=no', '-oConnectTimeout=8', '-oForwardAgent=no', '-oForwardX11=no']
const opts = { stdio: ['pipe','pipe','inherit'], env: { ...process.env, TUBO_QUIET: '1' } }
function startLab() {
  if (!remote) return spawn('./bin/lab', [], opts)
  const file = './bin/lab-linux'
  const size = statSync(file).size
  // Single private temporary directory, stdin EOF shuts down the lab. No deployment.
  const script = `set -eu; umask 077; d=$(mktemp -d /tmp/tubo-web.XXXXXXXX); trap 'rm -rf -- "$d"' EXIT; cd "$d"; timeout 90 head -c ${size} > lab; test "$(wc -c <lab)" -eq ${size}; chmod 700 lab; TMPDIR="$d" TUBO_QUIET=1 timeout -k 5 630 ./lab oripi`
  const p = spawn('ssh', [...ssh, '-oClearAllForwardings=yes','oripi',script],opts)
  createReadStream(file).pipe(p.stdin,{end:false})
  return p
}
const lab = startLab()
const exited = once(lab,'exit')
let forward, browser, server
const metrics={dials:0, requests:[], peak:0, revoked:false}
lab.stdin.on('error', () => {})
const lines = createInterface({input:lab.stdout})
lines.on('line', line => {
  const data = JSON.parse(line)
  if (data.dial) metrics.dials++
  if (data.request) metrics.requests.push(data.request)
  if (data.parallel) metrics.peak=Math.max(metrics.peak,data.parallel)
  if (data.revoked) metrics.revoked=true
})
process.once('SIGINT',()=>{lab.stdin.end(); void browser?.close()})
async function run() {
  const ready = await Promise.race([once(lines,'line'),exited.then(()=>{throw Error('Lab failed to start')})])
  const {invite,port,pin,stamp,route} = JSON.parse(ready[0])
  assert.match(port,/^\d{1,5}$/)
  assert.ok(route.startsWith(`/ip4/127.0.0.1/tcp/${port}/tls/ws/p2p/`))
  if (remote) {
    forward = spawn('ssh',[...ssh,'-oExitOnForwardFailure=yes','-L',`127.0.0.1:${port}:127.0.0.1:${port}`,'oripi','echo ready; read done || :'],opts)
    await Promise.race([once(forward.stdout,'data'), once(forward,'exit').then(()=>{throw Error('WSS forward unavailable')})])
  }
  console.log(remote?'oripi · WSS via SSH loopback':'Local · WSS loopback')
  server=await hosts(port,route)
  const {url}=server
  const executablePath = process.env.CHROMIUM_PATH || undefined
  browser = await chromium.launch({executablePath, headless:!demo, args:[`--ignore-certificate-errors-spki-list=${pin}`],handleSIGINT:false})
  console.log('Chromium', browser.version())
  async function visit(token) {
    // No device emulation: follow the actual Chromium window, including resizes.
    const page = await browser.newPage({viewport:null})
    page.on('pageerror', e=>console.log('Browser error:',e.name))
    if (process.env.LAB_DEBUG) page.on('console', m=>{ if(m.type()==='error') console.log(m.text().replace(/[\w_-]{40,}/g,'…').slice(0,160)) })
    if (process.env.LAB_DEBUG) {
      page.on('response',r=>{if (r.url().startsWith(server.appOrigin+'/')) console.log(Date.now(),new URL(r.url()).pathname,r.status())})
    }
    const sockets=[]
    page.on('websocket',s=>sockets.push(s.url()))
    await page.goto(url+'#invite='+token).catch(()=>{throw Error('Navigation failed')})
    await page.waitForFunction(()=>!document.querySelector('#connect').disabled || document.body.dataset.result)
    assert.ok(page.url()===url, 'fragment not cleared')
    if (demo) return page
    if (await page.locator('#connect').isEnabled()) await page.locator('#connect').click()
    await page.waitForFunction(()=>document.body.dataset.result)
    const code = await page.locator('body').getAttribute('data-result')
    const steps = await page.locator('li.ok').evaluateAll(els=>els.map(e=>e.id))
    console.log(code, steps.join(' → '), `· WSS ${sockets.length}`)
    assert.ok(sockets.every(s=>s===`wss://127.0.0.1:${port}/`))
    return {page,code,steps,sockets}
  }
  if (demo) {
    const page = await visit(invite)
    console.log('Premi «Apri la pagina». Chiudi la scheda per terminare. Invito valido 5 minuti.')
    await Promise.race([once(page,'close'),exited]); return
  }
  // Keep the JSON, signature length and base64url encoding valid.
  const altered=JSON.parse(Buffer.from(invite,'base64url').toString('utf8'))
  altered.signature=(altered.signature.startsWith('A')?'B':'A')+altered.signature.slice(1)
  const bad=await visit(Buffer.from(JSON.stringify(altered)).toString('base64url'))
  assert.equal(bad.code,'invite');assert.equal(bad.sockets.length,0);await bad.page.close()
  const good=await visit(invite)
  assert.equal(good.code,'success');assert.equal(good.sockets.length,1);assert.equal(good.steps.length,6)
  const replay=await visit(invite)
  assert.equal(replay.code,'redemption');assert.ok(replay.steps.includes('circuit'));await replay.page.close()
  const approved=await exercise({ ...good, stamp, server, remote, metrics, lab })
  await good.page.close()
  lab.stdin.end()
  const [exitCode]=await exited
  assert.equal(exitCode,0);assert.equal(metrics.dials,approved);assert.equal(metrics.requests.length,approved)
  console.log(`PASS · ${approved} authorized HTTP streams · ${metrics.peak} concurrent samples · no fallback or unauthorized dial`)
}
try { await run() } finally {
  await browser?.close(); server?.close(); forward?.stdin.end();lab.stdin.end()
  const timer = setTimeout(()=>{lab.kill();forward?.kill()},5000)
  await exited;clearTimeout(timer)
}
