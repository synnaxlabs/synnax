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
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Mixed writer hold", func() {
	It("Should release the hold and the gate of a leased virtual channel when the "+
		"stored channels of the open are refused", func(spec SpecContext) {
		ctx := context.WithoutCancel(spec)
		db := mustOpenDBOnFS(ctx, fs.NewMem())
		stored, virtual := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesiumtestutil.Channel{
				Key:      stored,
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			virtualChannel(virtual),
		)).To(Succeed())
		open := func(
			name string,
			authority control.Authority,
			keys ...cesium.ChannelKey,
		) (*writer.Writer, error) {
			return db.svc.Open(ctx, writer.Config{
				ControlSubject:    control.Subject{Key: name, Name: name},
				Keys:              channel.KeysFromUint32(keys),
				Start:             10 * telem.SecondTS,
				Authorities:       []control.Authority{authority},
				ErrOnUnauthorized: new(true),
				Sync:              new(true),
			})
		}
		holder := MustSucceed(open("holder", 200, stored))
		Expect(open("mixed", 100, stored, virtual)).Error().
			To(MatchError(control.ErrUnauthorized))
		release := MustSucceed(db.svc.ClaimDelete(channel.Keys{channel.Key(virtual)}))
		release()
		low := MustSucceed(open("low", 50, virtual))
		Expect(low.Write(frame.NewUnary(
			channel.Key(virtual),
			telem.NewSeriesV[int64](1),
		))).To(BeTrue())
		Expect(low.Close()).To(Succeed())
		Expect(holder.Close()).To(Succeed())
	})
})
