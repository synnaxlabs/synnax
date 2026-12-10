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
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/x/errors"
)

var errTranslate = errors.New("translate")

var _ = Describe("ForwardFunc", func() {
	It("Should forward a payload through the function", func(ctx SpecContext) {
		f := grpc.ForwardFunc[int, string](func(in int) (string, error) {
			return strconv.Itoa(in), nil
		})
		Expect(f.Forward(ctx, 12)).To(Equal("12"))
	})
	It("Should return the error of the function", func(ctx SpecContext) {
		f := grpc.ForwardFunc[int, string](func(int) (string, error) {
			return "", errTranslate
		})
		Expect(f.Forward(ctx, 12)).Error().To(MatchError(errTranslate))
	})
})

var _ = Describe("BackwardFunc", func() {
	It("Should translate a payload back through the function", func(ctx SpecContext) {
		f := grpc.BackwardFunc[int, string](strconv.Atoi)
		Expect(f.Backward(ctx, "12")).To(Equal(12))
	})
	It("Should return the error of the function", func(ctx SpecContext) {
		f := grpc.BackwardFunc[int, string](func(string) (int, error) {
			return 0, errTranslate
		})
		Expect(f.Backward(ctx, "12")).Error().To(MatchError(errTranslate))
	})
})
