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
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	xcontrol "github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// These specs pin the control behavior of Cesium writers in the v0.62.0 release: what
// each control update carries, which writer takes control when the writer in control
// leaves, and when a channel drops out of the control states.
var _ = Describe("Control updates and release", func() {
	type (
		state    = xcontrol.State[cesium.ChannelKey]
		transfer = xcontrol.Transfer[cesium.ChannelKey]
	)
	var (
		db      *testDB
		mu      sync.Mutex
		updates []controlUpdate
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, fs.NewMem())
		mu.Lock()
		updates = nil
		mu.Unlock()
		DeferCleanup(db.OnControlUpdate(func(u controlUpdate) {
			mu.Lock()
			defer mu.Unlock()
			updates = append(updates, u)
		}))
	})
	// taken returns the control updates since the last call. An update reaches its
	// handlers before the call that makes it returns.
	taken := func() []controlUpdate {
		mu.Lock()
		defer mu.Unlock()
		u := updates
		updates = nil
		return u
	}
	subject := func(name string) xcontrol.Subject {
		return xcontrol.Subject{Key: name, Name: name}
	}
	at := func(
		s xcontrol.Subject,
		auth xcontrol.Authority,
		key cesium.ChannelKey,
	) *state {
		return &state{Subject: s, Resource: key, Authority: auth}
	}
	// indexes creates n index channels.
	indexes := func(ctx SpecContext, n int) []cesium.ChannelKey {
		GinkgoHelper()
		keys := make([]cesium.ChannelKey, n)
		for i := range keys {
			keys[i] = GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      keys[i],
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
		}
		return keys
	}
	open := func(
		ctx SpecContext,
		s xcontrol.Subject,
		auth xcontrol.Authority,
		keys ...cesium.ChannelKey,
	) *storageWriter {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, storageConfig{
			ControlSubject: s,
			Channels:       keys,
			Authorities:    []xcontrol.Authority{auth},
			Start:          telem.SecondTS,
		}))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		return w
	}
	// expectOne expects one update since the last call to taken, holding transfers in
	// any order.
	expectOne := func(transfers ...transfer) {
		GinkgoHelper()
		u := taken()
		Expect(u).To(HaveLen(1))
		Expect(u[0].Transfers).To(ConsistOf(transfers))
	}
	a, b, c := subject("a"), subject("b"), subject("c")

	Describe("Content", func() {
		It("Should send the acquires of an open in one update, and nothing for an "+
			"open that takes no control", func(ctx SpecContext) {
			keys := indexes(ctx, 3)
			open(ctx, a, 100, keys...)
			expectOne(
				transfer{To: at(a, 100, keys[0])},
				transfer{To: at(a, 100, keys[1])},
				transfer{To: at(a, 100, keys[2])},
			)
			open(ctx, b, 50, keys...)
			Expect(taken()).To(BeEmpty())
		})

		It("Should send one update with only the transfers that occurred, for a "+
			"SetAuthority that names its channels", func(ctx SpecContext) {
			keys := indexes(ctx, 2)
			w := open(ctx, a, 100, keys...)
			open(ctx, b, 50, keys[0])
			taken()
			Expect(w.SetAuthority(storageConfig{
				Channels:    keys,
				Authorities: []xcontrol.Authority{10, 100},
			})).To(Succeed())
			expectOne(transfer{From: at(a, 100, keys[0]), To: at(b, 50, keys[0])})
		})

		It("Should send one update with only the transfers that occurred, for a "+
			"SetAuthority that names no channel", func(ctx SpecContext) {
			keys := indexes(ctx, 3)
			open(ctx, c, 200, keys[2])
			w := open(ctx, a, 100, keys...)
			open(ctx, b, 50, keys[0])
			taken()
			Expect(w.SetAuthority(storageConfig{
				Authorities: []xcontrol.Authority{10},
			})).To(Succeed())
			expectOne(
				transfer{From: at(a, 100, keys[0]), To: at(b, 50, keys[0])},
				transfer{From: at(a, 100, keys[1]), To: at(a, 10, keys[1])},
			)
		})

		It("Should send the releases of a Close in one update", func(ctx SpecContext) {
			keys := indexes(ctx, 2)
			w := open(ctx, a, 100, keys...)
			open(ctx, b, 50, keys[0])
			taken()
			Expect(w.Close()).To(Succeed())
			expectOne(
				transfer{From: at(a, 100, keys[0]), To: at(b, 50, keys[0])},
				transfer{From: at(a, 100, keys[1])},
			)
		})

		It("Should send nothing for an open that fails, and leave control as it was",
			func(ctx SpecContext) {
				keys := indexes(ctx, 2)
				open(ctx, b, 200, keys[1])
				taken()
				Expect(db.OpenWriter(ctx, storageConfig{
					ControlSubject:    a,
					Channels:          keys,
					Authorities:       []xcontrol.Authority{100},
					Start:             telem.SecondTS,
					ErrOnUnauthorized: new(true),
				})).Error().To(MatchError(xcontrol.ErrUnauthorized))
				Expect(taken()).To(BeEmpty())
				Expect(db.ControlStates().Transfers).To(ConsistOf(
					transfer{To: at(b, 200, keys[1])},
				))
			})

		It("Should send nothing for a write, a commit, the end of a domain, or a "+
			"delete", func(ctx SpecContext) {
			keys := indexes(ctx, 2)
			w := open(ctx, a, 100, keys[0])
			taken()
			MustSucceed(w.Write(ctx, telem.UnaryFrame(
				keys[0],
				telem.NewSeriesSecondsTSV(1, 2, 3),
			)))
			MustSucceed(w.Commit(ctx))
			Expect(w.EndDomain(ctx, keys[0])).To(Succeed())
			Expect(taken()).To(BeEmpty())
			// A delete refuses a range that a writer holds.
			Expect(w.Close()).To(Succeed())
			expectOne(transfer{From: at(a, 100, keys[0])})
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{keys[0]},
				nil,
				(2 * telem.SecondTS).Range(3*telem.SecondTS),
			)).To(Succeed())
			Expect(db.Delete([]cesium.ChannelKey{keys[1]})).To(Succeed())
			Expect(taken()).To(BeEmpty())
		})
	})

	Describe("Release", func() {
		It("Should give control to the writer with the next highest authority when "+
			"the writer in control closes", func(ctx SpecContext) {
			key := indexes(ctx, 1)[0]
			w := open(ctx, a, 200, key)
			open(ctx, b, 100, key)
			open(ctx, c, 150, key)
			taken()
			Expect(w.Close()).To(Succeed())
			expectOne(transfer{From: at(a, 200, key), To: at(c, 150, key)})
		})

		It("Should give control to the earlier of two writers with the same "+
			"authority when the writer in control closes", func(ctx SpecContext) {
			key := indexes(ctx, 1)[0]
			w := open(ctx, a, 200, key)
			open(ctx, b, 100, key)
			open(ctx, c, 100, key)
			taken()
			Expect(w.Close()).To(Succeed())
			expectOne(transfer{From: at(a, 200, key), To: at(b, 100, key)})
		})

		It("Should give control to the earlier of the next highest writers when the "+
			"writer in control lowers its authority", func(ctx SpecContext) {
			key := indexes(ctx, 1)[0]
			w := open(ctx, a, 200, key)
			open(ctx, b, 150, key)
			open(ctx, c, 150, key)
			taken()
			Expect(w.SetAuthority(storageConfig{
				Authorities: []xcontrol.Authority{10},
			})).To(Succeed())
			expectOne(transfer{From: at(a, 200, key), To: at(b, 150, key)})
		})
	})

	It("Should drop a channel from the control states when its last writer closes",
		func(ctx SpecContext) {
			key := indexes(ctx, 1)[0]
			first := open(ctx, a, 100, key)
			second := open(ctx, b, 50, key)
			Expect(first.Close()).To(Succeed())
			Expect(db.ControlStates().Transfers).To(ConsistOf(
				transfer{To: at(b, 50, key)},
			))
			Expect(second.Close()).To(Succeed())
			Expect(db.ControlStates().Transfers).To(BeEmpty())
		})
})
