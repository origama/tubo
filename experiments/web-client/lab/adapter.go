// Copied into the isolated runtime snapshot by build.sh. Install the real
// receiving handlers, but use test-owned hosts instead of production bootstrap.
package runtime

import (
	"context"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/origama/tubo/internal/domain"
	wire "github.com/origama/tubo/internal/protocol"
	"github.com/origama/tubo/internal/store"
	"time"
)

func InstallBrowserLab(ctx context.Context, h host.Host, state *store.Store, pipeID, target string) (func(), error) {
	svc := domain.ServiceSpec{Ref: domain.Ref{Kind: domain.KindService, Name: "postcard"}, Kind: domain.ServiceHTTP, Target: target}
	pipe := domain.PipeSpec{Ref: domain.Ref{Kind: domain.KindPipe, Name: "postcard"}, PipeID: pipeID, Target: svc.Ref, Ingress: domain.PipeIngress{Kind: domain.IngressTubo}, Visibility: domain.VisibilityUnlisted, Access: domain.AccessInviteOnly}
	if err := svc.Validate(); err != nil {
		return nil, err
	}
	if err := pipe.Validate(); err != nil {
		return nil, err
	}
	node := NewNodeRuntime(ctx)
	pr, err := node.NewPipeRuntime()
	if err != nil {
		node.Close()
		return nil, err
	}
	srv := &tunnelServer{ctx: ctx, state: state, spec: pipe, service: svc, authorizer: loadExactAuthorizer(state, pipeID), runtime: pr}
	const ttl = 15 * time.Second // short enough to test a real expiry boundary
	h.SetStreamHandler(wire.ExactRedemptionID, newExactRedemptionHandler(state, pipeID, ttl).handle)
	h.SetStreamHandler(wire.ExactRenewalID, newExactRenewalHandler(state, pipeID, ttl).handle)
	h.SetStreamHandler(wire.TunnelID, srv.handle)
	return node.Close, nil
}
