package sdk

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/origama/tubo/internal/app"
	appRuntime "github.com/origama/tubo/internal/runtime"
	"github.com/origama/tubo/internal/store"
	"github.com/origama/tubo/internal/usecase"
)

// PrivateOverlay points a Node at a private relay instead of the verified
// public bootstrap. Both fields are required.
type PrivateOverlay struct {
	Relay        string // transport multiaddr ending in /p2p/<peer-id>
	SwarmKeyFile string // libp2p v1 PSK file, not readable by group/other
}

// Config configures a Node. Only Home is required.
type Config struct {
	// Home is the Node's private state directory. It is created if missing.
	Home string
	// Logger receives runtime diagnostics. Nil discards them.
	Logger *slog.Logger
	// Overlay persists a private relay for this Home. Nil uses that stored
	// overlay, if present, or the verified public bootstrap.
	Overlay *PrivateOverlay
	// ListenAddrs overrides libp2p listen multiaddrs. Empty uses defaults.
	ListenAddrs []string
	// LeaseTTL shortens owner-side Access Lease lifetime (never beyond the
	// protocol maximum). Zero keeps the maximum.
	LeaseTTL time.Duration
	// ReadyTimeout bounds how long Attach/Connect wait for a runtime to
	// become ready. Zero means 30 seconds.
	ReadyTimeout time.Duration
}

// Node is one Tubo installation embedded in the host program.
type Node struct {
	asm    app.Assembly
	uc     usecase.UseCases
	life   context.Context
	stop   context.CancelFunc
	ready  time.Duration
	logger slogAdapter

	mu     sync.Mutex
	closed bool
	runs   map[*runHandle]struct{}
	active map[string]struct{} // Pipe refs with a live runtime in this Node
	seq    uint64
	accept sync.Mutex // serializes Accept: one redemption host at a time
}

type runHandle struct {
	ref     string
	run     *app.PipeRun
	release func()
}

// Open opens (creating if needed) the state at cfg.Home.
func Open(ctx context.Context, cfg Config) (*Node, error) {
	state, err := store.OpenAt(ctx, cfg.Home)
	if err != nil {
		return nil, wrap("open", err)
	}
	if cfg.Overlay != nil {
		if err := store.ValidateOverlay([]string{cfg.Overlay.Relay}, cfg.Overlay.SwarmKeyFile, "private"); err != nil {
			_ = state.Close()
			return nil, wrap("open", fmt.Errorf("invalid_input: overlay: %w", err))
		}
		if err := state.PutOverlay(ctx, cfg.Overlay.Relay, cfg.Overlay.SwarmKeyFile, "private"); err != nil {
			_ = state.Close()
			return nil, wrap("open", err)
		}
	}
	logger := slogAdapter{cfg.Logger}
	life, stop := context.WithCancel(appRuntime.WithLogger(context.Background(), logger))
	n := &Node{
		asm: app.Assembly{State: state, Network: appRuntime.Network{
			HostListen: slices.Clone(cfg.ListenAddrs),
			LeaseTTL:   cfg.LeaseTTL,
			Source:     "foreground",
			NoSignals:  true,
		}},
		life: life, stop: stop, ready: cfg.ReadyTimeout, logger: logger,
		runs: map[*runHandle]struct{}{}, active: map[string]struct{}{},
	}
	if n.ready <= 0 {
		n.ready = 30 * time.Second
	}
	n.uc = n.asm.UseCases()
	return n, nil
}

// Close stops every runtime started from this Node and releases its state.
// It is idempotent.
func (n *Node) Close() error {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return nil
	}
	n.closed = true
	runs := make([]*runHandle, 0, len(n.runs))
	for r := range n.runs {
		runs = append(runs, r)
	}
	n.mu.Unlock()
	n.stop()
	for _, r := range runs {
		r.run.Stop()
		r.release()
	}
	return n.asm.State.Close()
}

func (n *Node) checkOpen() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return ErrClosed
	}
	return nil
}

// claim reserves ref for one live runtime in this Node.
func (n *Node) claim(ref string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return ErrClosed
	}
	if _, busy := n.active[ref]; busy {
		return fmt.Errorf("conflict: %s is already running in this node; close it first", ref)
	}
	n.active[ref] = struct{}{}
	return nil
}

func (n *Node) track(r *runHandle) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		delete(n.active, r.ref)
		return false
	}
	n.runs[r] = struct{}{}
	return true
}

func (n *Node) untrack(r *runHandle) {
	n.mu.Lock()
	// A repeated Close or Stop on a retired handle must not release the
	// claim of a newer runtime using the same Pipe ref.
	if _, tracked := n.runs[r]; tracked {
		delete(n.runs, r)
		delete(n.active, r.ref)
	}
	n.mu.Unlock()
}

func (n *Node) nextName(prefix string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.seq++
	return fmt.Sprintf("%s-%d", prefix, n.seq)
}

// start runs ref and waits for readiness; on any failure nothing is left running.
func (n *Node) start(ctx context.Context, ref, hostName string) (*runHandle, error) {
	if err := n.claim(ref); err != nil {
		return nil, err
	}
	acquirer, release := n.asm.PipeAcquirer(n.life, hostName)
	run, err := n.asm.StartPipe(n.life, ref, acquirer)
	if err != nil {
		release()
		n.mu.Lock()
		delete(n.active, ref)
		n.mu.Unlock()
		return nil, err
	}
	h := &runHandle{ref: ref, run: run, release: release}
	if !n.track(h) {
		run.Stop()
		release()
		return nil, ErrClosed
	}
	wait, cancel := context.WithTimeout(ctx, n.ready)
	defer cancel()
	if err := run.WaitReady(wait); err != nil {
		run.Stop()
		release()
		n.untrack(h)
		if wait.Err() != nil && ctx.Err() == nil {
			return nil, fmt.Errorf("readiness_failed: runtime not ready within %s", n.ready)
		}
		return nil, err
	}
	return h, nil
}

func (h *runHandle) stop(n *Node) {
	h.run.Stop()
	h.release()
	n.untrack(h)
}

// AttachOptions publishes one local Service.
type AttachOptions struct {
	// Name identifies the Pipe locally. Reusing a name resumes the same Pipe
	// identity across restarts.
	Name string
	// Target is the local endpoint: http://host:port, https://host:port,
	// tcp://host:port or unix:///absolute/path.
	Target string
}

// Published is a running owner Pipe.
type Published struct {
	node   *Node
	h      *runHandle
	ref    string
	pipeID string
}

// PipeID is the stable identity of this Pipe.
func (p *Published) PipeID() string { return p.pipeID }

// Attach defines the Service and Pipe, starts its runtime in-process and
// returns once it is ready. Nothing is shared until Share is called.
func (n *Node) Attach(ctx context.Context, opt AttachOptions) (*Published, error) {
	if err := n.checkOpen(); err != nil {
		return nil, err
	}
	if err := app.ValidateServiceTarget(opt.Target); err != nil {
		return nil, wrap("attach", err)
	}
	res, err := n.uc.Attach(ctx, usecase.AttachInput{Name: opt.Name, Target: opt.Target})
	if err != nil {
		return nil, wrap("attach", err)
	}
	h, err := n.start(ctx, res.PipeRef.String(), "pipe-"+res.PipeRef.Name)
	if err != nil {
		return nil, wrap("attach", err)
	}
	return &Published{node: n, h: h, ref: res.PipeRef.String(), pipeID: res.PipeID}, nil
}

// Invite is an exact, one-time, short-lived bootstrap credential for one Pipe.
// Treat Token as a secret: send it over a private channel, never log it.
type Invite struct {
	Token     string
	PipeID    string
	ExpiresAt time.Time
}

// Share mints an Invite for this Pipe. The Pipe must be running.
func (p *Published) Share(ctx context.Context) (Invite, error) {
	if err := p.node.checkOpen(); err != nil {
		return Invite{}, err
	}
	res, err := p.node.uc.ShareExact(ctx, usecase.ShareExactInput{PipeRef: p.ref})
	if err != nil {
		return Invite{}, wrap("share", err)
	}
	return Invite{Token: res.Invite, PipeID: res.PipeID, ExpiresAt: res.ExpiresAt}, nil
}

// RevokeAccess invalidates every lease and accepted relationship for this Pipe
// at the current authorization epoch. Consumers need a fresh Invite afterwards.
func (p *Published) RevokeAccess(ctx context.Context) error {
	if err := p.node.checkOpen(); err != nil {
		return err
	}
	return wrap("revoke", p.node.asm.RevokePipeAccess(ctx, p.ref))
}

// Stop ends the runtime. The Pipe definition and identity are kept; Attach
// with the same Name resumes it.
func (p *Published) Stop() { p.h.stop(p.node) }

// Done is closed when the runtime has stopped.
func (p *Published) Done() <-chan struct{} { return p.h.run.Done() }

// Accept redeems an Invite once and stores the durable relationship to the
// remote Pipe. It returns the remote PipeID, usable later with
// ConnectOptions.PipeID and no new Invite.
func (n *Node) Accept(ctx context.Context, token string) (string, error) {
	if err := n.checkOpen(); err != nil {
		return "", err
	}
	ctx = appRuntime.WithLogger(ctx, n.logger)
	n.accept.Lock()
	defer n.accept.Unlock()
	reach, err := n.asm.Reach(ctx, app.RedemptionProtocol, "accept-reach")
	if err != nil {
		return "", wrap("accept", fmt.Errorf("reachability_unavailable: %w", err))
	}
	defer reach.Close()
	uc := n.uc
	uc.Reach = reach
	res, err := uc.AcceptExactInvite(ctx, usecase.AcceptExactInviteInput{Invite: token})
	if err != nil {
		return "", wrap("accept", err)
	}
	return res.RemotePipeID, nil
}

// ConnectOptions opens a remote Pipe through a loopback listener. Exactly one
// of Invite and PipeID is set.
type ConnectOptions struct {
	// Invite redeems a fresh one-time Invite.
	Invite string
	// PipeID reuses a relationship previously created by Accept or Connect.
	PipeID string
	// Listen is a loopback host:port; default 127.0.0.1:0 (free port).
	Listen string
	// Name optionally names the local ingress Pipe.
	Name string
}

// Connection is a live loopback ingress to a remote Pipe. Each accepted local
// connection opens its own authorized session.
type Connection struct {
	node   *Node
	h      *runHandle
	addr   string
	pipeID string
}

// Addr is the bound loopback host:port.
func (c *Connection) Addr() string { return c.addr }

// Port is the bound loopback port.
func (c *Connection) Port() uint16 {
	_, p, _ := net.SplitHostPort(c.addr)
	var n uint16
	fmt.Sscanf(p, "%d", &n)
	return n
}

// PipeID is the remote Pipe this Connection reaches.
func (c *Connection) PipeID() string { return c.pipeID }

// Close releases the listener and stops the runtime.
func (c *Connection) Close() { c.h.stop(c.node) }

// Done is closed when the runtime has stopped.
func (c *Connection) Done() <-chan struct{} { return c.h.run.Done() }

// Connect opens a loopback ingress to a remote Pipe. The listener is bound and
// reserved before Connect returns and stays reserved until Close.
func (n *Node) Connect(ctx context.Context, opt ConnectOptions) (*Connection, error) {
	if err := n.checkOpen(); err != nil {
		return nil, err
	}
	listen := opt.Listen
	if listen == "" {
		listen = "127.0.0.1:0"
	}
	if err := loopbackOnly(listen); err != nil {
		return nil, wrap("connect", err)
	}
	// Renewals can also happen synchronously, before the runtime starts.
	ctx = appRuntime.WithLogger(ctx, n.logger)
	proto := app.RenewalProtocol
	if opt.Invite != "" {
		proto = app.RedemptionProtocol
	}
	reach, err := n.asm.Reach(ctx, proto, n.nextName("connect-reach"))
	if err != nil {
		return nil, wrap("connect", fmt.Errorf("reachability_unavailable: %w", err))
	}
	uc := n.uc
	uc.Reach = reach
	res, err := uc.ConnectExact(ctx, usecase.ConnectExactInput{
		Invite: opt.Invite, RemotePipeID: opt.PipeID, LocalListen: listen, Name: opt.Name,
	})
	_ = reach.Close()
	if err != nil {
		return nil, wrap("connect", err)
	}
	h, err := n.start(ctx, res.PipeRef.String(), "conn-"+res.PipeRef.Name)
	if err != nil {
		return nil, wrap("connect", err)
	}
	addr, err := h.run.Address(ctx)
	if err != nil || addr == "" {
		h.stop(n)
		return nil, wrap("connect", fmt.Errorf("readiness_failed: no listener address"))
	}
	return &Connection{node: n, h: h, addr: addr, pipeID: res.TargetPipeID}, nil
}

// loopbackOnly admits only literal loopback IPs. A Connection must never
// expose a remote Pipe to the local network.
func loopbackOnly(listen string) error {
	if !app.ValidHostPort(listen, true) {
		return errors.New("invalid_input: Listen requires host:port")
	}
	host, _, _ := net.SplitHostPort(listen)
	ip, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil || !ip.IsLoopback() {
		return errors.New("invalid_input: Listen must be a literal loopback address such as 127.0.0.1:0")
	}
	return nil
}

type slogAdapter struct{ l *slog.Logger }

func (a slogAdapter) Infof(format string, args ...any) {
	if a.l != nil {
		a.l.Info(fmt.Sprintf(format, args...))
	}
}

func (a slogAdapter) Warnf(format string, args ...any) {
	if a.l != nil {
		a.l.Warn(fmt.Sprintf(format, args...))
	}
}
