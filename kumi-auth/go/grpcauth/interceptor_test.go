package grpcauth

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

const (
	checkMethod = "/grpc.health.v1.Health/Check"
	watchMethod = "/grpc.health.v1.Health/Watch"
	readScope   = "platform:health:read"
)

var (
	knownTenant = ids.NewV7()
	quiet       = slog.New(slog.DiscardHandler)
)

type fakeResolver struct{}

func (fakeResolver) Resolve(_ context.Context, id ids.UUID) (tenancy.Tenant, error) {
	if id != knownTenant {
		return tenancy.Tenant{}, errs.New(errs.TenantNotResolved, "unknown tenant")
	}
	return tenancy.Tenant{ID: id, Resources: tenancy.Resources{Schema: "acme"}}, nil
}

func newPolicy(t *testing.T) *auth.RoutePolicy {
	t.Helper()
	policy, err := auth.NewRoutePolicy(map[string]auth.Permission{checkMethod: readScope, watchMethod: readScope})
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

type tenantCheckingHealth struct {
	*health.Server
}

func (h tenantCheckingHealth) Check(ctx context.Context, req *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	if _, err := tenancy.Require(ctx); err != nil {
		return nil, err
	}
	return h.Server.Check(ctx, req)
}

func startServer(t *testing.T, issuer testIssuerKey) healthpb.HealthClient {
	t.Helper()
	verifier := issuer.newVerifier(t)
	server := grpc.NewServer(
		grpc.UnaryInterceptor(UnaryServerInterceptor(verifier, newPolicy(t), fakeResolver{}, quiet)),
		grpc.StreamInterceptor(StreamServerInterceptor(verifier, newPolicy(t), fakeResolver{}, quiet)),
	)
	healthpb.RegisterHealthServer(server, tenantCheckingHealth{health.NewServer()})
	listener := bufconn.Listen(1 << 20)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return healthpb.NewHealthClient(conn)
}

func withToken(token string) context.Context {
	if token == "" {
		return context.Background()
	}
	return metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+token)
}

func assertStatus(t *testing.T, err error, code codes.Code, reason errs.Code) {
	t.Helper()
	st, _ := status.FromError(err)
	if st.Code() != code {
		t.Fatalf("code = %s, err = %v", st.Code(), err)
	}
	if reason == "" {
		return
	}
	for _, detail := range st.Details() {
		if info, ok := detail.(*errdetails.ErrorInfo); ok && info.Reason == string(reason) && info.Domain == errorDomain {
			return
		}
	}
	t.Fatalf("no ErrorInfo %s in %v", reason, st.Details())
}

func TestUnaryInterceptor(t *testing.T) {
	issuer := newTestIssuer(t)
	client := startServer(t, issuer)
	cases := []struct {
		name   string
		token  string
		code   codes.Code
		reason errs.Code
	}{
		{"valid", issuer.signToken(t, knownTenant, readScope), codes.OK, ""},
		{"no token", "", codes.Unauthenticated, errs.Unauthenticated.Code},
		{"forged", newTestIssuer(t).signToken(t, knownTenant, readScope), codes.Unauthenticated, errs.Unauthenticated.Code},
		{"unsigned", "e30.eyJ0aWQiOiJ4In0.unsigned", codes.Unauthenticated, errs.Unauthenticated.Code},
		{"missing scope", issuer.signToken(t, knownTenant, "platform:health:write"), codes.PermissionDenied, errs.InsufficientScope.Code},
		{"unknown tenant", issuer.signToken(t, ids.NewV7(), readScope), codes.Unauthenticated, errs.TenantNotResolved.Code},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := client.Check(withToken(tc.token), &healthpb.HealthCheckRequest{})
			assertStatus(t, err, tc.code, tc.reason)
		})
	}
}

func TestStreamInterceptor(t *testing.T) {
	issuer := newTestIssuer(t)
	client := startServer(t, issuer)
	ok, err := client.Watch(withToken(issuer.signToken(t, knownTenant, readScope)), &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ok.Recv(); err != nil {
		t.Fatalf("authorized stream: %v", err)
	}
	denied, err := client.Watch(withToken(issuer.signToken(t, knownTenant)), &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = denied.Recv()
	assertStatus(t, err, codes.PermissionDenied, errs.InsufficientScope.Code)
}

func TestMethodWithoutPolicyIsDenied(t *testing.T) {
	issuer := newTestIssuer(t)
	g := guard{verifier: issuer.newVerifier(t), policy: newPolicy(t), resolver: fakeResolver{}, logger: quiet}
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+issuer.signToken(t, knownTenant, readScope)))
	_, err := g.authorize(ctx, "/grpc.health.v1.Health/List")
	assertStatus(t, err, codes.PermissionDenied, errs.InsufficientScope.Code)
}

func TestStreamContextCarriesTheTenant(t *testing.T) {
	ctx := tenancy.WithTenant(context.Background(), tenancy.Tenant{ID: knownTenant})
	stream := &scopedStream{ctx: ctx}
	if tenant, ok := tenancy.FromContext(stream.Context()); !ok || tenant.ID != knownTenant {
		t.Fatal("tenant lost")
	}
}

func TestUnknownErrorsBecomeInternal(t *testing.T) {
	g := guard{logger: quiet}
	assertStatus(t, g.toStatus(context.Background(), checkMethod, errors.New("boom")), codes.Internal, errs.Internal.Code)
}
