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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// Each spec pins the text of a refusal in core/v0.62.0. A persist only writer held 1ns
// at its start (cesium/internal/unary/writer.go controlTimeRange), and a refusal named
// the overlap of a range with the region that held it (cesium/internal/control).
var _ = Describe("Check: refusals name their time range as core/v0.62.0", func() {
	var (
		svc *writer.Service
		idx = channel.NewKey(1, 1)
	)
	BeforeEach(func(ctx SpecContext) {
		db := MustOpenContext(cesium.Open(ctx, "db", cesium.WithFS(xfs.NewMem())))
		StartRun(db.Run)
		svc = MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db,
			Writes:       confluence.NewStream[relay.Response](100),
			RelayStopped: make(chan struct{}),
			Clock:        xtime.Real,
		}))
		tdb := &testDB{DB: db}
		Expect(tdb.CreateChannel(ctx, indexChannel(idx))).To(Succeed())
		svc.SetChannelResolver(tdb)
	})
	config := func(name string, start telem.TimeStamp, mode writer.Mode) writer.Config {
		return writer.Config{
			ControlSubject:   control.Subject{Key: name, Name: name},
			Keys:             channel.Keys{idx},
			Start:            start,
			Mode:             mode,
			Authorities:      []control.Authority{5},
			EnableAutoCommit: new(false),
			Sync:             new(true),
		}
	}
	open := func(ctx SpecContext, cfg writer.Config) *writer.Writer {
		GinkgoHelper()
		w := MustSucceed(svc.Open(context.WithoutCancel(ctx), cfg))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		return w
	}

	It("Should refuse a persist only open in the time range of a live writer, "+
		"naming 1ns at the start of the open and the writer", func(ctx SpecContext) {
		open(ctx, config("l", 10*telem.SecondTS, writer.ModePersistStream))
		cfg := config("p", 15*telem.SecondTS, writer.ModePersistOnly)
		Expect(svc.Open(context.WithoutCancel(ctx), cfg)).Error().To(SatisfyAll(
			MatchError(control.ErrUnauthorized),
			MatchError(ContainSubstring(fmt.Sprintf(
				"channel <%d>: cannot access time range %v because writer [l]<l> "+
					"holds it",
				uint32(idx),
				cfg.Start.SpanRange(telem.Nanosecond),
			))),
		))
	})

	It("Should refuse a persist only commit that reaches the time range of a live "+
		"writer, naming the part it reached", func(ctx SpecContext) {
		p := MustSucceed(svc.Open(
			context.WithoutCancel(ctx),
			config("p", 10*telem.SecondTS, writer.ModePersistOnly),
		))
		DeferCleanup(func() {
			Expect(p.Close()).To(MatchError(validate.ErrValidation))
		})
		open(ctx, config("l", 20*telem.SecondTS, writer.ModePersistStream))
		Expect(p.Write(frame.NewUnary(idx, telem.NewSeriesSecondsTSV(10, 21)))).
			To(BeTrue())
		reached := telem.TimeRange{
			Start: 20 * telem.SecondTS,
			End:   21*telem.SecondTS + 1,
		}
		Expect(p.Commit()).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(fmt.Sprintf(
				"cannot write to time range %v because writer [l]<l> holds it",
				reached,
			))),
		))
	})
})
