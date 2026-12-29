package runtime

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	core "github.com/libp2p/go-libp2p/core/network"

	"github.com/origama/tubo/internal/domain"
	"github.com/origama/tubo/internal/openauth"
	wire "github.com/origama/tubo/internal/protocol"
	"github.com/origama/tubo/internal/store"
)

// Record the neutral request that serve builds from the actual handshake.
type fakeOpenAuthorizer struct {
	auth    openauth.Authorization
	err     error
	calls   int
	request openauth.OpenRequest
}

func (f *fakeOpenAuthorizer) AuthorizeOpen(_ context.Context, req openauth.OpenRequest) (openauth.Authorization, error) {
	f.calls++
	f.request = req
	return f.auth, f.err
}

const seamPID = "pip_x"
const seamPub = "client-public-key"

func newOpen() wire.OpenPipe {
	return wire.OpenPipe{PipeID: seamPID, ChallengeProof: "proof", AccessLease: "lease", HopLimit: 3}
}

// Unlike net.Pipe, a muxed stream may discard queued bytes on Reset.
// Exercise handle, not just serve, to check the final transport action.
type bufferedDenialStream struct {
	core.Stream
	request, response bytes.Buffer
	failResult        bool
	closed, reset     int
}

func (s *bufferedDenialStream) SetDeadline(time.Time) error { return nil }
func (s *bufferedDenialStream) Read(p []byte) (int, error)  { return s.request.Read(p) }
func (s *bufferedDenialStream) Write(p []byte) (int, error) {
	if s.failResult && s.request.Len() == 0 {
		return 0, io.ErrClosedPipe
	}
	return s.response.Write(p)
}
func (s *bufferedDenialStream) Close() error { s.closed++; return nil }
func (s *bufferedDenialStream) Reset() error { s.reset++; s.response.Reset(); return nil }

func TestHandlePreservesTerminalDenial(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		truncated, failWrite bool
	}{
		{"denied", false, false}, {"truncated open", true, false}, {"failed denial write", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := &bufferedDenialStream{failResult: tc.failWrite}
			if err := wire.WriteFrame(&stream.request, wire.ClientHello{Version: "2.0", ClientPublic: seamPub}); err != nil {
				t.Fatal(err)
			}
			if !tc.truncated {
				if err := wire.WriteFrame(&stream.request, newOpen()); err != nil {
					t.Fatal(err)
				}
			}
			s, owner, _ := buildPipeForwardServer(t, &fakeDownstreamRecorder{}, seamPID, mustRuntimeRef(t, "service/s1"))
			defer owner.Close()
			s.authorizer = &fakeOpenAuthorizer{err: errors.New("private detail")}
			s.dialFunc = func(domain.ServiceSpec) (net.Conn, error) { t.Fatal("denied open reached target"); return nil, nil }
			s.handle(stream)
			if tc.truncated || tc.failWrite {
				if stream.reset != 1 || stream.closed != 0 {
					t.Fatal("incomplete exchange must reset exactly once")
				}
				return
			}
			if stream.closed != 1 || stream.reset != 0 {
				t.Fatalf("complete denial: close=%d reset=%d", stream.closed, stream.reset)
			}
			var hello wire.ServerHello
			var result wire.OpenResult
			if err := wire.ReadFrame(&stream.response, &hello); err != nil {
				t.Fatal(err)
			}
			if err := wire.ReadFrame(&stream.response, &result); err != nil {
				t.Fatal(err)
			}
			if result.OK || result.ErrorCode != "authorization_denied" || result.Message != "authorization denied" || result.RetryClass != "terminal" || result.SessionID != "" || stream.response.Len() != 0 {
				t.Fatal("missing or malformed terminal denial")
			}
		})
	}
}

func TestAuthorizeOpenDenialNeverDialsTarget(t *testing.T) {
	now := time.Now().UTC()
	valid := openauth.Authorization{PipeID: seamPID, Subject: seamPub, ExpiresAt: now.Add(time.Minute)}
	denied := errors.New("private authority detail")
	cases := []struct {
		name string
		auth openauth.OpenAuthorizer
	}{
		{"authorizer denies", &fakeOpenAuthorizer{err: denied}},
		{"error overrides valid result", &fakeOpenAuthorizer{auth: valid, err: denied}},
		{"wrong pipe id", &fakeOpenAuthorizer{auth: openauth.Authorization{PipeID: "pip_other", Subject: seamPub, ExpiresAt: valid.ExpiresAt}}},
		{"wrong subject", &fakeOpenAuthorizer{auth: openauth.Authorization{PipeID: seamPID, Subject: "someone-else", ExpiresAt: valid.ExpiresAt}}},
		{"zero expiry", &fakeOpenAuthorizer{auth: openauth.Authorization{PipeID: seamPID, Subject: seamPub}}},
		{"expired", &fakeOpenAuthorizer{auth: openauth.Authorization{PipeID: seamPID, Subject: seamPub, ExpiresAt: now.Add(-time.Minute)}}},
		{"no injected authorizer", nil},
	}
	for _, tc := range cases {
		for _, target := range []string{"service/s1", "pipe/b"} {
			t.Run(tc.name+"/"+target, func(t *testing.T) {
				recorder := &fakeDownstreamRecorder{fail: errors.New("unexpected forwarding")}
				s, owner, _ := buildPipeForwardServer(t, recorder, seamPID, mustRuntimeRef(t, target))
				defer owner.Close()
				s.authorizer = tc.auth
				dials := 0
				s.dialFunc = func(domain.ServiceSpec) (net.Conn, error) {
					dials++
					return nil, errors.New("unexpected dial")
				}
				result := driveServe(t, s, newOpen())
				if dials != 0 || recorder.calls != 0 {
					t.Fatalf("denied open reached target: dials=%d forwards=%d", dials, recorder.calls)
				}
				if result.OK || result.ErrorCode != "authorization_denied" || result.Message != "authorization denied" || result.RetryClass != "terminal" || result.SessionID != "" {
					t.Fatalf("expected generic terminal denial without a session, got %+v", result)
				}
			})
		}
	}
}

func TestAuthorizeOpenHappyPathDialsTargetExactlyOnce(t *testing.T) {
	t.Setenv("TUBO_HOME", t.TempDir())
	state, err := store.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	s, owner, _ := buildPipeForwardServer(t, &fakeDownstreamRecorder{}, seamPID, mustRuntimeRef(t, "service/s1"))
	defer owner.Close()
	s.state = state
	a := &fakeOpenAuthorizer{auth: openauth.Authorization{PipeID: seamPID, Subject: seamPub, ExpiresAt: time.Now().Add(time.Minute)}}
	s.authorizer = a
	dials := 0
	s.dialFunc = func(domain.ServiceSpec) (net.Conn, error) {
		dials++
		if a.calls != 1 {
			return nil, errors.New("dial before authorization")
		}
		conn, peer := net.Pipe()
		_ = peer.Close() // End the in-memory session immediately after OpenOK.
		return conn, nil
	}
	open := newOpen()
	result := driveServe(t, s, open)
	if !result.OK || result.SessionID == "" || a.calls != 1 || dials != 1 {
		t.Fatalf("expected one authorization, dial and session, got %d, %d, %+v", a.calls, dials, result)
	}
	req := a.request
	if req.PipeID != open.PipeID || req.ClientPublic != seamPub || req.Challenge == "" || req.ChallengeProof != open.ChallengeProof || req.AccessLease != open.AccessLease || req.Now.IsZero() {
		t.Fatal("authorizer did not receive the complete handshake request")
	}
}

func TestAuthorizeOpenZeroExpiryNeverOk(t *testing.T) {
	// Compare at a fixed instant, including the exact expiry boundary.
	now := time.Unix(1_000_000_000, 0).UTC()
	for _, expiry := range []time.Time{{}, now} {
		s := &tunnelServer{authorizer: &fakeOpenAuthorizer{auth: openauth.Authorization{PipeID: seamPID, Subject: seamPub, ExpiresAt: expiry}}}
		if _, err := s.authorizeOpenOnly(context.Background(), seamPub, "challenge", newOpen(), now); err == nil {
			t.Fatalf("expiry %v must be rejected", expiry)
		}
	}
}

func TestAuthorizeOpenTargetUnreachableIsNotAuthorizationDenial(t *testing.T) {
	s, owner, _ := buildPipeForwardServer(t, &fakeDownstreamRecorder{}, "pip_a", mustRuntimeRef(t, "service/s1"))
	defer owner.Close()
	dials := 0
	s.dialFunc = func(domain.ServiceSpec) (net.Conn, error) {
		dials++
		return nil, errors.New("tcp dial failed")
	}
	open := newOpen()
	open.PipeID = s.spec.PipeID
	result := driveServe(t, s, open)
	if result.OK || result.ErrorCode != "target_unreachable" || dials != 1 {
		t.Fatalf("expected target_unreachable after one dial, got %+v (dials=%d)", result, dials)
	}
}
