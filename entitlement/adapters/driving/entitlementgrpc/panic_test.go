package entitlementgrpc_test

import (
	"context"
	"net"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/truongpx396/intel-payment/api/entitlementv1"
	"github.com/truongpx396/intel-payment/entitlement/adapters/driving/entitlementgrpc"
	"github.com/truongpx396/intel-payment/entitlement/domain"
	"github.com/truongpx396/intel-payment/entitlement/ports"
	md "github.com/truongpx396/intel-payment/metering/domain"
)

// panickingEntitlements panics on the two calls the door makes; the rest of the port is never reached.
type panickingEntitlements struct {
	ports.Entitler
	calls atomic.Int32
}

func (p *panickingEntitlements) Check(context.Context, md.Scope, []domain.CheckRequest) ([]domain.CheckResult, error) {
	p.calls.Add(1)
	panic("a nil map in the resolver")
}

func (p *panickingEntitlements) Resolve(context.Context, md.Scope) ([]domain.Grant, error) {
	p.calls.Add(1)
	panic("a nil map in the resolver")
}

// A panic in a handler is one failed call, not a dead process: gRPC recovers none itself, so whatever leaves a handler
// takes paymentd with it, and every other caller's Admit along with it.
func TestAPanicInAHandlerIsOneFailedCall(t *testing.T) {
	t.Parallel()
	broken := &panickingEntitlements{}
	srv, err := entitlementgrpc.New(entitlementgrpc.Config{Entitler: broken, Checker: broken, Caller: inT1})
	if err != nil {
		t.Fatal(err)
	}
	// The test's last resort records what would have ended the process.
	var escaped atomic.Int32
	gs := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if recover() != nil {
				escaped.Add(1)
				err = status.Error(codes.Unknown, "the panic escaped the handler")
			}
		}()
		return next(ctx, req)
	}))
	lis := bufconn.Listen(1 << 20)
	srv.Register(gs)
	go func() { _ = gs.Serve(lis) }()
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(); gs.Stop(); _ = lis.Close() })
	client := pb.NewEntitlementClient(conn)

	_, checkErr := client.Check(ctx(t), &pb.CheckRequest{Scope: scope(""), Checks: []*pb.Query{q("seats")}})
	_, resolveErr := client.Resolve(ctx(t), &pb.ResolveRequest{Scope: scope("")})

	for call, err := range map[string]error{"Check": checkErr, "Resolve": resolveErr} {
		if status.Code(err) != codes.Internal {
			t.Errorf("%s = %v, want codes.Internal", call, err)
		}
	}
	if n := escaped.Load(); n != 0 || broken.calls.Load() != 2 {
		t.Fatalf("%d panics escaped a handler (%d calls reached it): in paymentd the first ends the process", n, broken.calls.Load())
	}
}
