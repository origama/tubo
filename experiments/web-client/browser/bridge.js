// Only request/response data crosses the origin boundary, never the lease or key.
const controller = document.documentElement.dataset.controller
navigator.serviceWorker.onmessage = event => {
  if (event.source !== navigator.serviceWorker.controller || !event.ports[0]) return
  parent.postMessage(event.data, controller, [event.ports[0], event.data.body.buffer])
}
async function start() {
  await navigator.serviceWorker.register('/sw.js')
  await navigator.serviceWorker.ready
  if (!navigator.serviceWorker.controller) {
    await new Promise(resolve => navigator.serviceWorker.addEventListener('controllerchange',resolve,{once:true}))
  }
  parent.postMessage('ready',controller)
}
start().catch(() => parent.postMessage('failed',controller))
