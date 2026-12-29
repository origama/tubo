package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ws "github.com/libp2p/go-libp2p/p2p/transport/websocket"
	ma "github.com/multiformats/go-multiaddr"
	a "github.com/origama/tubo/internal/accesslease"
	"github.com/origama/tubo/internal/exactauthority"
	wire "github.com/origama/tubo/internal/protocol"
	"github.com/origama/tubo/internal/runtime"
	"github.com/origama/tubo/internal/store"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}
func must[T any](v T, e error) T { check(e); return v }
func identity() (ed25519.PublicKey, ed25519.PrivateKey) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	check(err)
	return pub, priv
}
func event(v any) { check(json.NewEncoder(os.Stdout).Encode(v)) }

// Trust only this short-lived certificate in a disposable Chromium profile.
func certificate() (*tls.Config, string) {
	key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	pub := &key.PublicKey
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(20 * time.Minute), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	der := must(x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key))
	pin := sha256.Sum256(must(x509.MarshalPKIXPublicKey(pub)))
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}, base64.StdEncoding.EncodeToString(pin[:])
}

func main() {
	if must(os.Stdout.Stat()).Mode()&os.ModeCharDevice != 0 {
		panic("start through check.mjs: stdout carries a secret")
	}
	home := must(os.MkdirTemp("", "tubo-browser-"))
	defer os.RemoveAll(home)
	check(os.Setenv("TUBO_HOME", home))
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx, stop := context.WithTimeout(ctx, 10*time.Minute)
	defer stop()
	state := must(store.Open(ctx))
	defer state.Close()
	conf, pin := certificate()
	r := must(libp2p.New(libp2p.Transport(tcp.NewTCPTransport), libp2p.Transport(ws.New, ws.WithTLSConfig(conf)), libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/tcp/0/tls/ws"), libp2p.DisableRelay()))
	defer r.Close()
	relayService := must(relay.New(r, relay.WithLimit(&relay.RelayLimit{Duration: 10 * time.Minute, Data: 16 << 20}), relay.WithReservationAddressFilter(func(addr ma.Multiaddr) bool { return strings.HasPrefix(addr.String(), "/ip4/127.0.0.1/") })))
	defer relayService.Close()
	var local, browser ma.Multiaddr
	for _, addr := range r.Addrs() {
		if strings.HasSuffix(addr.String(), "/ws") || strings.HasSuffix(addr.String(), "/wss") {
			browser = addr
		} else {
			local = addr
		}
	}
	if browser == nil || local == nil {
		panic("missing lab transport")
	}
	owner := must(libp2p.New(libp2p.NoListenAddrs, libp2p.EnableRelay()))
	defer owner.Close()
	must(client.Reserve(ctx, owner, peer.AddrInfo{ID: r.ID(), Addrs: []ma.Multiaddr{local}}))
	route := fmt.Sprintf("%s/p2p/%s/p2p-circuit/p2p/%s", browser, r.ID(), owner.ID())
	pub, key := identity()
	pipe := a.PipeIDFromOwner(pub)
	flow := exactauthority.LocalOwnerWorkflow{KeyPath: must(exactauthority.KeyPath(state.SecretPath(), pipe)), PipeID: pipe, RedemptionPeers: route, RedemptionProtocol: wire.ExactRedemptionID}
	auth := must(flow.Provision(key))
	invite := must(a.EncodeInvite(must(a.NewExactInvite(auth.Private, auth.Binding, pipe, time.Now().UTC(), 5*time.Minute, 0))))
	marker := make([]byte, 10)
	must(rand.Read(marker))
	stamp := fmt.Sprintf("%X", marker)
	label := "loopback"
	if len(os.Args) == 2 && os.Args[1] == "oripi" {
		label = "oripi"
	}
	// Only the local test harness can revoke access, never an HTTP request.
	go func() {
		defer cancel()
		lines := bufio.NewScanner(os.Stdin)
		for lines.Scan() {
			if lines.Text() == "revoke" {
				if state.Revoke(ctx, pipe, "pipe-access", pipe, 1) != nil {
					return
				}
				event(map[string]bool{"revoked": true})
			}
		}
	}()
	listener := must(net.Listen("tcp4", "127.0.0.1:0"))
	server := &http.Server{ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, MaxHeaderBytes: 8192, ConnState: func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			event(map[string]bool{"dial": true})
		}
	}, Handler: privateSite(label, stamp)}
	defer server.Close()
	go server.Serve(listener)
	closeRuntime := must(runtime.InstallBrowserLab(ctx, owner, state, pipe, "http://"+listener.Addr().String()))
	defer closeRuntime()
	event(map[string]string{"invite": invite, "route": route, "pin": pin, "stamp": stamp, "port": must(browser.ValueForProtocol(ma.P_TCP))})
	<-ctx.Done()
}
