// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Break: the next writer of a channel after a close", func() {
	var (
		db   *testDB
		data cesium.ChannelKey
		keys []cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenLogDBOnFS(ctx, xfs.NewMem())
		data = db.createStored(ctx, telem.Int64T)
		keys = []cesium.ChannelKey{data}
	})
	open := func(
		ctx SpecContext,
		name string,
		start int64,
		auth control.Authority,
		mode writer.Mode,
	) *storageWriter {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, storageConfig{
			ControlSubject: control.Subject{Key: name, Name: name},
			Channels:       keys,
			Start:          telem.TimeStamp(start) * telem.SecondTS,
			Authorities:    []control.Authority{auth},
			Mode:           mode,
		}))
	}
	It("Should let a persisted writer take a channel and store only its samples "+
		"after a stream-only writer wrote stamps that do not rise", func(
		ctx SpecContext,
	) {
		streamOnly := open(
			ctx, "stream", 10, control.AuthorityAbsolute, writer.ModeStreamOnly,
		)
		persisted := open(
			ctx, "persist", 10, control.AuthorityAbsolute-1, writer.ModePersistStream,
		)
		DeferCleanup(func() { Expect(persisted.Close()).To(Succeed()) })
		streamed := MustSucceed(streamOnly.Write(ctx, streamOnly.frame(keys, 30, 5)))
		Expect(
			streamed.Get(streamOnly.clock(data)).Series[0].Unmarshal[telem.TimeStamp](),
		).
			To(Equal([]telem.TimeStamp{30 * telem.SecondTS, 5 * telem.SecondTS}))
		MustSucceed(streamOnly.Write(ctx, streamOnly.frame(keys, 4)))
		MustSucceed(streamOnly.Commit(ctx))
		Expect(streamOnly.Close()).To(Succeed())
		MustSucceed(persisted.Write(ctx, persisted.frame(keys, 10, 11, 12)))
		MustSucceed(persisted.Commit(ctx))
		Expect(db.stamps(ctx, data)).To(Equal([]telem.TimeStamp{
			10 * telem.SecondTS, 11 * telem.SecondTS, 12 * telem.SecondTS,
		}))
	})

	It("Should let the next leader of a channel store its samples once the holder "+
		"whose commit failed over stored data closes", func(ctx SpecContext) {
		Expect(db.writeSeconds(ctx, keys, 19, 20, 21)).To(Succeed())
		first := open(
			ctx,
			"first",
			10,
			control.AuthorityAbsolute,
			writer.ModePersistStream,
		)
		failing := open(
			ctx, "failing", 20, control.AuthorityAbsolute-1, writer.ModePersistStream,
		)
		third := open(
			ctx, "third", 22, control.AuthorityAbsolute-2, writer.ModePersistStream,
		)
		DeferCleanup(func() { Expect(third.Close()).To(Succeed()) })
		Expect(first.Close()).To(Succeed())
		overlap := SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("its stored data from")),
		)
		MustSucceed(failing.Write(ctx, failing.frame(keys, 20)))
		Expect(failing.Commit(ctx)).Error().To(overlap)
		Expect(failing.Close()).To(overlap)
		MustSucceed(third.Write(ctx, third.frame(keys, 22, 23)))
		MustSucceed(third.Commit(ctx))
		Expect(db.stamps(ctx, data)).To(Equal([]telem.TimeStamp{
			19 * telem.SecondTS, 20 * telem.SecondTS, 21 * telem.SecondTS,
			22 * telem.SecondTS, 23 * telem.SecondTS,
		}))
	})
})
