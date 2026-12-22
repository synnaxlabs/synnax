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
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// The Fast example of check/sy-8219-one-rule, on v0.62.1. A click sends its own time.
var _ = Describe("Check: one rule", func() {
	It("Fast: the clock of the Arc is 2 s ahead, and a person clicks", func(
		ctx SpecContext,
	) {
		node := testutil.OpenNode(GinkgoT().Context())
		idx := MustSucceed(node.CreateChannels(ctx, []channel.Channel{
			{Name: "valve_time", IsIndex: true, DataType: telem.TimestampT},
		}))[0]
		data := MustSucceed(node.CreateChannels(ctx, []channel.Channel{
			{Name: "valve", DataType: telem.Int64T, LocalIndex: idx.LocalKey},
		}))[0]
		keys := []channel.Key{idx.Key(), data.Key()}
		open := func(name string, authority control.Authority, start telem.TimeStamp) *writer.Writer {
			w, err := node.Framer.OpenWriter(ctx, writer.Config{
				ControlSubject: control.Subject{Key: name, Name: name},
				Keys:           keys,
				Start:          start,
				Authorities:    []control.Authority{authority},
				Sync:           new(true),
			})
			if err != nil {
				fmt.Printf("\n__%s open refused: %.220s\n", name, err)
				return nil
			}
			return w
		}
		put := func(what string, w *writer.Writer, stamp telem.TimeStamp) {
			if w == nil {
				return
			}
			ok, err := w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesV(stamp), telem.NewSeriesV[int64](1),
			}))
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
		now := telem.Now()
		arc := open("arc", 100, now.Add(-1*telem.Second))
		put("fast first command", arc, now.Add(-1*telem.Second))
		put("fast late command at the time of the Arc", arc, now.Add(2*telem.Second))
		person := open("person", 255, telem.Now())
		put("fast click", person, telem.Now())
		time.Sleep(2500 * time.Millisecond)
		put("fast second click 2.5 s later, same writer", person, telem.Now())
		end(person)
		again := open("person", 255, telem.Now())
		put("fast third click, new writer", again, telem.Now())
		end(again)
		end(arc)
	})
})
