// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package purge_test

import (
	"bytes"
	"io"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/cmd/purge"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Purge", func() {
	var dir string
	BeforeEach(func(ctx SpecContext) {
		dir = MustSucceed(os.MkdirTemp("", "synnax-purge"))
		DeferCleanup(func() { Expect(os.RemoveAll(dir)).To(Succeed()) })
		l := MustSucceed(storage.OpenLayer(
			ctx,
			storage.LayerConfig{Dirname: dir, Version: "0.0.0"},
		))
		Expect(l.TS.CreateChannel(ctx, cesium.Channel{
			Key:      12,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		Expect(l.TS.Write(ctx, telem.SecondTS, telem.UnaryFrame(
			cesium.ChannelKey(12),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		))).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
	})

	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		cmd := purge.NewCmd()
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(append(args, "--data", dir))
		err := cmd.Execute()
		return out.String(), err
	}

	It("Should list the data that no channel names, then remove it", func() {
		Expect(MustSucceed(run())).To(SatisfyAll(
			ContainSubstring("CHANNEL  BYTES"),
			MatchRegexp(`(?m)^12 +\d+$`),
			ContainSubstring("run synnax purge <channel>"),
		))
		Expect(MustSucceed(run("12"))).To(Equal("Removed the data of channel 12.\n"))
		Expect(MustSucceed(run())).
			To(Equal("No channel holds data without a channel record.\n"))
	})

	It("Should refuse a key with no data and remove nothing", func() {
		Expect(run("12", "13")).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("channel 13 holds no data")),
		))
		Expect(MustSucceed(run())).To(MatchRegexp(`(?m)^12 +\d+$`))
	})

	It("Should refuse an argument that is not a channel key", func() {
		Expect(run("pump")).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`"pump" is not a channel key`)),
		))
	})
})
