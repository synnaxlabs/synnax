// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/errors"
	xjson "github.com/synnaxlabs/x/json"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("RequireFields", func() {
	It("Should accept a body carrying every named field", func() {
		body := xjson.Object{"nodes": []any{}, "props": map[string]any{}}
		Expect(imex.RequireFields(body, "a schematic", "nodes", "props")).To(Succeed())
	})

	It("Should accept fields present but empty", func() {
		body := xjson.Object{"channels": []any{}}
		Expect(imex.RequireFields(body, "a log", "channels")).To(Succeed())
	})

	It("Should accept a field explicitly set to null", func() {
		body := xjson.Object{"channels": nil}
		Expect(imex.RequireFields(body, "a log", "channels")).To(Succeed())
	})

	It("Should reject a body missing a named field", func() {
		body := xjson.Object{"nodes": []any{}, "configs": map[string]any{}}
		Expect(imex.RequireFields(body, "a schematic", "nodes", "props")).To(SatisfyAll(
			MatchError(ContainSubstring("validation error")),
			MatchError(ContainSubstring(`file is not a schematic: no "props" field`)),
		))
	})

	It("Should reject an empty body", func() {
		Expect(imex.RequireFields(xjson.Object{}, "a table", "layout")).
			To(MatchError(ContainSubstring(`file is not a table: no "layout" field`)))
	})

	It("Should scope the error to the first missing field", func() {
		err := imex.RequireFields(xjson.Object{}, "a table", "layout", "cells")
		pathed := MustBeOk(errors.AsType[validate.PathError](err))
		Expect(pathed.Path).To(Equal([]string{"layout"}))
	})

	It("Should accept any body when no fields are named", func() {
		Expect(imex.RequireFields(xjson.Object{}, "a table")).To(Succeed())
	})

	DescribeTable("Should resolve a dotted path through nested objects",
		func(body xjson.Object, ok bool) {
			err := imex.RequireFields(body, "a symbol", "data.svg")
			if ok {
				Expect(err).To(Succeed())
				return
			}
			Expect(err).To(MatchError(
				ContainSubstring(`file is not a symbol: no "data.svg" field`),
			))
		},
		Entry(
			"nested field present",
			xjson.Object{"data": map[string]any{"svg": "<svg/>"}},
			true,
		),
		Entry(
			"nested field missing",
			xjson.Object{"data": map[string]any{"states": []any{}}},
			false,
		),
		Entry("parent missing", xjson.Object{"svg": "<svg/>"}, false),
		Entry("parent is not an object", xjson.Object{"data": "<svg/>"}, false),
		Entry("parent is null", xjson.Object{"data": nil}, false),
	)
})

var _ = Describe("PeekVersion", func() {
	It("Should report version 0 for a nil blob", func() {
		Expect(imex.PeekVersion(nil, "test data")).To(Equal(imex.Version(0)))
	})

	It("Should report version 0 for a blob without a version field", func() {
		blob := xjson.Object{"name": "n"}
		Expect(imex.PeekVersion(blob, "test data")).To(Equal(imex.Version(0)))
	})

	DescribeTable("Should peek the stamped version",
		func(v any, expected imex.Version) {
			blob := xjson.Object{"version": v}
			Expect(imex.PeekVersion(blob, "test data")).To(Equal(expected))
		},
		Entry("numeric", 3, imex.Version(3)),
		Entry("legacy semver string", "2.0.0", imex.Version(2)),
	)

	It("Should error on a malformed version, naming the resource", func() {
		blob := xjson.Object{"version": "not-semver"}
		Expect(imex.PeekVersion(blob, "test data")).Error().To(SatisfyAll(
			MatchError(ContainSubstring("peek test data version")),
			MatchError(ContainSubstring("invalid version")),
		))
	})
})

var _ = Describe("DecodeBlob", func() {
	type payload struct {
		Name string `json:"name"`
	}

	It("Should decode a nil blob as a zero value", func() {
		Expect(imex.DecodeBlob[payload](nil, "test data", 0)).To(Equal(payload{}))
	})

	It("Should decode the blob as the target type", func() {
		blob := xjson.Object{"name": "n"}
		Expect(imex.DecodeBlob[payload](blob, "test data", 1)).
			To(Equal(payload{Name: "n"}))
	})

	It("Should error on a shape mismatch, naming the version and resource", func() {
		blob := xjson.Object{"name": 42}
		Expect(imex.DecodeBlob[payload](blob, "test data", 2)).Error().
			To(MatchError(ContainSubstring("decode v2 test data")))
	})
})
