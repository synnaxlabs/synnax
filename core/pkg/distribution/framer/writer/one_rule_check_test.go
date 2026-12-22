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
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
)

// Examples for the page on one rule for the commands of an Arc. They print what the
// Core answers.
var _ = Describe("Check: one rule", func() {
	const (
		ms = telem.Millisecond
		s  = telem.Second
	)
	var (
		db        *testDB
		idx, data cesium.ChannelKey
		now       telem.TimeStamp
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, FileSystems["memFS"]())
		idx, data = db.createIndexed(ctx, telem.Int64T)
		now = telem.Now()
	})
	open := func(
		ctx SpecContext,
		name string,
		authority control.Authority,
		start telem.TimeStamp,
		stamped bool,
	) *writer.Writer {
		GinkgoHelper()
		keys := []cesium.ChannelKey{idx, data}
		if stamped {
			keys = keys[1:]
		}
		w, err := db.svc.Open(ctx, writer.Config{
			ControlSubject: control.Subject{Key: name, Name: name},
			Keys:           channel.KeysFromUint32(keys),
			Start:          start,
			Authorities:    []control.Authority{authority},
			AutoIndex:      new(stamped),
			Sync:           new(true),
		})
		if err != nil {
			fmt.Printf("\n__%s open refused: %.220s\n", name, err)
			return nil
		}
		return w
	}
	// put sends 1 at stamp, or with no time when stamp is zero.
	put := func(what string, w *writer.Writer, stamp telem.TimeStamp) {
		if w == nil {
			return
		}
		fr := telem.UnaryFrame(data, telem.NewSeriesV[int64](1))
		if stamp != 0 {
			fr = fr.Append(idx, telem.NewSeriesV(stamp))
		}
		ok, err := w.Write(frame.NewFromStorage(fr))
		if err == nil && ok {
			_, ok, err = w.Commit()
		}
		fmt.Printf("\n__%s: taken=%t err=%.220v\n", what, ok && err == nil, err)
	}
	end := func(w *writer.Writer) {
		if w == nil {
			return
		}
		if err := w.Close(); err != nil {
			fmt.Printf("\n__close: %.120s\n", err)
		}
	}

	It("Ahead: two sensors whose clock is 2 s ahead of the Core", func(
		ctx SpecContext,
	) {
		arc := open(ctx, "arc", 100, now.Add(-1*s), false)
		put("ahead first command", arc, now.Add(-1*s))
		put("ahead sensor 1, 2 s ahead", arc, now.Add(2*s))
		put("ahead sensor 2, 2 ms late", arc, now.Add(2*s-2*ms))
		end(arc)
		at := telem.Now()
		arc = open(ctx, "arc", 100, at, false)
		put("ahead sensor 2, at the time of the Core", arc, at)
		end(arc)
	})

	It("Fast: the clock of the Arc is 2 s ahead, and a person clicks", func(
		ctx SpecContext,
	) {
		arc := open(ctx, "arc", 100, now.Add(-1*s), false)
		put("fast first command", arc, now.Add(-1*s))
		put("fast late command at the time of the Arc", arc, now.Add(2*s))
		person := open(ctx, "person", 255, telem.Now(), true)
		put("fast click", person, 0)
		time.Sleep(2500 * time.Millisecond)
		put("fast second click 2.5 s later, same writer", person, 0)
		end(person)
		again := open(ctx, "person", 255, telem.Now(), true)
		put("fast third click, new writer", again, 0)
		end(again)
		end(arc)
	})

	It("Good: the same click after commands with the time of a good clock", func(
		ctx SpecContext,
	) {
		arc := open(ctx, "arc", 100, now.Add(-1*s), false)
		put("good first command", arc, now.Add(-1*s))
		put("good second command", arc, now)
		person := open(ctx, "person", 255, telem.Now(), true)
		put("good click", person, 0)
		end(person)
		end(arc)
	})

	It("Between: an old command between two clicks of one session", func(
		ctx SpecContext,
	) {
		person := open(ctx, "person", 255, now.Add(-10*s), false)
		put("between click 1", person, now.Add(-10*s))
		put("between click 2", person, now.Add(-1*s))
		end(person)
		arc := open(ctx, "arc", 100, now.Add(-5*s), false)
		put("between old command", arc, now.Add(-5*s))
		end(arc)
	})
})
