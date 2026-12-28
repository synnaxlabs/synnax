// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ErrorProvider", func() {
	codec := errors.NewCodec(cesium.ErrorProvider(), validate.ErrorProvider())
	It("Should encode a write that overlaps stored data as an overlap, and "+
		"decode it back", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		const index cesium.ChannelKey = 1
		cfg := cesium.WriterConfig{
			Channels: []cesium.ChannelKey{index},
			Clock:    index,
			Start:    10 * telem.SecondTS,
			Types:    map[cesium.ChannelKey]telem.DataType{index: telem.TimestampT},
		}
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{index},
			[]telem.Series{telem.NewSeriesSecondsTSV(10, 11)},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		_, err := db.OpenWriter(ctx, cfg)
		Expect(err).To(SatisfyAll(
			MatchError(cesium.ErrWriteConflict),
			MatchError(validate.ErrValidation),
		))
		pld := codec.Encode(err, false)
		Expect(pld.Type).To(Equal("sy.validation.overlap"))
		Expect(pld.Data).To(ContainSubstring("overlaps with existing data"))
		decoded := codec.Decode(pld)
		Expect(decoded).To(SatisfyAll(
			MatchError(cesium.ErrWriteConflict),
			MatchError(validate.ErrValidation),
			MatchError(pld.Data),
		))
		Expect(codec.Encode(decoded, false)).To(Equal(pld))
	})
	It("Should leave other validation errors to the validation provider", func() {
		pld := codec.Encode(validate.Errorf("bad"), false)
		Expect(pld).To(Equal(errors.Payload{Type: "sy.validation", Data: "bad"}))
		decoded := codec.Decode(pld)
		Expect(decoded).ToNot(MatchError(cesium.ErrWriteConflict))
		Expect(codec.Encode(decoded, false)).To(Equal(pld))
	})
})
