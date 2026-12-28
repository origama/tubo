'use strict';

// Illustrations only. No networking, credential input or local storage.
const simulator = document.querySelector('#simulator');
const illustrations = {
  invite: {
    signal: 'INVITE',
    result: 'tubo share pipe/origin',
    explanation: 'The owner creates a one-time invite for this Pipe. Send it privately. No one has opened the API yet.'
  },
  redeem: {
    signal: 'READY',
    result: 'Listening on 127.0.0.1:9000',
    explanation: 'The recipient redeems the invite, saves the relationship and gets a lease. The local port is ready; no application request has been made.'
  },
  request: {
    signal: 'ENCRYPTED',
    result: 'GET / → 200 OK',
    explanation: 'The owner checks the lease before opening the API. In this example the encrypted stream goes directly between peers.',
    viaRelay: 'The same lease check applies. The relay carries encrypted bytes between the peers. It cannot grant access or read the HTTP response.'
  },
  revoke: {
    signal: 'DENIED',
    result: 'New connection → authorization denied',
    explanation: 'The owner revokes Pipe access. The old lease can no longer open a connection. An existing stream may continue until lease expiry.',
    viaRelay: 'A relay cannot bypass revocation. The owner rejects new connections using the old lease, even when the relay is reachable.'
  }
};

function illustrate(step, route) {
  simulator.dataset.step = step;
  simulator.dataset.route = route;
  for (const button of simulator.querySelectorAll('button')) {
    const selected = button.dataset.step === step || button.dataset.route === route;
    button.setAttribute('aria-pressed', String(selected));
  }
  const state = illustrations[step];
  simulator.querySelector('#signal').textContent = state.signal;
  simulator.querySelector('#result').textContent = state.result;
  simulator.querySelector('#explanation').textContent = route === 'relay' && state.viaRelay ? state.viaRelay : state.explanation;
}

for (const button of simulator.querySelectorAll('[data-step]')) {
  button.addEventListener('click', () => illustrate(button.dataset.step, simulator.dataset.route));
}
for (const button of simulator.querySelectorAll('[data-route]')) {
  button.addEventListener('click', () => illustrate(simulator.dataset.step, button.dataset.route));
}
document.documentElement.classList.add('js');

// The only clipboard operation is writing a static command on an explicit click.
for (const block of document.querySelectorAll('.command')) {
  const code = block.querySelector('code');
  const button = document.createElement('button');
  button.className = 'copy';
  button.type = 'button';
  button.textContent = 'Copy';
  button.setAttribute('aria-live', 'polite');
  let reset;
  button.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(code.textContent);
      button.textContent = 'Copied';
    } catch {
      const range = document.createRange();
      range.selectNodeContents(code);
      const selection = window.getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
      button.textContent = 'Select & copy';
    }
    clearTimeout(reset);
    reset = setTimeout(() => { button.textContent = 'Copy'; }, 2200);
  });
  block.append(button);
}
