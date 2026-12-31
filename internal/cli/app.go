package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/protocol"

	"github.com/origama/tubo/internal/accesslease"
	"github.com/origama/tubo/internal/authority"
	"github.com/origama/tubo/internal/domain"
	"github.com/origama/tubo/internal/openauth"
	"github.com/origama/tubo/internal/reachability"
	appRuntime "github.com/origama/tubo/internal/runtime"
	"github.com/origama/tubo/internal/store"
	"github.com/origama/tubo/internal/usecase"
)

const (
	usecaseRedemptionProtocol = "/tubo/exact-redemption/1"
	usecaseRenewalProtocol    = "/tubo/exact-renewal/1"
)

// App is the thin L5 parsing/presentation adapter over L4 use cases and the
// transactional local store. It owns no connectivity, authorization, or
// runtime semantics: command specs (spec.go) drive parsing and help, handlers
// in this package delegate to use cases, and renderers present results.
type App struct {
	In       io.Reader
	Out, Err io.Writer
	// ProductVersion etc. are injected by the binary entry point.
	ProductVersion, ProtocolVersion, CommitSHA, BuildDate string
	Quiet                                                 bool
	Verbosity                                             int
	LogLevel                                              string
	// UseCases is the L4 composition root, wired by Run when the store opens.
	UseCases usecase.UseCases
	// Network is supplied by the executable, including on detached re-entry.
	// Its zero value uses only the embedded, signed public bootstrap.
	Network appRuntime.Network
	// fetchRecords, networkOperationObserver, resolveDefault and now are
	// test seams; nil values use production behavior.
	fetchRecords             func(context.Context, *store.Store, string, appRuntime.FetchRecordsOptions) error
	networkOperationObserver appRuntime.NetworkOperationObserver
	resolveDefault           func(context.Context) (*reachability.Provider, error)
	now                      func() time.Time
}

// progressf writes a progress/hint line to stderr unless --quiet suppressed
// it. stderr is the exclusive channel for progress, warnings and hints.
func (a App) progressf(format string, args ...any) {
	if a.Quiet {
		return
	}
	fmt.Fprintf(a.Err, format, args...)
}

// emit writes one primary result: JSON on stdout for --json commands, or the
// human form otherwise. Human results are compact and automation-hostile-free;
// JSON is exactly one value with no stderr or progress contamination.
func (a App) emit(jsonOutput bool, value any, human string) error {
	if jsonOutput {
		return json.NewEncoder(a.Out).Encode(value)
	}
	_, err := fmt.Fprintln(a.Out, human)
	return err
}

func (a App) Run(ctx context.Context, args []string) error {
	cleaned, quiet, verbosity, level, err := extractGlobalFlags(args)
	if err != nil {
		return err
	}
	args, a.Quiet, a.Verbosity, a.LogLevel = cleaned, quiet, verbosity, level
	_ = os.Setenv("TUBO_VERBOSITY", strconv.Itoa(verbosity))
	if quiet {
		_ = os.Setenv("TUBO_QUIET", "1")
	} else {
		_ = os.Unsetenv("TUBO_QUIET")
	}
	if level != "" {
		_ = os.Setenv("TUBO_LOG_LEVEL", level)
	}
	if len(args) == 0 {
		a.helpTop()
		return nil
	}
	if args[0] == "help" {
		if len(args) == 1 {
			a.helpTop()
			return nil
		}
		spec, rest, err := resolveCommand(args[1:])
		if err != nil {
			return err
		}
		if len(rest) > 0 && !hasHelpFlag(rest) {
			return fmt.Errorf("invalid_input: help: unexpected argument %q; see 'tubo %s --help'", rest[0], spec.id())
		}
		a.printHelp(spec)
		return nil
	}
	if args[0] == "--help" || args[0] == "-h" {
		a.helpTop()
		return nil
	}
	// Resolve and validate before any Store or network side effect, so
	// unknown commands, typos, and --help never touch persistence.
	spec, rest, err := resolveCommand(args)
	if err != nil {
		return err
	}
	if hasHelpFlag(rest) {
		a.printHelp(spec)
		return nil
	}
	f, err := parseCommand(spec, rest)
	if err != nil {
		return err
	}
	if f.bools["token-stdin"] {
		invite, err := readInvite(a.In)
		if err != nil {
			return err
		}
		if spec.id() == "revoke" {
			// Never classify malformed stdin as a legacy scoped JTI. Expired
			// invites can still identify an accepted relationship to revoke.
			v, err := accesslease.DecodeInvite(invite)
			if err != nil || !v.OneTime || v.JTI == "" || v.AudiencePipeID == "" {
				return errors.New("invalid_input: revoke requires a full exact invite on stdin")
			}
			f.args = append(f.args, invite)
		} else {
			f.values["token"] = invite
		}
	}
	switch spec.id() {
	case "version":
		return a.version(f)
	case "keygen swarm":
		return a.keygenSwarm(f)
	case "doctor":
		if f.bool("bootstrap-only") {
			return a.emitDoctor(f, []doctorCheck{a.bootstrapCheck(ctx)})
		}
	}
	state, err := store.Open(ctx)
	if err != nil {
		return fmt.Errorf("persistence_failed: %w", err)
	}
	defer state.Close()

	// Wire the Journey A use-case composition root.
	a.UseCases = a.newUseCases(state)

	if a.Verbosity > 0 && !a.Quiet {
		fmt.Fprintf(a.Err, "debug: command=%s home=%s\n", spec.id(), state.Home())
	}
	err = a.dispatch(ctx, state, spec, f)
	if err != nil {
		if a.Quiet {
			if Hint(err) != "" {
				return errors.New(err.Error())
			}
			return err
		}
		// Attach a deterministic next-action hint unless the error already
		// carries one (handlers set concrete ones where the ref is known).
		if _, ok := asCliError(err); !ok {
			return hintForClass(err)
		}
	}
	return err
}

// newUseCases wires the L4 Journey A composition root: narrow store adapters,
// redemption/renewal clients, owner locator, rejected overwrite epoch reader,
// and the durable binding + ephemeral lease cache ports. Reachability is
// wired per command (connect/accept) or per pipe-run acquirer, never here.
func (a App) newUseCases(state *store.Store) usecase.UseCases {
	uc := usecase.New(
		store.NewServiceRepoAdapter(state),
		store.NewPipeRepoAdapter(state),
	)
	uc.Secrets = state.SecretPath()
	resolve := a.resolveDefault
	if resolve == nil {
		resolve = a.Network.Bootstrap.Resolve
	}
	uc.OwnerLocator = newOwnerRedemptionLocator(state, resolve)
	uc.RedemptionProtocol = usecaseRedemptionProtocol
	uc.Redemption = appRuntime.NewExactRedemptionClient(state.SecretPath())
	uc.Renewal = appRuntime.NewExactRenewalClient(state.SecretPath())
	uc.Reach = nil
	uc.Starter = nil
	// Narrow durable/exact persistence ports: the accepted remote-Pipe
	// binding is durable relationship knowledge; the lease cache is ephemeral
	// and fails closed on expiry.
	uc.Bindings = store.NewRemotePipeBindingAdapter(state)
	uc.LeaseCache = store.NewAccessLeaseCacheAdapter(state)
	// Exact pipe-access authorization epoch, read for invite minting.
	uc.ExactEpoch = store.NewExactEpochAdapter(state)
	return uc
}

// newPipeAcquirer composes the neutral L2 exact access acquirer (openauth
// contract) over the L4 accepted-binding use case, for foreground runs. It is
// lazy: no libp2p host is opened unless the exact downstream open path
// actually acquires access (renewal). The detached child (_run-pipe) composes
// its own via runPipeInternal.
func (a App) newPipeAcquirer(ctx context.Context, state *store.Store) openauth.AccessAcquirer {
	return appRuntime.NewLazyUseCaseAccessAcquirer(a.newUseCases(state), func() (usecase.ReachabilityAcquirer, error) {
		return a.Network.NewExactReachabilityAcquirer(ctx, state, protocol.ID(usecaseRenewalProtocol))
	})
}

// dispatch routes a validated command to its handler. Every leaf commandSpec
// (see spec.go / leafPaths) must have a case here; a test cross-checks that.
func (a App) dispatch(ctx context.Context, state *store.Store, spec *commandSpec, f flags) error {
	switch spec.id() {
	case "attach":
		return a.attach(ctx, state, f)
	case "accept":
		return a.accept(ctx, state, f)
	case "connect":
		return a.connect(ctx, state, f)
	case "share":
		return a.share(ctx, state, f)
	case "service create":
		return a.serviceCreate(ctx, state, f)
	case "pipe create":
		return a.pipeCreate(ctx, state, f)
	case "start":
		return a.start(ctx, state, f)
	case "stop":
		return a.stop(ctx, state, f)
	case "restart":
		return a.restart(ctx, state, f)
	case "rm":
		return a.remove(ctx, state, f)
	case "logs":
		return a.logs(ctx, state, f)
	case "inspect":
		return a.inspect(ctx, state, f)
	case "get pipes":
		return a.getPipes(ctx, state, f)
	case "get services":
		return a.getServices(ctx, state, f)
	case "get scopes":
		return a.getScopes(ctx, state, f)
	case "get peers":
		return a.getPeers(ctx, state, f)
	case "get overlays":
		return a.getOverlays(ctx, state, f)
	case "watch pipes":
		return a.watchPipesCmd(ctx, state, f)
	case "ps":
		return a.ps(ctx, state, f)
	case "top":
		return a.top(ctx, state, f)
	case "peers alias":
		return a.peersAlias(ctx, state, f)
	case "config validate":
		return a.configValidate(ctx, state, f)
	case "config print":
		return a.configPrint(ctx, state, f)
	case "doctor":
		return a.doctor(ctx, state, f)
	case "supervise install":
		return a.superviseInstall(ctx, state, f)
	case "supervise status":
		return a.superviseStatus(ctx, state, f)
	case "supervise uninstall":
		return a.superviseUninstall(ctx, state, f)
	case "scope create":
		return a.scopeCreate(ctx, state, f)
	case "scope invite":
		return a.scopeInvite(ctx, state, f)
	case "scope join":
		return a.scopeJoin(ctx, state, f)
	case "scope use":
		return a.scopeUse(ctx, state, f)
	case "authority start":
		return a.authorityStart(ctx, state, f)
	case "relay":
		return a.relay(ctx, state, f)
	case "join overlay":
		return a.joinOverlay(ctx, state, f)
	case "revoke":
		return a.revoke(ctx, state, f)
	case "_run-pipe":
		return a.runPipeInternal(ctx, state, f)
	}
	return fmt.Errorf("internal error: unhandled command %q", spec.id())
}

func (a App) version(f flags) error {
	if len(f.args) > 0 {
		return fmt.Errorf("invalid_input: version: unexpected argument %q", f.args[0])
	}
	value := map[string]string{"product_version": a.ProductVersion, "protocol_version": a.ProtocolVersion, "commit_sha": a.CommitSHA, "build_date": a.BuildDate}
	return a.emit(f.bools["json"], value, fmt.Sprintf("tubo %s (protocol %s, commit %s, built %s)", a.ProductVersion, a.ProtocolVersion, a.CommitSHA, a.BuildDate))
}

func (a App) keygenSwarm(f flags) error {
	out, err := f.required("out")
	if err != nil {
		return err
	}
	data := make([]byte, 32)
	if _, err := rand.Read(data); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return err
	}
	content := "/key/swarm/psk/1.0.0/\n/base16/\n" + hex.EncodeToString(data) + "\n"
	if err := createSecretFile(out, []byte(content)); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("conflict: swarm key output already exists; choose a new --out path")
		}
		return err
	}
	return a.emit(f.bools["json"], map[string]any{"path": out}, out)
}

func (a App) startDetached(ctx context.Context, state *store.Store, ref string) (store.Run, error) {
	if existing, err := prepareRunStart(ctx, state, ref, true); err != nil || existing.Status == "ready" {
		return existing, err
	}
	if err := state.ReserveRun(ctx, ref, "pipe"); err != nil {
		return store.Run{}, err
	}
	// Before handoff, only this launcher can clean its reservation. After
	// handoff, cleanup must follow confirmed exit of our specific child.
	defer cleanupStarting(ctx, state, ref)
	executable, err := os.Executable()
	if err != nil {
		return store.Run{}, err
	}
	logPath := filepath.Join(state.Home(), "logs", strings.ReplaceAll(ref, "/", "-")+".log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return store.Run{}, err
	}
	defer logFile.Close()
	command := exec.Command(executable, "_run-pipe", ref)
	command.Env = append(os.Environ(), "TUBO_RUN_SOURCE=detached")
	if a.Network.Bootstrap != nil {
		// A function cannot cross exec. Require the executable to reconstruct
		// its reader; this marker never carries trust material or selects a pin.
		command.Env = append(command.Env, "TUBO_RUN_REQUIRE_BOOTSTRAP_SOURCE=1")
	}
	command.Stdout = logFile
	command.Stderr = logFile
	command.Stdin = nil
	if err := command.Start(); err != nil {
		return store.Run{}, err
	}
	// ProcessState is not populated until Wait. Reap exactly once, also on
	// early bind failure. After readiness the parent CLI exits independently.
	exited := make(chan struct{})
	go func() {
		_ = command.Wait()
		close(exited)
	}()
	readyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-exited:
			cleanupExitedChild(ctx, state, ref, command.Process.Pid)
			return store.Run{}, withTry(errors.New("readiness_failed: child exited before readiness"), "check its logs: tubo logs "+ref)
		case <-readyCtx.Done():
			_ = command.Process.Kill()
			<-exited
			cleanupExitedChild(ctx, state, ref, command.Process.Pid)
			return store.Run{}, fmt.Errorf("readiness_failed: child did not become ready: %w", readyCtx.Err())
		case <-tick.C:
			run, err := state.Run(readyCtx, ref)
			if err != nil || run.Status != "ready" || run.PID != command.Process.Pid {
				continue
			}
			if live, err := runProcessLive(run); err != nil || !live {
				continue
			}
			// Identity lookup can block. Recheck both failure signals before
			// committing success, leaving failure cleanup to the outer select.
			select {
			case <-exited:
			case <-readyCtx.Done():
			default:
				return run, nil
			}
		}
	}
}

// runPipeInternal is the hidden _run-pipe entry used by detached children.
// The detached child process is its own composition root: it composes the
// neutral exact access acquirer (over the renewal protocol) and injects it.
func (a App) runPipeInternal(ctx context.Context, state *store.Store, f flags) error {
	if appRuntime.RunSource() == "detached" && os.Getenv("TUBO_RUN_REQUIRE_BOOTSTRAP_SOURCE") == "1" && a.Network.Bootstrap == nil {
		return errors.New("reachability_unavailable: required bootstrap source missing in detached child")
	}
	acquirer := a.newPipeAcquirer(ctx, state)
	ref := f.args[0]
	if err := validateStartRef(ref); err != nil {
		return err
	}
	if appRuntime.RunSource() != "detached" {
		return a.runPipeForeground(ctx, state, ref, acquirer)
	}
	if err := state.ClaimDetachedRun(ctx, ref); err != nil {
		return err
	}
	defer cleanupStarting(ctx, state, ref)
	return a.Network.RunPipe(ctx, state, ref, acquirer)
}

// Store.Pipe also accepts a Pipe ID. Lifecycle operations must reserve the
// canonical ref used by the runtime, never another row keyed by that ID.
func validateStartRef(ref string) error {
	if parsed, err := domain.ParseRef(ref); err != nil || parsed.Kind != domain.KindPipe || parsed.String() != ref {
		return errors.New("invalid_input: start requires a pipe ref like pipe/<name>; see 'tubo start --help'")
	}
	return nil
}

// start runs the pipe runtime in the foreground and returns when it stops.
func (a App) start(ctx context.Context, state *store.Store, f flags) error {
	if len(f.args) == 0 {
		return errors.New("invalid_input: start requires a pipe ref; see 'tubo start --help'")
	}
	ref := f.args[0]
	if err := validateStartRef(ref); err != nil {
		return err
	}
	if f.bools["detach"] {
		if _, _, _, err := state.Pipe(ctx, ref); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return withTry(fmt.Errorf("not_found: %s is not defined", ref), "list local definitions: tubo get pipes --cached-only")
			}
			return err
		}
		a.progressf("starting %s...\n", ref)
		run, err := a.startDetached(ctx, state, ref)
		if err != nil {
			return err
		}
		return a.emit(f.bools["json"], map[string]any{"ref": ref, "status": "ready", "pid": run.PID}, fmt.Sprintf("%s ready (pid %d)", ref, run.PID))
	}
	if f.bools["json"] {
		return errors.New("invalid_input: start --json requires -d (foreground start has no JSON result); see 'tubo start --help'")
	}
	a.progressf("starting %s...\n", ref)
	a.progressf("Ctrl-C to stop\n")
	return a.runPipeForeground(ctx, state, ref, a.newPipeAcquirer(ctx, state))
}

// statusWord renders created/reused for a mutation result.
func statusWord(created bool) string {
	if created {
		return "created"
	}
	return "reused"
}

// emitAttach renders the attach result. run != nil means the Pipe is known
// ready (detached start); otherwise only the durable definitions are shown.
func (a App) emitAttach(jsonOutput bool, result usecase.AttachResult, run *store.Run) error {
	serviceStatus := statusWord(result.Created)
	pipeStatus := statusWord(result.PipeCreated)
	if jsonOutput {
		value := map[string]any{
			"service_ref":    result.ServiceRef.String(),
			"service_status": serviceStatus,
			"pipe_ref":       result.PipeRef.String(),
			"pipe_id":        result.PipeID,
			"pipe_status":    pipeStatus,
		}
		if run != nil {
			value["status"] = "ready"
			value["pid"] = run.PID
		}
		return json.NewEncoder(a.Out).Encode(value)
	}
	if _, err := fmt.Fprintf(a.Out, "service/%s %s\n", result.ServiceRef.Name, serviceStatus); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(a.Out, "pipe/%s %s\n", result.PipeRef.Name, pipeStatus); err != nil {
		return err
	}
	if run != nil {
		if _, err := fmt.Fprintf(a.Out, "pipe/%s ready (pid %d)\n", result.PipeRef.Name, run.PID); err != nil {
			return err
		}
	}
	return nil
}

// emitConnect renders the connect result. run != nil means the local Pipe is
// known ready (detached start).
func (a App) emitConnect(jsonOutput bool, result usecase.ConnectExactResult, run *store.Run) error {
	ready := run != nil
	// Preserve the configured endpoint for fixed ports. An ephemeral port
	// becomes usable only after the running listener has bound it.
	local := result.LocalListen
	if ready && strings.HasSuffix(local, ":0") && run.Address != "" {
		local = run.Address
	}
	if jsonOutput {
		value := map[string]any{
			"ref":       result.PipeRef.String(),
			"id":        result.PipeID,
			"local":     local,
			"target_id": result.TargetPipeID,
		}
		if ready {
			value["status"] = "ready"
			value["pid"] = run.PID
		}
		return json.NewEncoder(a.Out).Encode(value)
	}
	if ready {
		if _, err := fmt.Fprintf(a.Out, "%s ready (pid %d)\n", result.PipeRef.String(), run.PID); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(a.Out, "local listen: %s\n", local); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(a.Out, "%s (local listen: %s)\n", result.PipeRef.String(), local); err != nil {
			return err
		}
	}
	return nil
}

// attach defines a Service and a Pipe for a local target, then runs the Pipe.
func (a App) attach(ctx context.Context, state *store.Store, f flags) error {
	name := f.values["name"]
	target := f.args[0]
	if err := validateServiceTarget(target); err != nil {
		return err
	}
	result, err := a.UseCases.Attach(ctx, usecase.AttachInput{Name: name, Target: target})
	if err != nil {
		return err
	}
	if f.bools["detach"] {
		a.progressf("starting pipe/%s...\n", result.PipeRef.Name)
		run, err := a.startDetached(ctx, state, result.PipeRef.String())
		if err != nil {
			return err
		}
		if err := a.emitAttach(f.bools["json"], result, &run); err != nil {
			return err
		}
		a.progressf("share it: tubo share pipe/%s\n", result.PipeRef.Name)
		return nil
	}
	if err := a.emitAttach(f.bools["json"], result, nil); err != nil {
		return err
	}
	a.progressf("starting pipe/%s...\n", result.PipeRef.Name)
	a.progressf("Ctrl-C to stop\n")
	return a.runPipeForeground(ctx, state, result.PipeRef.String(), a.newPipeAcquirer(ctx, state))
}

// share mints a one-time exact invite. The raw invite is the sole stdout
// result so command substitution keeps working; explanation and next steps go
// to stderr and never contaminate stdout.
func (a App) share(ctx context.Context, _ *store.Store, f flags) error {
	pipeRef := f.args[0]
	if !strings.HasPrefix(pipeRef, "pipe/") {
		return fmt.Errorf("invalid_input: share requires a pipe ref like pipe/<name>; see 'tubo share --help'")
	}
	result, err := a.UseCases.ShareExact(ctx, usecase.ShareExactInput{PipeRef: pipeRef})
	if err != nil {
		return err
	}
	expiresIn := result.ExpiresAt.Sub(a.currentTime())
	if expiresIn < 0 {
		expiresIn = 0
	}
	a.progressf("sharing %s\n", pipeRef)
	a.progressf("one-time invite; expires in %s\n", expiresIn.Round(time.Second))
	a.progressf("send only the invite over a private channel\n")
	a.progressf("recipient: pipe the invite to tubo connect --token-stdin --local 127.0.0.1:0 -d\n")
	return a.emit(f.bools["json"], map[string]any{"pipe_id": result.PipeID, "invite": result.Invite, "expires_at": result.ExpiresAt}, result.Invite)
}

// accept redeems a one-time exact invite once and persists the durable
// accepted remote-Pipe binding. It creates no local Pipe, no ingress, and
// starts no runtime: acceptable access is reacquired later through the
// durable binding (tubo connect --remote <pipe-id>).
func (a App) accept(ctx context.Context, state *store.Store, f flags) error {
	reach, reachErr := a.Network.NewExactReachabilityAcquirer(ctx, state, protocol.ID(usecaseRedemptionProtocol))
	if reachErr != nil {
		return fmt.Errorf("reachability_unavailable: %w", reachErr)
	}
	a.UseCases.Reach = reach
	result, err := a.UseCases.AcceptExactInvite(ctx, usecase.AcceptExactInviteInput{
		Invite: f.values["token"],
	})
	if err != nil {
		return err
	}
	a.progressf("accepted remote pipe %s\n", result.RemotePipeID)
	a.progressf("invite no longer needed; connect later: tubo connect --remote %s --local 127.0.0.1:PORT\n", result.RemotePipeID)
	return a.emit(f.bools["json"], map[string]any{"remote_pipe_id": result.RemotePipeID, "recipient_public": result.RecipientPublic, "lease_expires_at": result.LeaseExpiresAt}, result.RemotePipeID)
}

// connect redeems an exact invite (or uses an already-accepted durable
// binding) and runs a local ingress Pipe.
func (a App) connect(ctx context.Context, state *store.Store, f flags) error {
	token, remote := f.values["token"], f.values["remote"]
	if !validHostPort(f.values["local"], true) {
		return errors.New("invalid_input: --local requires host:port (0-65535); use 127.0.0.1:0 for a free loopback port")
	}
	// The carrier protocol depends on the exchange: redemption for a fresh
	// invite, renewal for an already-accepted remote Pipe.
	proto := usecaseRenewalProtocol
	if token != "" {
		proto = usecaseRedemptionProtocol
	}
	reach, reachErr := a.Network.NewExactReachabilityAcquirer(ctx, state, protocol.ID(proto))
	if reachErr != nil {
		return fmt.Errorf("reachability_unavailable: %w", reachErr)
	}
	a.UseCases.Reach = reach

	result, err := a.UseCases.ConnectExact(ctx, usecase.ConnectExactInput{
		Invite:       token,
		RemotePipeID: remote,
		LocalListen:  f.values["local"],
		Name:         f.values["name"],
	})
	if err != nil {
		return err
	}
	if f.bools["detach"] {
		a.progressf("starting %s...\n", result.PipeRef.String())
		run, err := a.startDetached(ctx, state, result.PipeRef.String())
		if err != nil {
			return err
		}
		if err := a.emitConnect(f.bools["json"], result, &run); err != nil {
			return err
		}
		a.progressf("listener ready; make an application request, then check: tubo inspect %s\n", result.PipeRef.String())
		a.progressf("stop:  tubo stop %s\n", result.PipeRef.String())
		a.progressf("remove: tubo rm %s\n", result.PipeRef.String())
		return nil
	}
	if err := a.emitConnect(f.bools["json"], result, nil); err != nil {
		return err
	}
	a.progressf("starting %s...\n", result.PipeRef.String())
	a.progressf("Ctrl-C to stop\n")
	return a.runPipeForeground(ctx, state, result.PipeRef.String(), a.newPipeAcquirer(ctx, state))
}

func (a App) serviceCreate(ctx context.Context, state *store.Store, f flags) error {
	target, err := f.required("target")
	if err != nil {
		return err
	}
	spec, err := serviceSpec(f.args[0], target)
	if err != nil {
		return err
	}
	created, err := state.PutService(ctx, spec)
	if err != nil {
		return err
	}
	status := "reused"
	if created {
		status = "created"
	}
	return a.emit(f.bools["json"], map[string]any{"ref": spec.Ref.String(), "status": status}, spec.Ref.String()+" "+status)
}

func serviceSpec(name, target string) (domain.ServiceSpec, error) {
	ref, err := domain.NewRef(domain.KindService, name)
	if err != nil {
		return domain.ServiceSpec{}, err
	}
	if err := validateServiceTarget(target); err != nil {
		return domain.ServiceSpec{}, err
	}
	scheme := strings.ToLower(strings.SplitN(target, ":", 2)[0])
	kind := domain.ServiceKind(scheme)
	if scheme == "https" {
		kind = domain.ServiceHTTP
	}
	spec := domain.ServiceSpec{Ref: ref, Kind: kind, Target: target}
	return spec, spec.Validate()
}

func (a App) pipeCreate(ctx context.Context, state *store.Store, f flags) error {
	targetRaw, err := f.required("target")
	if err != nil {
		return err
	}
	target, err := domain.ParseRef(targetRaw)
	if err != nil {
		return err
	}
	ingressRaw, err := f.required("ingress")
	if err != nil {
		return err
	}
	listen, local := strings.CutPrefix(ingressRaw, "local://")
	if ingressRaw != "tubo" && (!local || !validHostPort(listen, true)) {
		return errors.New("invalid_input: --ingress requires tubo or local://host:port (0-65535)")
	}
	ref, err := usecase.ManualPipeRef(f.args[0])
	if err != nil {
		return err
	}
	// Validate the whole definition before creating an owner key or asking
	// an authority for a grant. Local ingress has no publication policy.
	spec := domain.PipeSpec{Ref: ref, Target: target}
	scopeRaw := f.values["scope"]
	if local {
		if target.Kind != domain.KindPipe {
			return errors.New("invalid_input: local ingress requires a Pipe target; use 'tubo attach' to publish a Service endpoint")
		}
		if scopeRaw != "" || f.values["visibility"] != "" || f.values["access"] != "" {
			return errors.New("invalid_input: --scope, --visibility and --access require --ingress tubo")
		}
		spec.Ingress = domain.PipeIngress{Kind: domain.IngressLocal, Listen: listen}
		spec.Visibility = domain.VisibilityPrivate
		spec.Access = domain.AccessMembers
	} else {
		spec.Scope, err = parseScope(scopeRaw)
		if err != nil {
			return errors.New("invalid_input: --ingress tubo requires --scope cluster/namespace")
		}
		spec.Ingress = domain.PipeIngress{Kind: domain.IngressTubo, Protocol: "raw"}
		spec.Visibility = domain.Visibility(f.values["visibility"])
		if spec.Visibility == "" {
			spec.Visibility = domain.VisibilityUnlisted
		}
		spec.Access = domain.AccessPolicy(f.values["access"])
		if spec.Access == "" {
			spec.Access = domain.AccessInviteOnly
		}
	}
	if err := spec.Validate(); err != nil {
		return fmt.Errorf("invalid_input: %w", err)
	}
	ownerPath := state.SecretPath("pipes", ref.Name+".key")
	owner, err := loadOrGeneratePrivate(ownerPath)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	spec.PipeID = authority.PipeID(owner.Public().(ed25519.PublicKey))
	spec.CreatedAt, spec.UpdatedAt = now, now
	if existing, existingKey, _, existingErr := state.Pipe(ctx, ref.String()); existingErr == nil {
		spec.PipeID = existing.PipeID
		spec.CreatedAt = existing.CreatedAt
		spec.UpdatedAt = existing.UpdatedAt
		ownerPath = existingKey
	} else if !errors.Is(existingErr, domain.ErrNotFound) {
		return existingErr
	}
	grant := ""
	if spec.Scope != nil {
		scopeState, scopeErr := state.Scope(ctx, scopeRaw)
		if scopeErr == nil {
			authorityPrivate, err := authority.ReadPrivate(scopeState.AuthorityKeyFile)
			if err != nil {
				return err
			}
			publish, err := authority.NewToken("pipe.publish", *spec.Scope, authority.PublicString(owner.Public().(ed25519.PublicKey)), spec.PipeID, 30*24*time.Hour)
			if err != nil {
				return err
			}
			publish.PublishEpoch, err = state.RevocationEpoch(ctx, scopeRaw, "pipe-publish", spec.PipeID)
			if err != nil {
				return err
			}
			if err := publish.Sign(authorityPrivate); err != nil {
				return err
			}
			grant, err = authority.Encode(publish)
			if err != nil {
				return err
			}
		} else if errors.Is(scopeErr, domain.ErrNotFound) {
			h, _, err := a.Network.OpenOverlayHost(ctx, state, fmt.Sprintf("publish-%d", os.Getpid()))
			if err != nil {
				return err
			}
			grant, err = appRuntime.RequestPublishGrant(ctx, state, h, scopeRaw, spec.PipeID)
			_ = h.Close()
			if err != nil {
				return err
			}
		} else {
			return scopeErr
		}
	}
	created, err := state.PutPipe(ctx, spec, ownerPath, grant)
	if err != nil {
		return err
	}
	status := "reused"
	if created {
		status = "created"
	}
	return a.emit(f.bools["json"], map[string]any{"ref": spec.Ref.String(), "id": spec.PipeID, "status": status}, spec.Ref.String()+" "+status)
}

func (a App) scopeCreate(ctx context.Context, state *store.Store, f flags) error {
	scope, err := parseScope(f.args[0])
	if err != nil {
		return err
	}
	if _, err := state.Scope(ctx, scope.String()); err == nil {
		return fmt.Errorf("conflict: scope/%s already exists", scope)
	} else if !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	if _, err := state.Membership(ctx, scope.String()); err == nil {
		return errors.New("conflict: this installation is already a member of the Scope")
	} else if !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	authorityPath := state.SecretPath("authorities", scope.Cluster+".key")
	private, err := authority.GeneratePrivate(authorityPath)
	if err != nil {
		return err
	}
	namespacePath := state.SecretPath("namespaces", scope.Cluster, scope.Namespace, "current.secret")
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	if err := writeNamespaceSecret(state, *scope, []byte(base64.RawURLEncoding.EncodeToString(secret))); err != nil {
		return err
	}
	value := store.Scope{Name: scope.String(), AuthorityPublic: authority.PublicString(private.Public().(ed25519.PublicKey)), AuthorityKeyFile: authorityPath, NamespaceKeyFile: namespacePath}
	if err := state.PutScope(ctx, value); err != nil {
		_ = os.Remove(namespacePath)
		// The cluster signing key may already serve other namespaces.
		return fmt.Errorf("persistence_failed: create scope: %w", err)
	}
	return a.emit(f.bools["json"], map[string]any{"ref": "scope/" + scope.String(), "status": "created"}, "scope/"+scope.String()+" created")
}

func (a App) scopeInvite(ctx context.Context, state *store.Store, f flags) error {
	role, err := f.required("role")
	if err != nil {
		return err
	}
	if role != "member" && role != "viewer" && role != "publisher" && role != "forwarder" {
		return errors.New("invalid_input: role must be member, viewer, publisher, or forwarder")
	}
	scopeValue, err := state.Scope(ctx, f.args[0])
	if err != nil {
		return err
	}
	scope, err := parseScope(scopeValue.Name)
	if err != nil {
		return err
	}
	run, err := state.Run(ctx, "authority/"+scope.Cluster)
	if err != nil || localPipeStatus(run, nil) != "ready" || run.Address == "" {
		return errors.New("authority_unreachable: authority must be ready")
	}
	duration := 24 * time.Hour
	if raw := f.values["expires"]; raw != "" {
		duration, err = time.ParseDuration(raw)
		if err != nil {
			return err
		}
	}
	if duration <= 0 {
		return errors.New("invalid_input: expires must be positive")
	}
	private, err := authority.ReadPrivate(scopeValue.AuthorityKeyFile)
	if err != nil {
		return err
	}
	namespace, err := os.ReadFile(scopeValue.NamespaceKeyFile)
	if err != nil {
		return err
	}
	token, err := authority.NewToken("membership.invite", *scope, "invitee", "", duration)
	if err != nil {
		return err
	}
	token.Role = role
	token.AuthorityAddress = run.Address
	token.NamespaceKey = strings.TrimSpace(string(namespace))
	if err := token.Sign(private); err != nil {
		return err
	}
	encoded, err := authority.Encode(token)
	if err != nil {
		return err
	}
	return a.emit(f.bools["json"], map[string]any{"scope": scope.String(), "role": role, "token": encoded, "expires_at": token.ExpiresAt}, encoded)
}

func (a App) scopeJoin(ctx context.Context, state *store.Store, f flags) error {
	tokenValue := f.values["token"]
	token, err := authority.Decode(tokenValue)
	if err != nil {
		return errors.New("invalid_input: invalid membership invite encoding")
	}
	public, err := authority.PublicFromString(token.Issuer)
	if err != nil {
		return err
	}
	if err := token.Verify(public, time.Now().UTC()); err != nil {
		return err
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(token.NamespaceKey)
	if token.Type != "membership.invite" || token.AuthorityAddress == "" || err != nil || len(secret) != 32 || len(token.NamespaceKey) != 43 {
		return errors.New("invalid_input: invalid membership invite")
	}
	switch token.Role {
	case "member", "viewer", "publisher", "forwarder":
	default:
		return errors.New("invalid_input: invalid membership role")
	}
	scope := token.Scope.String()
	// An invite authenticates its issuer, not a right to replace local trust.
	if _, err := state.Scope(ctx, scope); err == nil {
		return errors.New("conflict: this installation already owns the Scope")
	} else if !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	if prior, err := state.Membership(ctx, scope); err == nil {
		if prior.AuthorityPublic != token.Issuer {
			return errors.New("conflict: Scope already joined with a different authority")
		}
	} else if !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	clientPath := state.SecretPath("memberships", strings.ReplaceAll(scope, "/", "-")+".key")
	if _, err := authority.GeneratePrivate(clientPath); err != nil {
		return err
	}
	namespacePath := state.SecretPath("namespaces", token.Scope.Cluster, token.Scope.Namespace, "current.secret")
	if err := writeNamespaceSecret(state, token.Scope, []byte(token.NamespaceKey)); errors.Is(err, os.ErrExist) {
		info, err := os.Lstat(namespacePath)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() != int64(len(token.NamespaceKey)) {
			return errors.New("conflict: existing namespace secret cannot be verified")
		}
		if prior, err := os.ReadFile(namespacePath); err != nil || string(prior) != token.NamespaceKey {
			return errors.New("conflict: invite cannot replace an existing namespace secret")
		}
	} else if err != nil {
		return err
	}
	membership := store.Membership{Scope: scope, Role: token.Role, Token: tokenValue, AuthorityPublic: token.Issuer, AuthorityAddress: token.AuthorityAddress, ClientKeyFile: clientPath}
	if err := state.PutMembership(ctx, membership); err != nil {
		return err
	}
	return a.emit(f.bools["json"], map[string]any{"ref": "scope/" + scope, "role": token.Role, "status": "joined"}, "scope/"+scope+" joined")
}

func (a App) authorityStart(ctx context.Context, state *store.Store, f flags) error {
	if f.bools["detach"] {
		return errors.New("invalid_input: detached authority start is not supported; on macOS use 'tubo supervise install authority/<cluster> --scope <cluster/namespace>'")
	}
	ref := "authority/" + f.args[0]
	if err := reserveForeground(ctx, state, ref, "authority"); err != nil {
		return err
	}
	err := appRuntime.RunAuthority(ctx, state, f.args[0], f.values["scope"])
	cleanupStarting(ctx, state, ref)
	return err
}

func (a App) relay(ctx context.Context, state *store.Store, f flags) error {
	listen, err := f.required("listen")
	if err != nil {
		return err
	}
	publicAddress, err := f.required("public-addr")
	if err != nil {
		return err
	}
	swarmKey := f.values["swarm-key"]
	if err := reserveForeground(ctx, state, "relay/default", "relay"); err != nil {
		return err
	}
	err = appRuntime.RunRelay(ctx, state, listen, publicAddress, swarmKey, f.values["expect-peer-id"])
	cleanupStarting(ctx, state, "relay/default")
	return err
}

func (a App) joinOverlay(ctx context.Context, state *store.Store, f flags) error {
	relay, err := f.required("relay")
	if err != nil {
		return err
	}
	key, err := f.required("swarm-key")
	if err != nil {
		return err
	}
	absolute, err := filepath.Abs(key)
	if err != nil {
		return err
	}
	reachability := f.values["force-reachability"]
	if reachability == "" {
		reachability = "private"
	}
	if reachability != "private" && reachability != "public" {
		return errors.New("invalid_input: force-reachability must be private or public")
	}
	if err := store.ValidateOverlay([]string{relay}, absolute, reachability); err != nil {
		return fmt.Errorf("invalid_input: join overlay: %w", err)
	}
	if err := state.PutOverlay(ctx, relay, absolute, reachability); err != nil {
		return err
	}
	return a.emit(f.bools["json"], map[string]any{"ref": "overlay/default", "relay": relay, "status": "configured"}, "overlay/default configured")
}

func (a App) revoke(ctx context.Context, state *store.Store, f flags) error {
	rawType, id := f.args[0], f.args[1]
	if rawType == "session" {
		// Session IDs are minted at open. Writing a row after that check
		// cannot terminate an active stream or prevent a new session ID.
		return errors.New("unsupported: cannot revoke an individual live session; stop the owner Pipe to end its streams and revoke pipe-access to block new opens")
	}
	if rawType != "invite" && rawType != "pipe-access" && rawType != "pipe-publish" {
		return errors.New("invalid_input: revoke type must be invite, pipe-access, or pipe-publish")
	}

	// Family resolution. Only `revoke invite <jti>` disambiguates between the
	// EXACT (Journey A) and SCOPED (legacy share.invite) invite families, and
	// it does so deterministically from persisted evidence: if the JTI was
	// redeemed through the exact redemption path (kind='exact') it revokes as
	// subject_type=exact.invite under the resolved exact Pipe ID; otherwise it
	// preserves the legacy scoped behavior (subject_type=share.invite in the
	// current Scope). A persistence error during resolution fails closed and
	// never falls back to the scoped family.
	typeName, scope := rawType, ""
	epoch := uint64(1)
	switch rawType {
	case "invite":
		// Only an explicit JTI may use persisted family resolution. Authenticate
		// a full invite at its signed issuance time: this identifies a revocation
		// target even after expiry. It never authorizes redemption or an open.
		if f.bools["token-stdin"] || !strings.HasPrefix(id, "jti_") {
			invite, err := accesslease.DecodeInvite(id)
			if err != nil || invite.Verify(invite.IssuedAt, "") != nil {
				return errors.New("invalid_input: revoke requires a signed exact invite or a redeemed JTI")
			}
			pipe, ownerKey, _, err := state.Pipe(ctx, invite.AudiencePipeID)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return fmt.Errorf("persistence_failed: revoke invite: %w", err)
			}
			if err != nil || pipe.PipeID != invite.AudiencePipeID || ownerKey == "" {
				return errors.New("invalid_input: revoke the invite on the machine that owns the Pipe")
			}
			typeName = "exact.invite"
			scope = invite.AudiencePipeID
			id = invite.JTI
			break
		}
		kind, exactScope, resolveErr := state.ResolveRevokeInvite(ctx, id)
		if resolveErr != nil {
			return fmt.Errorf("persistence_failed: exact invite resolution: %w", resolveErr)
		}
		if kind == "exact" {
			typeName = "exact.invite"
			scope = exactScope
		} else {
			typeName = "share.invite"
			current, curErr := state.CurrentScope(ctx)
			if os.IsNotExist(curErr) || errors.Is(curErr, domain.ErrNotFound) {
				return errors.New("not_found: no exact redemption or current Scope; for an unredeemed exact invite use 'tubo revoke invite --token-stdin' on the owner")
			}
			if curErr != nil {
				return curErr
			}
			scope = current
		}
	default:
		// Resolve IDs and refs through the same local publication. An
		// arbitrary ID or a recipient's local listener is not an authority.
		spec, ownerKey, _, pipeErr := state.Pipe(ctx, id)
		if errors.Is(pipeErr, domain.ErrNotFound) {
			return errors.New("not_found: revoke requires a published Pipe ref or ID on its owner; check 'tubo get pipes --wide'")
		}
		if pipeErr != nil {
			return fmt.Errorf("persistence_failed: find publication: %w", pipeErr)
		}
		if spec.Ingress.Kind != domain.IngressTubo || ownerKey == "" {
			return errors.New("invalid_input: revoke access on the publishing machine, not the local listener")
		}
		id = spec.PipeID
		// Exact redemption, renewal and admission always read the Pipe ID
		// epoch, even when the same publication also has a discovery Scope.
		scope = id
		if typeName == "pipe-publish" {
			if spec.Scope == nil {
				return errors.New("invalid_input: pipe-publish requires a scoped publication; use pipe-access for an exact Pipe")
			}
			scope = spec.Scope.String()
			// Startup checks the local publish epoch. A remote write would
			// not fence that grant on this publisher.
			if _, err := state.Scope(ctx, scope); errors.Is(err, domain.ErrNotFound) {
				return errors.New("unsupported: pipe-publish requires a co-located Scope authority; stop the publisher to take it offline")
			} else if err != nil {
				return fmt.Errorf("persistence_failed: look up local Scope authority: %w", err)
			}
		}
	}
	// A pipe-access (or pipe-publish) revocation advances the authoritative
	// epoch by one so the current accepted relationship becomes stale and a
	// fresh share+accept at the new epoch re-authorizes (never a permanent
	// kill switch). The epoch is monotonic: it can never move backwards.
	if typeName == "pipe-access" || typeName == "pipe-publish" {
		current, curErr := state.RevocationEpoch(ctx, scope, typeName, id)
		if curErr != nil {
			return fmt.Errorf("persistence_failed: revocation epoch: %w", curErr)
		}
		epoch = current + 1
	}
	if _, membershipErr := state.Membership(ctx, scope); membershipErr == nil && typeName == "share.invite" {
		h, _, hostErr := a.Network.OpenOverlayHost(ctx, state, fmt.Sprintf("revoke-%d", os.Getpid()))
		if hostErr != nil {
			return hostErr
		}
		revokeErr := appRuntime.RequestRevoke(ctx, state, h, scope, typeName, id, epoch)
		_ = h.Close()
		if revokeErr != nil {
			return revokeErr
		}
	} else if membershipErr != nil && !errors.Is(membershipErr, domain.ErrNotFound) {
		return fmt.Errorf("persistence_failed: look up revocation authority: %w", membershipErr)
	} else if err := state.Revoke(ctx, scope, typeName, id, epoch); err != nil {
		return fmt.Errorf("persistence_failed: %w", err)
	}
	return a.emit(f.bools["json"], map[string]any{"scope": scope, "subject_type": typeName, "subject_jti": id, "revoked": true}, "revoked "+typeName+"/"+id)
}

// currentTime returns the injected or real wall clock in UTC.
func (a App) currentTime() time.Time {
	if a.now != nil {
		return a.now().UTC()
	}
	return time.Now().UTC()
}

func degradedRunError(ref string) error {
	return withTry(fmt.Errorf("conflict: %s is already running but degraded", ref), "check its logs: tubo logs "+ref)
}

func reserveForeground(ctx context.Context, state *store.Store, ref, kind string) error {
	if _, err := prepareRunStart(ctx, state, ref, false); err != nil {
		return err
	}
	return state.ReserveRun(ctx, ref, kind)
}

func cleanupStarting(ctx context.Context, state *store.Store, ref string) {
	ctx = context.WithoutCancel(ctx)
	if run, err := state.Run(ctx, ref); err == nil && run.Status == "starting" && run.PID == os.Getpid() {
		if live, err := runProcessLive(run); err == nil && live {
			_ = state.DeleteRun(ctx, run)
		}
	}
}

// Called only after Wait. A killed child cannot run its own deferred cleanup.
// Preserve any replacement or unverifiable row for normal reconciliation.
func cleanupExitedChild(ctx context.Context, state *store.Store, ref string, pid int) {
	ctx = context.WithoutCancel(ctx)
	run, err := state.Run(ctx, ref)
	if err != nil || run.PID != pid {
		return
	}
	if _, err := store.ProcessIdentity(pid); errors.Is(err, store.ErrProcessGone) {
		_ = state.DeleteRun(ctx, run)
	}
}

// runPipeForeground runs a Pipe in this process. exactAccess is the injected
// neutral L2 access acquirer (openauth contract) composed by the process
// composition root; scoped / non-exact runs never invoke it.
func (a App) runPipeForeground(ctx context.Context, state *store.Store, ref string, exactAccess openauth.AccessAcquirer) error {
	if err := reserveForeground(ctx, state, ref, "pipe"); err != nil {
		return err
	}
	err := a.Network.RunPipe(ctx, state, ref, exactAccess)
	cleanupStarting(ctx, state, ref)
	return err
}

func writeNamespaceSecret(state *store.Store, scope domain.Scope, data []byte) error {
	root, err := os.OpenRoot(state.SecretPath())
	if err != nil {
		return err
	}
	defer root.Close()
	var dir string
	for _, part := range []string{"namespaces", scope.Cluster, scope.Namespace} {
		dir = filepath.Join(dir, part)
		if err := root.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		info, err := root.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
			return errors.New("conflict: unsafe namespace directory")
		}
	}
	path := filepath.Join(dir, "current.secret")
	file, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return finishSecret(file, data, func() { _ = root.Remove(path) })
}

// The output of keygen can be outside TUBO_HOME: never change permissions
// of a caller-selected existing directory or replace an existing file.
func createSecretFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return finishSecret(file, data, func() { _ = os.Remove(path) })
}

func finishSecret(file *os.File, data []byte, cleanup func()) error {
	_, err := file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		cleanup()
	}
	return err
}

func loadOrGeneratePrivate(path string) (ed25519.PrivateKey, error) {
	private, err := authority.ReadPrivate(path)
	if err == nil {
		return private, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	return authority.GeneratePrivate(path)
}

func parseScope(raw string) (*domain.Scope, error) {
	parts := strings.Split(raw, "/")
	if len(parts) != 2 {
		return nil, errors.New("invalid_input: scope must be cluster/namespace")
	}
	value := &domain.Scope{Cluster: parts[0], Namespace: parts[1]}
	return value, value.Validate()
}
