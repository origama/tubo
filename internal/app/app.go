package app

import (
	"context"
	"sync"

	"github.com/libp2p/go-libp2p/core/protocol"

	"github.com/origama/tubo/internal/openauth"
	"github.com/origama/tubo/internal/reachability"
	appRuntime "github.com/origama/tubo/internal/runtime"
	"github.com/origama/tubo/internal/store"
	"github.com/origama/tubo/internal/usecase"
)

// Neutral exact-path protocol identifiers shared by every consumer.
const (
	RedemptionProtocol = "/tubo/exact-redemption/1"
	RenewalProtocol    = "/tubo/exact-renewal/1"
)

// Assembly binds one opened state directory and one Network to the L4 use
// cases. It is a value: no package-global state, no process environment.
type Assembly struct {
	State   *store.Store
	Network appRuntime.Network
	// ResolveDefault overrides verified-default relay resolution (tests).
	ResolveDefault func(context.Context) (*reachability.Provider, error)
}

// UseCases wires the Journey A composition root: narrow store adapters,
// redemption/renewal clients, owner locator, epoch reader and the durable
// binding and ephemeral lease cache ports. Reachability and the runtime
// starter are wired per operation, never here.
func (a Assembly) UseCases() usecase.UseCases {
	uc := usecase.New(
		store.NewServiceRepoAdapter(a.State),
		store.NewPipeRepoAdapter(a.State),
	)
	uc.Secrets = a.State.SecretPath()
	resolve := a.ResolveDefault
	if resolve == nil {
		resolve = a.Network.Bootstrap.Resolve
	}
	uc.OwnerLocator = NewOwnerRedemptionLocator(a.State, resolve)
	uc.RedemptionProtocol = RedemptionProtocol
	uc.Redemption = appRuntime.NewExactRedemptionClient(a.State.SecretPath())
	uc.Renewal = appRuntime.NewExactRenewalClient(a.State.SecretPath())
	uc.Bindings = store.NewRemotePipeBindingAdapter(a.State)
	uc.LeaseCache = store.NewAccessLeaseCacheAdapter(a.State)
	uc.ExactEpoch = store.NewExactEpochAdapter(a.State)
	return uc
}

// PipeAcquirer composes the neutral L2 exact access acquirer over the L4
// accepted-binding use case. It is lazy: no host is opened until the exact
// downstream open path actually acquires access (renewal). keyName selects the
// acquirer's host identity; concurrent acquirers in one process need distinct
// names so no two live hosts share a peer ID. The returned release closes the
// lazily opened host, if any; it is idempotent.
func (a Assembly) PipeAcquirer(ctx context.Context, keyName string) (openauth.AccessAcquirer, func()) {
	var (
		mu    sync.Mutex
		reach *appRuntime.ExactReachabilityAcquirer
	)
	acquirer := appRuntime.NewLazyUseCaseAccessAcquirer(a.UseCases(), func() (usecase.ReachabilityAcquirer, error) {
		r, err := a.Network.NewNamedExactReachabilityAcquirer(ctx, a.State, protocol.ID(RenewalProtocol), keyName)
		if err != nil {
			return nil, err
		}
		mu.Lock()
		reach = r
		mu.Unlock()
		return r, nil
	})
	release := func() {
		mu.Lock()
		r := reach
		reach = nil
		mu.Unlock()
		if r != nil {
			_ = r.Close()
		}
	}
	return acquirer, release
}

// Reach opens an exact reachability acquirer for one protocol.
func (a Assembly) Reach(ctx context.Context, proto, keyName string) (*appRuntime.ExactReachabilityAcquirer, error) {
	return a.Network.NewNamedExactReachabilityAcquirer(ctx, a.State, protocol.ID(proto), keyName)
}
