// Package telemetry instruments HaaS operations with fixed names and bounded outcomes.
package telemetry

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

type Instruments struct {
	tracer              trace.Tracer
	provision           metric.Float64Histogram
	executions, cleanup metric.Int64Counter
}

type key struct{}

func (i *Instruments) Context(ctx context.Context) context.Context {
	if i == nil {
		return ctx
	}
	return context.WithValue(ctx, key{}, i)
}
func from(ctx context.Context) *Instruments { i, _ := ctx.Value(key{}).(*Instruments); return i }

func New(mp metric.MeterProvider, tp trace.TracerProvider, active func(context.Context) (int64, error)) (*Instruments, error) {
	m := mp.Meter("haas")
	i := &Instruments{tracer: tp.Tracer("haas")}
	var err error
	i.provision, err = m.Float64Histogram("haas.provision.duration", metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(.01, .05, .1, .25, .5, 1, 2, 5, 10, 30, 60, 120, 300))
	if err != nil {
		return nil, err
	}
	i.executions, err = m.Int64Counter("haas.executions")
	if err != nil {
		return nil, err
	}
	i.cleanup, err = m.Int64Counter("haas.cleanup.failures")
	if err != nil {
		return nil, err
	}
	_, err = m.Int64ObservableGauge("haas.environments.active", metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
		n, err := active(ctx)
		if err == nil {
			o.Observe(n)
		}
		return err
	}))
	return i, err
}

func Start(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	if i := from(ctx); i != nil {
		return i.tracer.Start(ctx, name, opts...)
	}
	return ctx, noop.Span{}
}

// End deliberately omits error text: engine errors may contain command arguments.
func End(span trace.Span, err error) {
	if err != nil {
		span.SetStatus(codes.Error, "")
	}
	span.End()
}

func Provision(ctx context.Context, start time.Time, err error) {
	if i := from(ctx); i != nil {
		outcome := "success"
		if err != nil {
			outcome = "error"
		}
		i.provision.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("outcome", outcome)))
	}
}

func CleanupFailure(ctx context.Context) {
	if i := from(ctx); i != nil {
		i.cleanup.Add(ctx, 1)
		trace.SpanFromContext(ctx).SetStatus(codes.Error, "")
	}
}

func Execution(ctx context.Context, code int, known, failed bool) {
	i := from(ctx)
	if i == nil {
		return
	}
	outcome := "success"
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		outcome = "timeout"
	case ctx.Err() != nil:
		outcome = "canceled"
	case failed || code < 0:
		outcome = "error"
	case !known:
		outcome = "unknown"
	case code != 0:
		outcome = "nonzero"
	}
	attr := attribute.String("outcome", outcome)
	i.executions.Add(ctx, 1, metric.WithAttributes(attr))
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(attr)
	if outcome != "success" && outcome != "unknown" {
		span.SetStatus(codes.Error, "")
	}
}
