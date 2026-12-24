package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	entitlementpb "github.com/truongpx396/intel-payment/api/entitlementv1"
	"github.com/truongpx396/intel-payment/metering/adapters/driving/auth"
)

// The server paymentd builds recovers above its authentication, so a panic in either is one failed call. A handler's own
// guard cannot reach the authenticator, which runs before any handler.
func TestThePaymentdGRPCServerSurvivesAPanicBeforeTheHandler(t *testing.T) {
	t.Parallel()
	panics := auth.AuthenticatorFunc(func(context.Context, auth.Credential) (auth.Principal, error) {
		panic("a nil map in the authenticator")
	})
	gs := grpc.NewServer(grpcOptions(panics, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)...)
	entitlementpb.RegisterEntitlementServer(gs, entitlementpb.UnimplementedEntitlementServer{})
	lis := bufconn.Listen(1 << 20)
	go func() { _ = gs.Serve(lis) }()
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(); gs.Stop(); _ = lis.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for range 2 {
		if _, err := entitlementpb.NewEntitlementClient(conn).Resolve(ctx, &entitlementpb.ResolveRequest{}); status.Code(err) != codes.Internal {
			t.Fatalf("a call whose authentication panicked = %v, want codes.Internal", err)
		}
	}
}
