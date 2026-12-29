# Tubo Web Client — experimental checkpoint

**Not a product feature or deployment recipe.** This is a runnable record of an experiment: can a browser redeem a Tubo invite and use a private HTTP application without a native `tubo connect` or an HTTP gateway? Yes, for the bounded cases below. No CLI flag, production relay, bootstrap bundle, public website, persistent schema or wire protocol changes are proposed here. No agent or production binary should depend on this directory.

## Run from a clean checkout

Use a full Git clone, Bash, Go with toolchain selection enabled, Node 24 LTS, npm and Chromium. Run one command at a time; they share build outputs. Initial dependency and browser downloads require network access. No production identity, DNS, relay, credentials or SSH access is needed for the local scenario.

```sh
cd experiments/web-client
npm ci --ignore-scripts
npx playwright install chromium    # or set CHROMIUM_PATH to a compatible executable
npm test                          # isolated local browser test, waits for real expiries
npm run demo                      # interactive, local only
```

The `go.mod` here is a boundary so the main module's `go test ./...` and `go build ./...` exclude the experiment. [build.sh](build.sh) uses `git archive` to extract **`8180899bc6e7fc25e77eb85fa175d5e6c44af225`** (the original v0.13.0 baseline) into a disposable private directory. It copies only the lab glue into that tree to use internal packages and removes it on exit. A shallow checkout lacking that commit must fetch history. This is a historical compatibility test, **not a test of the current CLI or current production dependency set**. Running the build must not modify the parent checkout's `cmd`, `internal`, `go.mod` or `go.sum`.

### Interactive walkthrough

1. In the disposable Chromium window, click **Apri la pagina** within five minutes. The link uses an invite in the fragment; the page removes it before the click. If reloaded before acceptance, restart the demo. Never log the link or enable browser traces with real credentials.
2. The application fills the window. Resize it. Move to the three-pixel line at the top center or use Tab and Enter to show Tubo's controls. Move away or press Escape to hide them. **tubo ▾** shows tunnel counters and lease lifetime.
3. Send a message, open **Galleria**, return to **Panoramica**. The message is held in RAM by the private service. **Report** loads the unmodified Playwright HTML report viewer. Its two sample tests check offline assets; they are not the end-to-end test evidence.
4. **↻ Panoramica** reloads only the application. Wait until the lease expires and click **Aggiorna** to trigger renewal. F5 / Cmd-R reloads the whole controller, obtains a new lease and returns to the application home, not the previous subpage. No in-flight stream or unsent form is restored.
5. Close the tab to end the session. The lab has a ten-minute lifetime. Use disposable browser profiles only.

### Optional remote fixture

Only on an **authorized, isolated Linux amd64 test host** with a preverified `oripi` SSH alias, strict host checking, noninteractive authentication, local forwarding, `timeout`, and executable private temporary storage:

```sh
npm run test:oripi
npm run demo:oripi
```

These commands transfer and execute a temporary lab binary via SSH. They do not install or replace Tubo. The relay and owner are distinct libp2p hosts in that process. Only the **WSS listener of the test relay** is forwarded over SSH, loopback to loopback. The HTTP service is not forwarded. A local port conflict requires a fresh run. Temporary state, SQLite and keys are isolated; normal shutdown closes stdin and removes the temporary directory. This is not the repository's three-machine gate, a test of public WSS, or proof of NAT traversal.

## Path through the system

```text
Chromium, controller origin A: js-libp2p, Go/WASM, Web Crypto
  ├─ separate origin B: hidden bridge + sandboxed application iframe
  │    Service Worker → per-request MessageChannel → controller
  └─ one WSS connection → Go Circuit Relay v2 → Noise circuit to owner
       ├─ /tubo/exact-redemption/1  one-time invite + possession proof
       ├─ /tubo/exact-renewal/1     accepted identity + fresh challenge
       └─ /tubo/tunnel/2.0          lease + proof → OpenOK → HTTP/1.1
```

- [check.mjs](check.mjs) owns process lifetime, transfers the initial invite to Chromium and trusts only the ephemeral WSS test certificate's SPKI via a Chromium exception. [hosts.mjs](hosts.mjs) serves the controller, allowed route, bridge and worker on two loopback ports. Neither server serves the target content or proxies its HTTP requests.
- [browser/client.js](browser/client.js) checks the signed route against the lab allowlist and opens a WSS connection to the relay, then a Noise circuit to the owner. The controller owns the connection across iframe navigations. [browser/sw.js](browser/sw.js) intercepts app requests and rediscovers [bridge.js](browser/bridge.js) after worker suspension. The parent checks the bridge's origin and window; it sends back HTTP data, not credentials.
- [browser/main.go](browser/main.go) uses Tubo's bounded framing, invitation and lease verification. A new Yamux stream and proof are required for every HTTP open. No target bytes before OpenOK; no replay of application requests. Lease lifetime is 15 seconds in this experiment. Renewal is serialized and requested on demand with five seconds of margin. This is not mid-stream renewal or session resume.
- Only the signed owner binding and Web Crypto Ed25519 key pair (non-exportable private key) are kept in the controller's `history.state` after acceptance. The invite and lease are not saved there. Reload verifies the binding and obtains fresh authorization with proof of possession. This is **not** a secure persistent keystore: history can be serialized and same-origin code could use the key for signing.
- [lab/main.go](lab/main.go) creates the two peers, relay reservation, authority, and loopback fixture. [lab/adapter.go](lab/adapter.go) installs real Tubo receiving handlers in the temporary snapshot. The relay uses test limits of 16 MiB and ten minutes; don't infer production limits. [lab/site.go](lab/site.go) and [lab/site/](lab/site/) implement a normal multipage application with no Tubo API in its JavaScript.

## What to check when resuming

[exercise.mjs](exercise.mjs) plus the launcher test these behaviors:

- A damaged signature fails before WSS; another recipient cannot redeem the same invite. The browser must see the private server's random marker. No fallback to a public HTTP origin.
- Real browser resize, overlay auto-hide, keyboard access and cross-origin separation. CSS, JS, SVG, document navigation, a Unicode JSON POST and later GET, three concurrently executing HTTP sample handlers, and navigation inside the Playwright report SPA.
- Two actual expiries with one renewal per burst; one WSS connection until controller reload. Reload must establish a fresh circuit and lease, not repeat the POST. Remote 404 stays 404.
- After revocation and expiry, renewal fails (the worker returns 502), including on controller reload. The count of target accepts must equal authorized opens. Generated screenshots (`local*.png` or `oripi*.png`) and build artifacts are intentionally untracked.

The original two-host lab and local runs each observed **54 authorized HTTP streams**, three concurrent sample handlers and no extra target dial. That's behavior evidence, not a throughput benchmark. A previous short-lease configuration saw a remote 502 during the large report transfer; increasing the margin and buffers allowed the run to pass but did not isolate a single cause. The stock libp2p relay's small default transfer cap is not the limit of Tubo's managed relay.

## Boundaries and next experiment

This fixture trusts its application content. It supports GET and JSON POST only, up to 8 KiB request bodies (2 KiB for messages), 2 MiB uncompressed buffered responses, 12 simultaneous requests, selected headers and a lab CSP. Two ports isolate origins, **not cookies by domain**. The app and bridge share an origin. No arbitrary-site security claim, cookie login, generic redirects, app WebSockets, streaming, large downloads, mobile compatibility, interrupted circuit recovery or durable browser identity. The page supplying client code remains trusted even with end-to-end Noise.

Before product integration, run a separate, reviewed experiment:

1. Validate this client against the current CLI owner, not an in-process test adapter. A CLI-produced exact invite must work unchanged for native and browser recipients on separate redemptions. Preserve owner, relay and Pipe identity; no trust decisions from DNS or hostnames alone.
2. Prove L1 TCP and WSS on one isolated relay identity with valid TLS, limits and an authenticated browser-compatible route. Decide whether the route is signed in the owner locator or resolved through a verified provider. No arbitrary address rewriting, new invite type or authorization bypass.
3. Threat-model static client distribution, per-share origin isolation, bridge/worker capabilities, link secrecy, revocation and browser key lifecycle. Test an independent browser on another network **without** SSH, a browser certificate exception or a launcher providing trust material. Include Safari/iOS and Chrome/Android.
4. Only then consider CLI link/QR presentation, pinned web releases, operational costs and deployment. File sharing, resumable transfers, direct WebRTC and a native mobile bridge are separate consumer experiments. None is a P0 or A1 prerequisite.
