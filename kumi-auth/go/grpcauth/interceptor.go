package grpcauth

import (
	"context"
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

const (
	authorizationKey = "authorization"
	errorDomain      = "kumi.dev"
)

type guard struct {
	verifier *auth.Verifier
	policy   *auth.RoutePolicy
	resolver tenancy.Resolver
	logger   *slog.Logger
}

// The policy is keyed by the full gRPC method name, e.g. "/kumi.kura.ledger.v1.LedgerService/CreateTransaction".
func UnaryServerInterceptor(verifier *auth.Verifier, policy *auth.RoutePolicy, resolver tenancy.Resolver, logger *slog.Logger) grpc.UnaryServerInterceptor {
	g := guard{verifier: verifier, policy: policy, resolver: resolver, logger: logger}
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		ctx, err := g.authorize(ctx, info.FullMethod)
		if err != nil {
			return nil, err
		}
		return handler(ctx, req)
	}
}

func StreamServerInterceptor(verifier *auth.Verifier, policy *auth.RoutePolicy, resolver tenancy.Resolver, logger *slog.Logger) grpc.StreamServerInterceptor {
	g := guard{verifier: verifier, policy: policy, resolver: resolver, logger: logger}
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		ctx, err := g.authorize(stream.Context(), info.FullMethod)
		if err != nil {
			return err
		}
		return handler(srv, &scopedStream{ServerStream: stream, ctx: ctx})
	}
}

type scopedStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *scopedStream) Context() context.Context { return s.ctx }

func (g guard) authorize(ctx context.Context, method string) (context.Context, error) {
	header := ""
	if values := metadata.ValueFromIncomingContext(ctx, authorizationKey); len(values) > 0 {
		header = values[0]
	}
	claims, err := g.verifier.VerifyAuthorization(ctx, header)
	if err != nil {
		return nil, g.toStatus(ctx, method, err)
	}
	ctx = auth.WithClaims(ctx, claims)
	if err = g.policy.Authorize(ctx, method); err != nil {
		return nil, g.toStatus(ctx, method, err)
	}
	tenant, err := g.resolver.Resolve(ctx, claims.TenantID)
	if err != nil {
		return nil, g.toStatus(ctx, method, err)
	}
	return tenancy.WithTenant(ctx, tenant), nil
}

func (g guard) toStatus(ctx context.Context, method string, err error) error {
	e, ok := errs.As(err)
	if !ok {
		e = errs.Wrap(errs.Internal, err, "")
	}
	def := e.Definition()
	switch def.Code {
	case errs.Unavailable.Code, errs.Internal.Code:
		g.logger.ErrorContext(ctx, "grpc authorization failed", "method", method, "error", err)
	default:
		g.logger.InfoContext(ctx, "grpc request denied", "method", method, "error", err)
	}
	message := def.Title
	if e.Detail() != "" {
		message = e.Detail()
	}
	st := status.New(codes.Code(def.GRPCCode), message) //nolint:gosec // the catalog holds only the codes of gRPC, 0 to 16
	withInfo, detailErr := st.WithDetails(&errdetails.ErrorInfo{Reason: string(def.Code), Domain: errorDomain})
	if detailErr != nil {
		return st.Err()
	}
	return withInfo.Err()
}
