package main

import (
	"context"
	"strings"
	"sync/atomic"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/truongpx396/intel-payment/metering/ports"
)

// stopping adds to readiness the one thing only this process knows: that it has been told to go. It is what a balancer
// reads during PAYMENT_SHUTDOWN_DELAY, while the listeners are still open.
type stopping struct {
	ports.Readiness
	now atomic.Bool
}

// Check implements ports.Readiness.
func (s *stopping) Check(ctx context.Context) ports.ReadyReport {
	rep := s.Readiness.Check(ctx)
	if s.now.Load() {
		rep.Problems = append(rep.Problems, "the service is stopping")
	}
	return rep
}

// grpcHealth is grpc.health.v1 for the whole server (the empty service name). A Check answers what /readyz does, so an
// orchestrator may probe either door. A Watch reports only that the service is stopping.
type grpcHealth struct {
	*health.Server
	ready ports.Readiness
}

// Check implements healthpb.HealthServer.
func (h grpcHealth) Check(ctx context.Context, req *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	res, err := h.Server.Check(ctx, req)
	if err != nil || res.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		return res, err
	}
	if report := h.ready.Check(ctx); !report.Ready() {
		res.Status = healthpb.HealthCheckResponse_NOT_SERVING
	}
	return res, nil
}

// openProbes lets a health probe through without a credential, as /healthz and /readyz are: it says whether the process
// takes calls and nothing else.
func openProbes(auth grpc.UnaryServerInterceptor) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		if strings.HasPrefix(info.FullMethod, "/"+healthpb.Health_ServiceDesc.ServiceName+"/") {
			return next(ctx, req)
		}
		return auth(ctx, req, info, next)
	}
}
