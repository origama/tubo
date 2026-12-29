const $ = id => document.getElementById(id)
async function api(path,options) {
  const response=await fetch('/api/'+path,options)
  if (!response.ok) throw Error('HTTP '+response.status)
  return response.json()
}
async function refresh() {
  $('refresh').disabled=true
  try {
    const [status,...samples]=await Promise.all([api('status'),...[1,2,3].map(i=>api('sample?slot='+i))])
    $('host').textContent=status.host
    $('stamp').textContent=status.stamp
    $('time').textContent=status.time
    $('count').textContent=status.requests
    $('samples').textContent=samples.filter((s,i)=>s.slot===String(i+1)&&s.stamp===status.stamp).length+' / 3'
    $('last').textContent=status.message?'Sul server: '+status.message:''
  } catch { $('last').textContent='Servizio non disponibile' }
  finally { $('refresh').disabled=false }
}
$('refresh').onclick=refresh
document.querySelector('form').onsubmit=async e=>{
  e.preventDefault()
  try {
    const reply=await api('messages',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({text:$('note').value})})
    $('last').textContent='Salvato: '+reply.text
    $('note').value=''
  } catch { $('last').textContent='Invio non riuscito' }
}
refresh()
