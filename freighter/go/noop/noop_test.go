// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package noop_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/noop"
)

// server is the part of a freighter server that the noop servers share.
type server interface {
	Use(middleware ...freighter.Middleware)
	Report() alamos.Report
}

var passThrough = freighter.MiddlewareFunc(func(
	ctx freighter.Context,
	next freighter.Next,
) (freighter.Context, error) {
	return next(ctx)
})

var _ = Describe("Noop", func() {
	servers := []TableEntry{
		Entry("UnaryServer", noop.UnaryServer[string, string]{}),
		Entry("StreamServer", noop.StreamServer[string, string]{}),
	}

	DescribeTable("should accept middleware without panicking", func(s server) {
		Expect(func() { s.Use(passThrough) }).ToNot(Panic())
	}, servers)

	DescribeTable(
		"should accept multiple middleware without panicking",
		func(s server) {
			Expect(
				func() { s.Use(passThrough, passThrough, passThrough) },
			).ToNot(Panic())
		},
		servers,
	)

	DescribeTable(
		"should return a report with empty protocol and encodings",
		func(s server) {
			report := s.Report()
			Expect(report).To(HaveKeyWithValue("protocol", ""))
			Expect(report).To(HaveKeyWithValue("encodings", BeNil()))
		},
		servers,
	)

	Describe("UnaryServer", func() {
		It("should accept a handler without panicking", func() {
			Expect(func() {
				noop.UnaryServer[string, string]{}.BindHandler(
					func(_ context.Context, req string) (string, error) { return req, nil },
				)
			}).ToNot(Panic())
		})
	})

	Describe("StreamServer", func() {
		It("should accept a handler without panicking", func() {
			Expect(func() {
				noop.StreamServer[string, string]{}.BindHandler(func(
					context.Context,
					freighter.ServerStream[string, string],
				) error {
					return nil
				})
			}).ToNot(Panic())
		})
	})
})
