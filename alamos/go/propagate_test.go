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
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

var _ = Describe("Propagate", func() {
	It("Should carry the current span to another process", func(ctx SpecContext) {
		spanCtx, sp := devIns.T.Prod(ctx, "request")
		defer sp.End()
		carrier := propagation.MapCarrier{}
		devIns.T.Propagate(spanCtx, carrier)

		sent := trace.SpanContextFromContext(spanCtx)
		received := trace.SpanContextFromContext(devIns.T.Depropagate(ctx, carrier))
		Expect(sent.IsValid()).To(BeTrue())
		Expect(received.Equal(sent.WithRemote(true))).To(BeTrue())
	})

	It("Should carry no span when the context has none", func(ctx SpecContext) {
		carrier := propagation.MapCarrier{}
		devIns.T.Propagate(ctx, carrier)
		received := trace.SpanContextFromContext(devIns.T.Depropagate(ctx, carrier))
		Expect(received.IsValid()).To(BeFalse())
	})

	It("Should do nothing on a nil tracer", func(ctx SpecContext) {
		spanCtx, sp := devIns.T.Prod(ctx, "request")
		defer sp.End()
		var tracer *alamos.Tracer
		carrier := propagation.MapCarrier{}
		tracer.Propagate(spanCtx, carrier)
		Expect(carrier).To(BeEmpty())

		devIns.T.Propagate(spanCtx, carrier)
		Expect(tracer.Depropagate(ctx, carrier)).To(BeIdenticalTo(ctx))
	})
})
