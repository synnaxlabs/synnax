// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("SplitTimes", func() {
	index := func(key channel.Key) config.TimedEntry {
		return config.TimedEntry{
			Fact: channel.IndexFact{Key: key, Index: key, IsIndex: true},
		}
	}
	data := func(key, index channel.Key) config.TimedEntry {
		return config.TimedEntry{Fact: channel.IndexFact{Key: key, Index: index}}
	}
	disabled := func(e config.TimedEntry) config.TimedEntry {
		e.Disabled = true
		return e
	}

	DescribeTable("Should give each part one time",
		func(first int, entries []config.TimedEntry, want ...config.TimePart) {
			Expect(config.SplitTimes(entries, first)).To(Equal(want))
		},
		Entry("of no entries", -1, nil, config.TimePart{Time: -1}),
		Entry("of one time entry",
			-1, []config.TimedEntry{data(2, 1), index(1), data(3, 1)},
			config.TimePart{Time: 1, Entries: []int{0, 2}},
		),
		Entry("of two time entries, in entry order",
			-1, []config.TimedEntry{index(1), data(2, 1), index(3), data(4, 3)},
			config.TimePart{Time: 0, Entries: []int{1}},
			config.TimePart{Time: 2, Entries: []int{3}},
		),
		Entry("of two time entries, with the preferred one first",
			2, []config.TimedEntry{index(1), data(2, 1), index(3), data(4, 3)},
			config.TimePart{Time: 2, Entries: []int{3}},
			config.TimePart{Time: 0, Entries: []int{1}},
		),
		Entry("of a time entry and an index that the Driver stamped, which is last",
			-1, []config.TimedEntry{data(4, 3), index(1), data(2, 1)},
			config.TimePart{Time: 1, Entries: []int{2}},
			config.TimePart{Time: -1, Entries: []int{0}},
		),
		Entry("of two indexes that the Driver stamped, which become one",
			-1, []config.TimedEntry{data(2, 1), data(4, 3)},
			config.TimePart{Time: -1, Entries: []int{0, 1}},
		),
		Entry("of a time entry that times no other entry",
			0, []config.TimedEntry{index(1), data(4, 3)},
			config.TimePart{Time: -1, Entries: []int{0, 1}},
		),
		Entry("of a lone time entry beside one that gives a time",
			0, []config.TimedEntry{index(1), index(3), data(4, 3)},
			config.TimePart{Time: 1, Entries: []int{0, 2}},
		),
		Entry("of an entry with no index and one with no channel, in the first part",
			-1, []config.TimedEntry{
				index(1), data(2, 1), index(3), data(4, 3), data(5, 0), {},
			},
			config.TimePart{Time: 0, Entries: []int{1, 4, 5}},
			config.TimePart{Time: 2, Entries: []int{3}},
		),
		Entry("of a disabled time entry, whose data the Driver stamped",
			-1, []config.TimedEntry{disabled(index(1)), data(2, 1)},
			config.TimePart{Time: -1, Entries: []int{0, 1}},
		),
		Entry("of a disabled entry on an index with a part, in that part",
			-1, []config.TimedEntry{
				index(1), data(2, 1), index(3), data(4, 3), disabled(data(5, 3)),
			},
			config.TimePart{Time: 0, Entries: []int{1}},
			config.TimePart{Time: 2, Entries: []int{3, 4}},
		),
		Entry("of a disabled entry on an index with no part, in the first part",
			-1, []config.TimedEntry{index(1), data(2, 1), disabled(data(4, 3))},
			config.TimePart{Time: 0, Entries: []int{1, 2}},
		),
		Entry("of only disabled data, which makes its time entry an ordinary one",
			-1, []config.TimedEntry{index(1), disabled(data(2, 1))},
			config.TimePart{Time: -1, Entries: []int{0, 1}},
		),
	)
})

var _ = Describe("SplitTask", func() {
	It("Should store each part under the key of its new task", func(ctx SpecContext) {
		from, keys := uuid.New(), []uuid.UUID{uuid.New(), uuid.New()}
		split := config.SplitTask(func(
			_ context.Context,
			_ gorp.Tx,
			got uuid.UUID,
			configs ...msgpack.EncodedJSON,
		) ([]uuid.UUID, error) {
			Expect(got).To(Equal(from))
			Expect(configs).To(Equal([]msgpack.EncodedJSON{{}, {}}))
			return keys, nil
		})
		parts := make([]arctask.Config, 2)
		parts[0].Performance = arctask.PerformanceLow
		parts[1].Performance = arctask.PerformanceHigh
		tx := DeferClose(db.OpenTx())
		Expect(split.Store(ctx, tx, from, parts)).To(Succeed())
		for i, key := range keys {
			got := new(arctask.Config)
			Expect(gorp.NewRetrieve[uuid.UUID, *arctask.Config]().
				Where(gorp.MatchKeys[uuid.UUID, *arctask.Config](key)).
				Entry(&got).
				Exec(ctx, tx)).To(Succeed())
			Expect(got.Performance).To(Equal(parts[i].Performance))
		}
	})

	It("Should create no task for no parts", func(ctx SpecContext) {
		split := config.SplitTask(func(
			context.Context,
			gorp.Tx,
			uuid.UUID,
			...msgpack.EncodedJSON,
		) ([]uuid.UUID, error) {
			defer GinkgoRecover()
			Fail("created a task")
			return nil, nil
		})
		tx := DeferClose(db.OpenTx())
		Expect(split.Store(ctx, tx, uuid.New(), []arctask.Config(nil))).To(Succeed())
	})

	It("Should return the error of the split", func(ctx SpecContext) {
		refused := errors.New("refused")
		split := config.SplitTask(func(
			context.Context,
			gorp.Tx,
			uuid.UUID,
			...msgpack.EncodedJSON,
		) ([]uuid.UUID, error) {
			return nil, refused
		})
		tx := DeferClose(db.OpenTx())
		Expect(split.Store(ctx, tx, uuid.New(), make([]arctask.Config, 1))).
			To(MatchError(refused))
	})
})
