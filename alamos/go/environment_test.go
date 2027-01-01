// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package alamos_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/x/testutil"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

var _ = Describe("Environment", func() {
	var recorder *tracetest.SpanRecorder
	newInstrumentation := func(filter alamos.EnvironmentFilter) alamos.Instrumentation {
		GinkgoHelper()
		recorder = tracetest.NewSpanRecorder()
		tracer := MustSucceed(alamos.NewTracer(alamos.TracingConfig{
			OtelProvider: sdktrace.NewTracerProvider(
				sdktrace.WithSpanProcessor(recorder),
			),
			OtelPropagator: propagation.TraceContext{},
			Filter:         filter,
		}))
		return alamos.New("ins", alamos.WithTracer(tracer))
	}

	DescribeTable("Default filter", func(
		ctx SpecContext,
		env alamos.Environment,
		recorded int,
	) {
		ins := newInstrumentation(nil)
		_, sp := ins.T.Trace(ctx, "span", env)
		sp.End()
		Expect(recorder.Ended()).To(HaveLen(recorded))
	},
		Entry("Should drop a span with no environment", alamos.Environment(0), 0),
		Entry("Should record a benchmark span", alamos.EnvironmentBench, 1),
		Entry("Should record a debug span", alamos.EnvironmentDebug, 1),
		Entry("Should record a production span", alamos.EnvironmentProd, 1),
	)

	It("Should record only the spans that a custom filter accepts", func(
		ctx SpecContext,
	) {
		ins := newInstrumentation(func(env alamos.Environment, key string) bool {
			return env == alamos.EnvironmentProd && key != "noisy"
		})
		for _, key := range []string{"noisy", "quiet"} {
			_, sp := ins.T.Prod(ctx, key)
			sp.End()
			_, sp = ins.T.Bench(ctx, key)
			sp.End()
		}
		Expect(recorder.Ended()).To(HaveExactElements(
			HaveField("Name()", "ins.quiet"),
		))
	})
})
