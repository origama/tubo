//go:build js && wasm

// The browser, not the launcher or relay, performs the Tubo exchanges.
package main

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall/js"
	"time"

	a "github.com/origama/tubo/internal/accesslease"
	wire "github.com/origama/tubo/internal/protocol"
)

type result struct {
	value js.Value
	err   error
}

func await(p js.Value) (js.Value, error) {
	ch := make(chan result, 1)
	yes := js.FuncOf(func(_ js.Value, args []js.Value) any { ch <- result{value: args[0]}; return nil })
	no := js.FuncOf(func(_ js.Value, _ []js.Value) any { ch <- result{err: errors.New("stream")}; return nil })
	defer yes.Release()
	defer no.Release()
	p.Call("then", yes, no)
	r := <-ch
	return r.value, r.err
}

// Adapt js-libp2p chunks to ordered bytes. Keep unread tails across OpenOK.
type stream struct {
	js.Value
	buf []byte
}

func (s *stream) Read(p []byte) (int, error) {
	if len(s.buf) == 0 {
		b, e := await(s.Call("read"))
		if e != nil {
			return 0, e
		}
		if b.IsNull() {
			return 0, io.EOF
		}
		n := b.Length()
		if n <= 0 || n > 512<<10 {
			return 0, errors.New("chunk")
		}
		s.buf = make([]byte, n)
		js.CopyBytesToGo(s.buf, b)
	}
	n := copy(p, s.buf)
	s.buf = s.buf[n:]
	return n, nil
}
func (s *stream) Write(p []byte) (int, error) {
	b := js.Global().Get("Uint8Array").New(len(p))
	js.CopyBytesToJS(b, p)
	if _, e := await(s.Call("write", b)); e != nil {
		return 0, e
	}
	return len(p), nil
}

type client struct {
	open, step, sign                      js.Value
	route, id, recipient, binding, issuer string
	epoch                                 uint64
	pub                                   ed25519.PublicKey
	mu                                    sync.Mutex
	lease                                 a.AccessLease
	encoded                               string
}

func (s *stream) close() { s.Call("finish") }
func (cl *client) dial(protocol string) (*stream, error) {
	ch, e := await(cl.open.Invoke(cl.route, protocol))
	if e != nil {
		return nil, e
	}
	return &stream{Value: ch}, nil
}

// Same wire bytes as accesslease.SignProof, but the private key stays in Web Crypto.
func (cl *client) proof(purpose string, parts ...string) (string, error) {
	message := []byte(purpose + "\x00" + strings.Join(parts, "\x00"))
	input := js.Global().Get("Uint8Array").New(len(message))
	js.CopyBytesToJS(input, message)
	out, err := await(cl.sign.Invoke(input))
	if err != nil || out.Length() != ed25519.SignatureSize {
		return "", errors.New("identity")
	}
	raw := make([]byte, ed25519.SignatureSize)
	js.CopyBytesToGo(raw, out)
	proof := base64.RawURLEncoding.EncodeToString(raw)
	if !a.VerifyProof(cl.pub, proof, purpose, parts...) {
		return "", errors.New("identity")
	}
	return proof, nil
}

func (cl *client) bind(encoded string) error {
	binding, err := a.DecodeOwnerBinding(encoded)
	if err != nil || binding.RedemptionProtocol != wire.ExactRedemptionID {
		return errors.New("binding")
	}
	if _, err = binding.VerifyOwnerAuthority(binding.AuthorityKey); err != nil {
		return errors.New("binding")
	}
	cl.binding, cl.id, cl.route = encoded, binding.PipeID, binding.RedemptionPeers
	cl.issuer, cl.epoch = binding.AuthorityKey, binding.Epoch
	return nil
}

func (cl *client) accept(token string) error {
	inv, e := a.DecodeInvite(token)
	id := inv.AudiencePipeID
	if e != nil || inv.Verify(time.Now(), id) != nil {
		return errors.New("invite")
	}
	if cl.bind(inv.Binding) != nil || cl.epoch != inv.AccessEpoch || cl.id != id || cl.issuer != inv.Issuer {
		return errors.New("invite")
	}
	cl.step.Invoke("verified")
	r, e := cl.dial(wire.ExactRedemptionID)
	if e != nil {
		return e
	}
	defer r.close()
	var c wire.ExactRedemptionChallenge
	if wire.WriteFrame(r, wire.ExactRedemptionRequest{Invite: token}) != nil || wire.ReadFrame(r, &c) != nil || c.Challenge == "" {
		return errors.New("challenge")
	}
	proof, e := cl.proof(a.RedeemProofPurpose, inv.JTI, id, c.Challenge)
	if e != nil {
		return e
	}
	var res wire.ExactRedemptionResponse
	if wire.WriteFrame(r, wire.ExactRedemptionProof{RecipientPublic: cl.recipient, ChallengeProof: proof}) != nil || wire.ReadFrame(r, &res) != nil || !res.OK {
		return errors.New("redemption")
	}
	return cl.install(res.AccessLease)
}
func (cl *client) install(encoded string) error {
	lease, e := a.Decode(encoded)
	key, keyErr := a.PublicFromString(cl.issuer)
	if e != nil || keyErr != nil || lease.AccessEpoch != cl.epoch || lease.Issuer != cl.issuer || lease.Verify(key, cl.recipient, cl.id, time.Now()) != nil || lease.JTI == cl.lease.JTI {
		return errors.New("lease")
	}
	cl.lease, cl.encoded = lease, encoded
	cl.step.Invoke("leased", lease.ExpiresAt.UnixMilli())
	return nil
}

// One renewal per burst. No invite, no automatic replay of HTTP requests.
func (cl *client) current() (string, error) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	// Allow for stream negotiation and transfer time on a WAN. No live renewal.
	if time.Until(cl.lease.ExpiresAt) > 5*time.Second {
		return cl.encoded, nil
	}
	r, e := cl.dial(wire.ExactRenewalID)
	if e != nil {
		return "", e
	}
	defer r.close()
	var c wire.ExactRenewalChallenge
	req := wire.ExactRenewalRequest{PipeID: cl.id, RecipientPublic: cl.recipient, OwnerBinding: cl.binding}
	if wire.WriteFrame(r, req) != nil || wire.ReadFrame(r, &c) != nil || c.Challenge == "" {
		return "", errors.New("renewal")
	}
	proof, e := cl.proof(a.RenewProofPurpose, cl.id, c.Challenge)
	if e != nil {
		return "", e
	}
	var res wire.ExactRenewalResponse
	if wire.WriteFrame(r, wire.ExactRenewalProof{ChallengeProof: proof}) != nil || wire.ReadFrame(r, &res) != nil || !res.OK {
		return "", errors.New("renewal")
	}
	if e = cl.install(res.AccessLease); e != nil {
		return "", e
	}
	return cl.encoded, nil
}
func (cl *client) fetch(req *http.Request) (any, error) {
	id, recipient := cl.id, cl.recipient
	encoded, e := cl.current()
	if e != nil {
		return nil, e
	}
	t, e := cl.dial(wire.TunnelID)
	if e != nil {
		return nil, e
	}
	defer t.close()
	var hello wire.ServerHello
	if wire.WriteFrame(t, wire.ClientHello{Version: "2.0", ClientPublic: recipient, Capabilities: []string{}}) != nil || wire.ReadFrame(t, &hello) != nil || hello.Version != "2.0" || hello.PipeID != id || hello.Challenge == "" {
		return "", errors.New("hello")
	}
	var ok wire.OpenResult
	proof, e := cl.proof(a.OpenProofPurpose, hello.Challenge, id)
	if e != nil {
		return nil, e
	}
	request := wire.OpenPipe{PipeID: id, ChallengeProof: proof, AccessLease: encoded, VisitedPipeIDs: []string{}, HopLimit: 1}
	if wire.WriteFrame(t, request) != nil || wire.ReadFrame(t, &ok) != nil || !ok.OK || ok.Protocol != "2.0" || ok.SessionID == "" {
		return "", errors.New("open")
	}
	cl.step.Invoke("opened")
	if req.Write(t) != nil {
		return nil, errors.New("request")
	}
	resp, e := http.ReadResponse(bufio.NewReader(io.LimitReader(t, (2<<20)+(32<<10))), req)
	if e != nil {
		return "", errors.New("http")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 600 || resp.Header.Get("Content-Encoding") != "" {
		return nil, errors.New("status")
	}
	body, e := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if e != nil || len(body) > 2<<20 {
		return nil, errors.New("body")
	}
	out := js.Global().Get("Uint8Array").New(len(body))
	js.CopyBytesToJS(out, body)
	return map[string]any{"status": resp.StatusCode, "type": resp.Header.Get("Content-Type"), "bytes": out}, nil
}

func (cl *client) request(args []js.Value) (any, error) {
	method, path, typ, b := args[0].String(), args[1].String(), args[2].String(), args[3]
	if len(path) > 2048 || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || b.Length() > 8192 || (method != "GET" && method != "POST") {
		return nil, errors.New("input")
	}
	u, e := url.ParseRequestURI(path)
	if e != nil || u.IsAbs() || u.Host != "" {
		return nil, errors.New("path")
	}
	body := make([]byte, b.Length())
	js.CopyBytesToGo(body, b)
	req, e := http.NewRequest(method, "http://postcard.invalid"+path, bytes.NewReader(body))
	if e != nil {
		return nil, errors.New("input")
	}
	req.Close = true
	if method == "POST" {
		if typ != "application/json" {
			return nil, errors.New("type")
		}
		req.Header.Set("Content-Type", typ)
	}
	return cl.fetch(req)
}
func async(fn func([]js.Value) (any, error)) js.Func {
	return js.FuncOf(func(_ js.Value, args []js.Value) any {
		run := js.FuncOf(func(_ js.Value, cb []js.Value) any {
			go func() {
				v, e := fn(args)
				if e != nil {
					cb[1].Invoke(e.Error())
					return
				}
				cb[0].Invoke(v)
			}()
			return nil
		})
		defer run.Release()
		return js.Global().Get("Promise").New(run)
	})
}
func main() {
	js.Global().Set("tuboAccept", async(func(args []js.Value) (any, error) {
		if len(args) != 6 || args[3].Length() != ed25519.PublicKeySize {
			return nil, errors.New("identity")
		}
		pub := make(ed25519.PublicKey, ed25519.PublicKeySize)
		js.CopyBytesToGo(pub, args[3])
		cl := &client{open: args[1], step: args[2], sign: args[4], pub: pub, recipient: a.PublicString(pub)}
		if args[0].IsNull() {
			// A saved binding is not authorization. Prove possession again and
			// obtain a fresh lease before enabling any service requests.
			if err := cl.bind(args[5].String()); err != nil {
				return nil, err
			}
			cl.step.Invoke("verified")
			if _, err := cl.current(); err != nil {
				return nil, err
			}
		} else if err := cl.accept(args[0].String()); err != nil {
			return nil, err
		}
		return map[string]any{"request": async(cl.request).Value, "binding": cl.binding}, nil
	}))
	select {}
}
