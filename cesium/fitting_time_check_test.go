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
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Examples for the page on the time that fits. They print what is stored.
var _ = Describe("Check: a command at a time that fits", func() {
	const (
		ms  = telem.MillisecondTS
		s   = telem.SecondTS
		day = 86400 * s
	)
	var (
		db          *cesium.DB
		clock, data cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		clock, data = GenerateChannelKey(), GenerateChannelKey()
		db = openDBOnFS(ctx, fs.NewMem(), cesium.WithClockKeys((&clockLease{}).take))
		db.SetRecordedClocks([]cesium.ChannelKey{clock})
		stop := StartRun(db.Run)
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
	})
	open := func(
		ctx context.Context,
		start telem.TimeStamp,
		waits bool,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock, data},
			Types: map[cesium.ChannelKey]telem.DataType{
				clock: telem.TimestampT, data: telem.Int64T,
			},
			Clock:      clock,
			Start:      start,
			Inheriting: waits,
		}))
	}
	// put sends value at stamp, and prints the error of a refusal.
	put := func(
		ctx context.Context,
		who string,
		w *cesium.Writer,
		stamp telem.TimeStamp,
		value int64,
	) {
		_, _, err := w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{clock, data},
			[]telem.Series{telem.NewSeriesV(stamp), telem.NewSeriesV(value)},
		), nil)
		if err == nil {
			_, _, err = w.Commit(ctx, nil)
		}
		if err != nil {
			fmt.Printf("__%s at %d ns refused: %.150s\n", who, stamp, err)
		}
	}
	show := func(ctx context.Context, name string) {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock, data))
		var (
			at     []telem.TimeStamp
			values []int64
		)
		for _, series := range fr.Get(clock).Series {
			at = append(at, series.Unmarshal[telem.TimeStamp]()...)
		}
		for _, series := range fr.Get(data).Series {
			values = append(values, series.Unmarshal[int64]()...)
		}
		fmt.Printf("__%s stored:", name)
		for i := range at {
			fmt.Printf(" %d@%d", values[i], int64(at[i]))
		}
		fmt.Println()
	}

	It(
		"Twice: a moved frame whose reply was lost is sent again",
		func(ctx SpecContext) {
			person := open(ctx, 10*s, true)
			put(ctx, "person", person, 10*s, 1)
			arc := open(ctx, 9999*ms, true)
			Expect(person.Close(ctx)).To(Succeed())
			put(ctx, "arc", arc, 9999*ms, 0)
			Expect(arc.Close(ctx)).To(Succeed())
			show(ctx, "twice-before")
			again, err := db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{clock, data},
				Types: map[cesium.ChannelKey]telem.DataType{
					clock: telem.TimestampT, data: telem.Int64T,
				},
				Clock: clock,
				Start: 9999 * ms,
			})
			if err != nil {
				fmt.Printf("__twice open refused: %.150s\n", err)
				return
			}
			put(ctx, "again", again, 9999*ms, 0)
			Expect(again.Close(ctx)).To(Succeed())
			show(ctx, "twice-after")
		},
	)

	It("Tomorrow: a writer stores one sample of tomorrow, then closes", func(
		ctx SpecContext,
	) {
		arc := open(ctx, 0, true)
		put(ctx, "arc", arc, 9*s, 0)
		script := open(ctx, 0, true)
		Expect(arc.Close(ctx)).To(Succeed())
		arc = open(ctx, 0, true)
		put(ctx, "script", script, day, 7)
		Expect(script.Close(ctx)).To(Succeed())
		for i := range telem.TimeStamp(3) {
			put(ctx, "arc", arc, 10*s+i*600*s, 0)
		}
		show(ctx, "tomorrow-arc")
		person := open(ctx, 0, true)
		Expect(arc.Close(ctx)).To(Succeed())
		put(ctx, "person", person, 1900*s, 1)
		show(ctx, "tomorrow-person")
		Expect(person.Close(ctx)).To(Succeed())
	})

	// late stores 8 s from the Arc, then a click at 10 s, then the Arc's later stamps.
	late := func(ctx context.Context, name string, stamps ...telem.TimeStamp) {
		GinkgoHelper()
		arc := open(ctx, 0, true)
		put(ctx, "arc", arc, 4*s, 0)
		person := open(ctx, 10*s, true)
		Expect(arc.Close(ctx)).To(Succeed())
		put(ctx, "person", person, 10*s, 1)
		arc = open(ctx, 4*s+1, true)
		Expect(person.Close(ctx)).To(Succeed())
		for _, stamp := range stamps {
			put(ctx, name, arc, stamp, 0)
		}
		show(ctx, name)
		if err := arc.Close(ctx); err != nil {
			fmt.Printf("__%s close: %.150s\n", name, err)
		}
	}

	It("Slow: the Arc's clock is 2 s behind", func(ctx SpecContext) {
		late(ctx, "slow", 8100*ms, 9*s, 9900*ms, 10100*ms)
	})

	It("Old: four commands that a link held for seconds", func(ctx SpecContext) {
		late(ctx, "old", 5*s, 6*s, 7*s, 8700*ms, 11300*ms)
	})
})
