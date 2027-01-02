# Android LTE and hotspot: direct vs relayed Sessions (2027-01-02)

**Same LTE radio, different IPv4 uplinks.** In all three trials against the same external publisher, the laptop used a direct connection after its first relayed request. The phone stayed on the relay. All 42 requests succeeded. Relay fallback worked; the cause of the failed direct connections remains open.

This field report covers new, authorized exact-Pipe Sessions. It is not a release gate, a phase advancement or a test of live Session migration ([#3](https://github.com/origama/tubo/issues/3)).

## What differed on the network

| Client | Route to the public relay and publisher | IPv4 on the phone's cellular interface |
|---|---|---|
| `macb` (Darwin/arm64) | Wi-Fi via the Redmi hotspot; Android reported a separate tethering upstream (DUN, `isDunRequired=true`) | Globally addressed on the tethering uplink, not on the laptop itself |
| Redmi Note 12 Pro+ 5G (Android 14/arm64) | The Android shell's routes to both destinations used the same non-tethering cellular interface | Shared address space `100.64.0.0/10` (RFC 6598), consistent with carrier-grade NAT (CGNAT) |

Before and after each trial, the Mac routed both public destinations through the phone and the phone reported LTE. The management SSH route was not the data path. After the trials, comparing Android's `ip -4 route get` results, interface addresses and `dumpsys tethering` current upstream exposed the split. These checks did not establish the public source address of every flow, the carrier's mapping/filtering policy or the network selected by an installed app's UID.

## Results

| Client | Verified GETs | Direct Sessions | Relayed Sessions | Successful / attempted DCUtR punches | Median GET time, requests 2–7 |
|---|---:|---:|---:|---:|---:|
| `macb` | 21/21 | 18 | 3 | 3/3 | 321.5 ms |
| Redmi | 21/21 | 0 | 21 | 0/9 | 1,098 ms |

- Two trials started both clients together. In the third, the Redmi started 25 seconds before `macb`. **Every trial** produced the same sequence: `macb` relayed once then direct six times; Redmi relayed seven times. Starting together was not necessary to reproduce the difference. Interrupted preliminary runs are excluded.
- Both clients registered the Direct Connection Upgrade through Relay (DCUtR) handler. Per trial, `macb` reported one successful punch; Redmi reported three failed attempts. Counts are client-side only, not the sum of both peers' events.
- TCP samples showed both clients trying the same publisher port using their respective listener/relay source ports. The Mac reached `ESTABLISHED`; the Redmi was observed in `SYN-SENT`. These samples cannot tell whether a NAT, firewall or endpoint prevented the handshake.
- `oripi` received 14 fixture requests per trial and recorded **6 direct + 8 relayed** Sessions, matching the sum of client records. The counted rows at both ends had nonzero bytes in both directions and equal initial and current paths. These are aggregate checks, not a per-ID byte reconciliation. A relay connection, handler readiness or punch event alone does not identify a payload's path.
- Timings cover the HTTP request through body validation, not `Node.Connect` or network RTT. Each median pools 18 requests, excluding the first request from **both** clients in each trial. Different devices and uplinks prevent attributing the timing difference to the relay alone.

## How to repeat the comparison

Campaign `compare-20270102T122401Z-95360`, 12:24–12:31 UTC. Temporary SDK probes used the same `feat/embeddable-sdk` working tree based on `28a90e6`, **including uncommitted** mobile recovery, path diagnostics and lease-refresh changes. Go 1.26.12, go-libp2p v0.49.0, default TCP and QUIC listeners. The probe was not a checked-in harness scenario; the base commit alone does not reconstruct the tested build.

1. Obtain approval and follow the [three-machine isolation rules](../runbooks/THREE_MACHINE_E2E.md): `TUBO_E2E_CONFIRM=three-machine`, a fresh explicit `TUBO_E2E_RUN_ID`, verified SSH host key, private temporary directories and bounded processes. Verify the device and the data routes. Record only route classes and interface equality, not addresses, identifiers or raw system dumps.
2. Use fresh SDK homes, identities and ephemeral ports for each trial. On `oripi` (Linux/amd64), `Attach` a synthetic loopback HTTP service and `Share` two distinct one-time invites. Pass one per client through private pipes to `Connect`. Use the verified public bootstrap (`relay.tubo.click`), not a replacement relay. Keep relay identity checks and receiving Access Lease enforcement intact.
3. Run a standalone Android executable over USB/ADB, not an APK. This build used `anet.InterfaceAddrs` in a build-local copy of go-multiaddr v0.16.1 and supplied the Mac-resolved IPv4 answer for the relay hostname only. See [Android build and diagnostic caveats](../reference/EMBEDDING.md#direct-connectivity-and-android-recovery).
4. Per client, keep one SDK connection handle. Schedule seven `GET /check` requests at 0, 4, 10, 17, 25, 34 and 45 seconds after `Connect`, disabling HTTP keep-alives so each opens a new Session. Require HTTP 200, an echoed fresh challenge and the exact 4,096-byte synthetic body. Run two trials with simultaneous starts and one with the phone first as above.
5. Compare filtered client `reachability path=` and `punch_*` events with origin request counts and read-only `sessions` aggregates (`initial_transport_path`, `current_transport_path`, `bytes_in`, `bytes_out`) on both ends. Recheck routes. Stop only test processes and verify removal of the exact run directories. Cleanup was confirmed on all three hosts; no existing service or network configuration was changed.

## IPv6 follow-up: dual-stack publisher, LTE phone

**IPv6 did not provide a direct path on this LTE configuration.** This was a separate Redmi-only trial (`ipv6-20270102T124742Z-23169`, 12:53–12:54 UTC), not part of the 42 requests above.

1. On `oripi`, verify a global IPv6 address and default route. For the isolated publisher only, extend `sdk.Config.ListenAddrs` with TCP and QUIC on that IPv6 address, retaining IPv4 and the verified relay. Verify the process owns the ephemeral TCP6 and UDP6 sockets. The phone retained the default listeners and normal Android network selection.
2. Check the route to **that publisher address**, not just whether any interface has IPv6. Android's active, unrestricted `INTERNET` network had only an IPv4 default route. The global IPv6 address and IPv6 default route belonged to a restricted `IMS` network for carrier telephony. The tethering (`DUN`) network was IPv4-only. No network was forced or reconfigured.
3. Both `ip -6 route get` and `ping6` reported `Network is unreachable`. Before and after the seven GETs, the standalone Go client tried `tcp6` and `udp6` against the publisher's verified ports. All four socket attempts returned `ENETUNREACH` locally. UDP connect tests route selection, not QUIC delivery.
4. A temporary tracing-only build overlay classified remote address families in libp2p `StartHolePunch` events without logging addresses. The phone received IPv4, TCP6 and QUIC-v1 over IPv6 candidates in **all three** attempts; the publisher received only IPv4 candidates. All three punches failed. The fixture received **7/7** valid requests; both endpoints recorded **0 direct, 7 relayed** Sessions with bidirectional bytes. Cleanup was verified on the phone and publisher.

The local routing failure explains why the phone could not use the publisher's IPv6 candidates. It does not explain the IPv4 punch failures or test IPv6 performance on a working dual-stack network. Receiving candidates does not prove libp2p dialed each of them.

### APN check: configured protocol vs assigned connectivity

A read-only check on the same LTE connection found `IPV4V6` in both the preferred APN and the connected default data profile. The APN matched the operator's published Android setting. IPv6 was enabled on the active Internet interface, but it had no global IPv6 address or IPv6 default route. Setting the APN to dual stack again would not change that configuration. This observation applies to this connection, not all subscriptions or networks. No APN, SIM or tethering settings were changed.

## IPv4 follow-up: one-sided dial vs coordinated hole punching

**Neither client could initiate a direct connection to the test ports on its own. With DCUtR, the Mac reached the same TCP listener in both controls.** These were transport probes, not Pipe opens or HTTP Sessions. Do not add the counts to the SDK results above.

Four rounds per client across three sets of temporary public IPv4 listeners on `oripi` (13:14–13:22 UTC): `direct4-20270102T130915Z-46148` ran twice on one set; `direct4ctl-20270102T131559Z-55334` and `direct4ctl-20270102T131931Z-59952` each used a fresh set. The Redmi remained on LTE with shared IPv4; the Mac used its separate tethering uplink. Local controls on all three machines passed.

| Direct-only transport | Source port variants | Redmi successes | Mac successes |
|---|---|---:|---:|
| Ordinary TCP, fixed request/reply | Fresh, listener, listener already connected to the verified relay | 0/12 | 0/12 |
| libp2p TCP, authenticated peer and ping | Reuse disabled, listener, listener already connected to the verified relay | 0/12 | 0/12 |
| QUIC over UDP, pinned test certificate | Fresh | 0/4 | 0/4 |
| libp2p QUIC-v1, authenticated peer and ping | QUIC listener | 0/4 | 0/4 |

Each variant ran four times per client. Clients targeted only the probe's public addresses, without a circuit or DCUtR to the target. The separate relay connection in the busy-port variants stayed up. All 64 attempts timed out. TCP samples showed `SYN-SENT` for all three source-port cases. Neither receiver accepts nor inbound SYN/UDP counters registered these attempts. Changing the source port alone did not restore connectivity.

### Positive control on the same ports

In the last two campaigns, only **after** the direct-only trials, the same `oripi` peer reserved a circuit from its existing TCP listener. Fresh clients connected by circuit and allowed libp2p to coordinate DCUtR. Each opened separate ping streams at 0, 5, 11, 18 and 25 seconds. The second campaign reversed client order.

| Client | Successful punches | Successful direct pings | Successful relayed pings | Failed pings |
|---|---:|---:|---:|---:|
| `macb` | 2/2 | 8 | 2 | 0 |
| Redmi | 0/6 | 0 | 9 | 1 |

The Mac's first ping in each trial used the relay; all later pings used the original public TCP port. Median successful direct ping: 74 ms. On the Redmi the median successful relayed ping was 358 ms. Its final relayed ping in the second control failed after 3 seconds; the probe did not establish why. The last run also counted paths at the publisher's ping handler: one relayed and four direct for the Mac; four relayed and no direct for the Redmi. Process exit alone would have missed the failed ping.

Counters covered only the temporary listeners, excluding relay traffic during punching. In the final run, immediate-mode counters detected local TCP and UDP control traffic and the external TCP relay handshake. During DCUtR they saw TCP SYN-bearing packets in both directions for the Mac, but only outbound attempts for the Redmi. No packet payloads were retained. All three campaigns removed their temporary run state; no firewall or network settings changed.

**Interpretation:** a public address alone did not establish inbound reachability. The results do not justify disabling TCP port reuse or concluding that QUIC never works.

### Read-only firewall check (2027-01-02, 14:27 UTC)

- **Host:** IPv4 `INPUT` accepted traffic with no input rules. The `FORWARD` drop policy does not govern sockets bound on the host. UFW was inactive at runtime; no destination translation or redirect covered the test range.
- **Cloud:** the enabled [stateful firewall](https://techdocs.akamai.com/cloud-computing/docs/cloud-firewall) attached to the verified public IPv4 interface defaulted to dropping new inbound traffic and accepting outbound traffic. Across the host's ephemeral port range (32768–60999), only one TCP port was allowed inbound and no UDP ports were allowed. The policy was shared; no changes were made.
- **Limit:** the probes requested ephemeral ports and did not retain their numbers. The policy can account for missing unsolicited traffic, but the exact TCP rule match cannot be reconstructed. A coordinated outbound attempt can create state for return traffic. Neither the policy snapshot nor the successful Mac punches establish why the phone's punches failed.

The existing TCP exception matched the [distributed runbook's test port](../runbooks/THREE_MACHINE_E2E.md#preflight). It had no listener at inspection time. This is a port on `oripi`, not the production relay on a different host.

## Fixed TCP port experiment (14:44–14:51 UTC)

**The Redmi reached the external publisher directly from LTE in all three SDK trials when the publisher listened on the permitted TCP port.** The phone's shared IPv4, the tethering uplink, the relay and both firewalls were unchanged. This is a separate experiment from the earlier 42 GETs with default listeners.

### Paired transport comparison

Campaign `fixed4-20270102T144048Z-33600` first verified TCP 44001 was unused. It bound two temporary TCP-only libp2p peers on the same public IPv4 address: one on 44001, the other on an OS-assigned port in the checked range, verified distinct from 44001. No target circuit or DCUtR was available in this phase. Each client tried both ports in parallel, twice, with fresh source ports, listener reuse and reuse of a port already connected to the verified relay.

| Direct-only check | Redmi: 44001 / control | Mac: 44001 / control |
|---|---:|---:|
| TCP handshake only | 6/6 vs 0/6 | 6/6 vs 0/6 |
| Authenticated libp2p TCP ping | 6/6 vs 0/6 | 6/6 vs 0/6 |

All 24 control attempts timed out. The receiver counted 24 initial SYNs and 12 ping streams on 44001, none on the control port. Source port reuse worked in all tested cases on the allowed port. This comparison isolates inbound reachability much better than comparing the two devices alone. It does not test UDP.

### Authorized SDK traffic

After closing both transport listeners, the campaign ran one SDK trial. `fixed4-20270102T144700Z-41068` ran two more with identical binaries. Each trial used fresh homes, identities and private invites. Set only the publisher's `sdk.Config.ListenAddrs` to `/ip4/<publisher-public-ip>/tcp/44001`; verify the publisher owns that listener. Keep the synthetic HTTP service on loopback, client defaults, signed bootstrap, receiving Access Lease checks and the seven independent GETs per client described above. The public port belongs to the P2P host, not the HTTP service.

| Client | Client-reported successful punches | Relayed Sessions | Direct Sessions | Verified GETs |
|---|---:|---:|---:|---:|
| Redmi | 3/3 | 6 | 15 | 21/21 |
| `macb` | 3/3 | 4 | 17 | 20/21 |

- On the Redmi, requests 1–2 used the relay and 3–7 used direct Sessions in **every trial**. Median direct GET time was 232 ms (15 samples; range 200–5,593 ms). Two additional client protocol-error events did not prevent direct traffic. This was the standalone probe, not an installed APK.
- On the Mac, the first direct Session of trial 3 (GET 3) failed HTTP validation after 9,661 ms. The next four direct GETs succeeded. The fixture counted 14, 14 and 13 requests. Both endpoints recorded 10 direct Sessions in trial 3 but only 9 with bidirectional bytes. The second campaign returned nonzero; the failure cause was not captured. A successful punch is not a successful request.
- The controls show the phone can connect through its current carrier NAT to a reachable TCP listener. They do not demonstrate traversal between two independently NATed hosts, migration of existing Sessions or that a fixed port alone helps without an inbound route. No production configuration changed. Cleanup verified both remote roots absent, no remaining test listener and deletion of the temporary client homes.

## What to check next

A separate installed-app check against a Mac **on the same hotspot** yielded 7/7 direct Sessions. That demonstrates local direct connectivity, not public NAT traversal. Conversely, the external relay-only result reproduced without an app, but a shell process does not reproduce Android's app sandbox. Distinguish failure to register DCUtR (e.g. restricted interface enumeration) from the ready-but-failed punches measured here. Relay redial and lease renewal are [separate recovery checks](ARCHITECTURE_ACCEPTANCE.md#mobile-relay-recovery--supported-path-correction-not-phase-advancement).

Repeat with the same external fixture on an operator-supported data network or Wi-Fi where the phone's unrestricted `INTERNET` network has working IPv6. Verify the route from the sandboxed app, then confirm both the address family and the actual path of each new authorized stream. Do not bind to the restricted IMS network or assume an app can select DUN. Retain relay fallback regardless of address family.
