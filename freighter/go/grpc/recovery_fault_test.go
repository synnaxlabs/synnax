// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package grpc_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var _ = Describe("Recovery interceptor fault guard", func() {
	var exits *ExitRecorder
	BeforeEach(func() { exits = &ExitRecorder{} })

	unary := func(os string, value any) error {
		GinkgoHelper()
		interceptor := fgrpc.RecoveryUnaryServerInterceptor(
			alamos.Instrumentation{},
			exits.Guard(os),
		)
		info := &grpc.UnaryServerInfo{FullMethod: "/test.Service/Method"}
		resp, err := interceptor(context.Background(), nil, info,
			func(context.Context, any) (any, error) { panic(value) },
		)
		Expect(resp).To(BeNil())
		return err
	}

	stream := func(os string, value any) error {
		GinkgoHelper()
		interceptor := fgrpc.RecoveryStreamServerInterceptor(
			alamos.Instrumentation{},
			exits.Guard(os),
		)
		info := &grpc.StreamServerInfo{FullMethod: "/test.Service/Stream"}
		return interceptor(nil, nil, info,
			func(any, grpc.ServerStream) error { panic(value) },
		)
	}

	DescribeTable("Should exit on a hardware fault on Windows",
		func(call func(string, any) error) {
			Expect(
				status.Code(call("windows", HardwareFault)),
			).To(Equal(codes.Internal))
			Expect(exits.Codes()).To(Equal([]int{2}))
		},
		Entry("in a unary handler", unary),
		Entry("in a stream handler", stream),
	)

	DescribeTable("Should still recover a hardware fault on other OSes",
		func(call func(string, any) error) {
			Expect(status.Code(call("linux", HardwareFault))).To(Equal(codes.Internal))
			Expect(exits.Codes()).To(BeEmpty())
		},
		Entry("in a unary handler", unary),
		Entry("in a stream handler", stream),
	)

	DescribeTable("Should still recover a software panic",
		func(os string, call func(string, any) error) {
			Expect(status.Code(call(os, "boom"))).To(Equal(codes.Internal))
			Expect(exits.Codes()).To(BeEmpty())
		},
		Entry("in a unary handler on Windows", "windows", unary),
		Entry("in a stream handler on Windows", "windows", stream),
		Entry("in a unary handler on Linux", "linux", unary),
	)
})
