// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("NewErrorCodec", func() {
	DescribeTable("Should give a caller over a link the error of the other Core",
		func(err error) {
			codec := link.NewErrorCodec()
			sent := codec.Encode(errors.Wrap(err, "p_01"), false)
			Expect(codec.Decode(sent)).To(MatchError(err))
		},
		Entry("an ended stream", freighter.ErrStreamClosed),
		Entry("a missing record", query.ErrNotFound),
		Entry("a time that another writer holds", control.ErrHeld),
		Entry("a full disk", storage.ErrDiskFull),
		Entry("a request that is not valid", validate.ErrValidation),
		Entry("an ended login", auth.ErrInvalidToken),
		Entry("a missing right", auth.ErrAccessDenied),
		Entry("a full license", license.ErrTooMany),
	)

	// The validation provider would decode these as plain validation errors, so they
	// show that it comes after the others.
	DescribeTable("Should keep what a refused write is beside a validation error",
		func(err, kind error) {
			codec := link.NewErrorCodec()
			Expect(codec.Decode(codec.Encode(err, false))).To(SatisfyAll(
				MatchError(kind), MatchError(validate.ErrValidation),
			))
		},
		Entry(
			"samples that are stored already",
			errors.Wrap(cesium.ErrWriteConflict, "p_01"),
			cesium.ErrWriteConflict,
		),
		Entry(
			"a time that another writer holds",
			errors.Mark(errors.Wrap(validate.ErrValidation, "p_01"), control.ErrHeld),
			control.ErrHeld,
		),
	)
})
