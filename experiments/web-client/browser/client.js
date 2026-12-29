import { createLibp2p } from 'libp2p'
import { webSockets } from '@libp2p/websockets'
import { circuitRelayTransport } from '@libp2p/circuit-relay-v2'
import { identify } from '@libp2p/identify'
import { noise } from '@libp2p/noise'
import { yamux } from '@libp2p/yamux'
import { multiaddr } from '@multiformats/multiaddr'

let invite = new URLSearchParams(location.hash.slice(1)).get('invite')
// An explicit invitation never inherits the previous recipient's identity.
if (location.hash) history.replaceState(null, '', '/')
const $ = id => document.getElementById(id)
const frame = $('app'), bridge = $('bridge'), button = $('connect')
const bar = $('bar'), handle = $('handle'), panel = $('panel')
function setBar(visible) {
  if (!visible && (frame.hidden || document.body.dataset.result !== 'success')) return
  if (!visible) $('details').open = false
  bar.classList.toggle('collapsed', !visible)
  panel.inert = !visible
  handle.hidden = visible
}
handle.onpointerenter = e => { if (e.pointerType === 'mouse') setBar(true) }
handle.onclick = e => {
  setBar(true)
  if (e.detail === 0) bar.querySelector('summary').focus()
}
bar.onpointerleave = e => { if (e.pointerType === 'mouse') setBar(false) }
$('hide').onclick = () => setBar(false)
bar.onkeydown = e => {
  if (e.key === 'Escape') {
    setBar(false)
    if (!handle.hidden) handle.focus()
  }
}
let leases=0, opens=0, expires=0
function step(id, deadline) {
  $(id).classList.add('ok')
  if (id==='leased') {
    expires=deadline
    $('renewals').textContent=String(leases++)
    document.body.dataset.expires=String(deadline)
  }
  if (id==='opened') $('opens').textContent=String(++opens)
}
function fail(code) {
  setBar(true)
  $('hide').hidden=true
  $('status').textContent = `Connessione non riuscita · ${code}`
  document.body.dataset.result = code
}

async function connect({route, appOrigin}) {
  const saved = invite === null ? history.state : null
  const keys = saved ? saved.keys : await crypto.subtle.generateKey('Ed25519', false, ['sign', 'verify'])
  if (keys.privateKey.extractable || keys.privateKey.algorithm.name !== 'Ed25519') throw 'identity'
  const recipient = new Uint8Array(await crypto.subtle.exportKey('raw', keys.publicKey))
  const sign = async bytes => new Uint8Array(await crypto.subtle.sign('Ed25519', keys.privateKey, bytes))
  if (saved) {
    $('verified').textContent = 'Binding verificato'
    leases = 1 // The first lease after a reload is itself a renewal.
  }
  const relay = route.split('/p2p-circuit')[0]
  const allowed = new Set([route, relay, relay.split('/p2p/')[0]])
  const node = await createLibp2p({
    addresses: { listen: [] }, transports: [webSockets(), circuitRelayTransport()],
    connectionEncrypters: [noise()], streamMuxers: [yamux()], services: { identify: identify() },
    connectionGater: { denyDialMultiaddr: addr => !allowed.has(addr.toString()) }
  })
  let circuit
  async function open(signedRoute, protocol) {
    if (signedRoute !== route) throw Error('route')
    const signal = AbortSignal.timeout(15000)
    if (!circuit) {
      await node.dial(multiaddr(relay), { signal })
      step('relay')
      circuit = await node.dial(multiaddr(route), { signal })
      if (!circuit.remoteAddr.toString().includes('/p2p-circuit') || !route.endsWith('/p2p/' + circuit.remotePeer)) throw Error('peer')
      step('circuit')
    }
    const s = await circuit.newStream(protocol, { signal, runOnLimitedConnection: true })
    s.inactivityTimeout = 12000
    s.maxReadBufferLength = 512 * 1024
    const chunks = s[Symbol.asyncIterator]()
    const abort = () => s.abort(Error('stream timeout'))
    signal.addEventListener('abort',abort,{once:true})
    return {
      async read() {
        const { value, done } = await chunks.next()
        return done ? null : value.subarray()
      },
      async write(bytes) { if (!s.send(bytes)) await s.onDrain({ signal }) },
      finish() { signal.removeEventListener('abort',abort); void s.close({signal}).catch(()=>s.abort(Error('close'))) }
    }
  }
  window.addEventListener('pagehide',()=>void node.stop(),{once:true})
  let request
  try {
    const session = await window.tuboAccept(invite, open, step, recipient, sign, saved?.binding)
    // Store only the non-exportable key pair and the verified owner binding in
    // this controller history entry. Never cache an invite or an access lease.
    if (!saved) history.replaceState({keys, binding:session.binding}, '', '/')
    request = session.request
  }
  catch (e) { await node.stop(); throw e }
  finally { invite=null }

  let active=0
  const timeout=setTimeout(()=>fail('worker'),15000)
  window.addEventListener('message', async event => {
    if (event.source!==bridge.contentWindow || event.origin!==appOrigin) return
    if (event.data==='failed') {clearTimeout(timeout);return fail('worker')}
    if (event.data==='ready') {
      step('worker')
      frame.src=appOrigin+'/'
      return
    }
    const port=event.ports[0]
    if (!port) return
    const {method,path,type,body}=event.data
    if (active>=12 || !(body instanceof Uint8Array) || body.length>8192 || typeof path!=='string' || path.length>2048 || !['GET','POST'].includes(method)) {
      port.postMessage({error:true});port.close();return
    }
    active++
    try {
      const result=await request(method,path,type,body)
      port.postMessage(result,[result.bytes.buffer])
      if (path==='/' && result.status===200) {
        clearTimeout(timeout)
        frame.hidden=false
        $('hide').hidden=false
        $('home').hidden=false
        $('home').onclick=()=>{frame.src=appOrigin+'/'}
        $('stats').hidden=false
        $('status').textContent='Servizio privato'
        document.body.dataset.result='success'
        setBar(false)
      }
    } catch (e) {
      clearTimeout(timeout)
      port.postMessage({error:true})
      fail(typeof e==='string'?e:'transport')
    } finally { active--; port.close() }
  })
  bridge.src=appOrigin+'/_lab/bridge'
  setInterval(()=>{ $('ttl').textContent=String(Math.max(0,Math.ceil((expires-Date.now())/1000)))+' s' },250)
}
async function init() {
  const restoring = invite === null && !!history.state?.binding
  if (!restoring && (!invite || invite.length>8192)) return fail('invite')
  const go = new Go()
  const {instance}=await WebAssembly.instantiateStreaming(fetch('/tubo.wasm'),go.importObject)
  void go.run(instance)
  const lab=await (await fetch('/lab.json')).json()
  async function start() {
    button.disabled=true;button.hidden=true
    $('status').textContent=restoring ? 'Riconnessione in corso…' : 'Connessione in corso…'
    try { await connect(lab) } catch(e) { fail(typeof e==='string'?e:'transport') }
  }
  if (restoring) return start()
  button.disabled=false
  $('status').textContent='Invito monouso · identità della scheda'
  button.onclick=start
}
init().catch(()=>fail('startup'))
