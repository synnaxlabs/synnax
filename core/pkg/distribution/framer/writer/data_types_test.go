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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Data types", func() {
	var (
		db       *testDB
		idx, ch  channel.Key
		openWith = func(ctx SpecContext, cfg writer.Config) (*writer.Writer, error) {
			cfg.ControlSubject = testSubject
			cfg.Start = 10 * telem.SecondTS
			cfg.EnableAutoCommit = new(false)
			cfg.Sync = new(true)
			return db.svc.Open(context.WithoutCancel(ctx), cfg)
		}
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenLogDBOnFS(ctx, fs.NewMem())
		idx, ch = channel.Key(GenerateChannelKey()), channel.Key(GenerateChannelKey())
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      uint32(idx),
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      uint32(ch),
			Index:    uint32(idx),
			DataType: telem.Float64T,
		})).To(Succeed())
	})

	DescribeTable("Should fail an open whose data types do not fit its channels", func(
		ctx SpecContext,
		cfg func() writer.Config,
		msg string,
	) {
		Expect(openWith(ctx, cfg())).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("data_types: ")),
			MatchError(ContainSubstring(msg)),
		))
	},
		Entry("a type for a channel the writer does not open", func() writer.Config {
			return writer.Config{
				Keys:      channel.Keys{idx},
				DataTypes: map[channel.Key]telem.DataType{ch: telem.Float32T},
			}
		}, "has a data type, but the writer does not open it"),
		Entry("an empty type", func() writer.Config {
			return writer.Config{
				Keys:      channel.Keys{idx, ch},
				DataTypes: map[channel.Key]telem.DataType{ch: ""},
			}
		}, "has an empty data type"),
		Entry("another type for an index", func() writer.Config {
			return writer.Config{
				Keys:      channel.Keys{idx, ch},
				DataTypes: map[channel.Key]telem.DataType{idx: telem.Int64T},
			}
		}, "is an index of type timestamp, so the writer cannot write it as int64"),
	)

	It("Should open with the type of an index named", func(ctx SpecContext) {
		w := MustSucceed(openWith(ctx, writer.Config{
			Keys:      channel.Keys{idx, ch},
			DataTypes: map[channel.Key]telem.DataType{idx: telem.TimestampT},
		}))
		Expect(w.Close()).To(Succeed())
	})
})
