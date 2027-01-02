// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil provides Alamos instrumentation helpers for tests.
package testutil

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/testutil"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

type InstrumentationConfig struct {
	// Trace enables tracing for this instrumentation.
	//
	// [OPTIONAL] - Defaults to false.
	Trace *bool
	// Log enables logging for this instrumentation.
	//
	// [OPTIONAL] - Defaults to false.
	Log *bool
	// Report gives this instrumentation a Reporter, which holds no reports.
	//
	// [OPTIONAL] - Defaults to false.
	Report *bool
}

var _ config.Config[InstrumentationConfig] = InstrumentationConfig{}

func (c InstrumentationConfig) Validate() error { return nil }

func (c InstrumentationConfig) Override(
	other InstrumentationConfig,
) InstrumentationConfig {
	c.Report = override.Nil(c.Report, other.Report)
	c.Log = override.Nil(c.Log, other.Log)
	c.Trace = override.Nil(c.Trace, other.Trace)
	return c
}

func serviceName() string { return lo.Must(os.Hostname()) }

// devDSN names the project of the dev Uptrace collector, which takes OTLP over HTTP at
// devEndpoint.
const (
	devDSN      = "http://synnax_dev@localhost:14317/2"
	devEndpoint = "localhost:14318"
)

// newTracer returns a Tracer that exports to the dev collector.
func newTracer(serviceName string) *alamos.Tracer {
	ginkgo.GinkgoHelper()
	ctx := ginkgo.GinkgoT().Context()
	commit := testutil.MustSucceed(
		exec.CommandContext(ctx, "git", "rev-parse", "HEAD").Output(),
	)
	exporter := testutil.MustSucceed(otlptracehttp.New(
		ctx,
		otlptracehttp.WithEndpoint(devEndpoint),
		otlptracehttp.WithInsecure(),
		otlptracehttp.WithHeaders(map[string]string{"uptrace-dsn": devDSN}),
		otlptracehttp.WithCompression(otlptracehttp.GzipCompression),
	))
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(resource.NewSchemaless(
			attribute.String("service.name", serviceName),
			attribute.String("service.version", strings.TrimSpace(string(commit))),
		)),
	)
	// The dev collector does not run during tests, so the final flush fails.
	ginkgo.DeferCleanup(func(ctx context.Context) {
		if err := provider.Shutdown(ctx); err != nil {
			ginkgo.GinkgoWriter.Printf("failed to flush telemetry: %v\n", err)
		}
	})
	return testutil.MustSucceed(alamos.NewTracer(alamos.TracingConfig{
		OtelProvider: provider,
		OtelPropagator: propagation.NewCompositeTextMapPropagator(
			propagation.TraceContext{},
			propagation.Baggage{},
		),
	}))
}

func newLogger() *alamos.Logger {
	ginkgo.GinkgoHelper()
	return testutil.MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
		ZapConfig: zap.NewDevelopmentConfig(),
	}))
}

func newReports() *alamos.Reporter {
	ginkgo.GinkgoHelper()
	return testutil.MustSucceed(alamos.NewReporter(alamos.ReporterConfig{
		Filter: func(alamos.Environment, string) bool { return true },
	}))
}

// Instrumentation builds Instrumentation from the given config. When tracing is enabled
// it registers a Ginkgo DeferCleanup that shuts the tracer down when the enclosing node
// finishes, so its goroutines do not leak. It must therefore be called from within a
// Ginkgo node (a spec, BeforeEach, BeforeAll, BeforeSuite, etc.).
func Instrumentation(key string, cfgs ...InstrumentationConfig) alamos.Instrumentation {
	ginkgo.GinkgoHelper()
	cfg, err := config.New(InstrumentationConfig{
		Trace:  new(false),
		Log:    new(false),
		Report: new(false),
	}, cfgs...)
	if err != nil {
		zap.S().Fatal(err)
	}
	var options []alamos.Option
	if *cfg.Trace {
		options = append(options, alamos.WithTracer(newTracer(serviceName())))
	}
	if *cfg.Log {
		options = append(options, alamos.WithLogger(newLogger()))
	}
	if *cfg.Report {
		options = append(options, alamos.WithReporter(newReports()))
	}
	return alamos.New(key, options...)
}

// ObservedInstrumentation returns an Instrumentation backed by a zap observer that
// captures all log entries at or above the given level. Use the returned
// *observer.ObservedLogs to assert on log output in tests.
func ObservedInstrumentation(
	level zapcore.Level,
) (alamos.Instrumentation, *observer.ObservedLogs) {
	ginkgo.GinkgoHelper()
	core, logs := observer.New(level)
	l := testutil.MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
		ZapLogger: zap.New(core),
	}))
	return alamos.New("test", alamos.WithLogger(l)), logs
}

// JSONInstrumentation returns an Instrumentation that writes each log entry to w as one
// line of JSON, as the log file of a Core has it.
func JSONInstrumentation(w io.Writer) alamos.Instrumentation {
	ginkgo.GinkgoHelper()
	l := testutil.MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
		ZapLogger: zap.New(zapcore.NewCore(
			zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()),
			zapcore.AddSync(w),
			zapcore.DebugLevel,
		)),
	}))
	return alamos.New("test", alamos.WithLogger(l))
}

// PanicLogger returns an Instrumentation instance that only contains a logger that only
// logs above PanicLevel and panics on DPanic.
func PanicLogger() alamos.Instrumentation {
	ginkgo.GinkgoHelper()
	cfg := zap.NewDevelopmentConfig()
	cfg.Level.SetLevel(zap.PanicLevel)
	l := testutil.MustSucceed(alamos.NewLogger(alamos.LoggerConfig{ZapConfig: cfg}))
	return alamos.New(
		"synnax-testing-"+uuid.New().String(),
		alamos.WithLogger(l),
	)
}
