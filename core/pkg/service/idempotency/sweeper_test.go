// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package idempotency_test

import (
	"context"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/idempotency"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

type entry struct{ Key uint32 }

func (e entry) GorpKey() uint32 { return e.Key }

var _ = Describe("Sweeper", func() {
	var (
		db    *gorp.DB
		table *gorp.Table[uint32, entry]
		clock atomic.Int64
		ticks chan time.Time
		ttl   = time.Hour
	)

	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		table = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, entry]{DB: db}))
		clock.Store(int64(10 * telem.Hour))
		ticks = make(chan time.Time)
	})

	now := func() telem.TimeStamp { return telem.TimeStamp(clock.Load()) }

	var interval time.Duration

	open := func(ttl time.Duration) *idempotency.Sweeper {
		return MustSucceed(idempotency.NewSweeper(idempotency.SweeperConfig{
			DB:  db,
			TTL: ttl,
			Now: now,
			NewTicker: func(i time.Duration) (<-chan time.Time, func()) {
				interval = i
				return ticks, func() {}
			},
		}))
	}

	// run runs s until the spec ends.
	run := func(ctx context.Context, s *idempotency.Sweeper) {
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- s.Run(runCtx) }()
		DeferCleanup(func() {
			cancel()
			Eventually(done).Should(Receive(BeNil()))
		})
	}

	// tick returns once a sweep that started after the call has returned: Run takes the
	// second tick only after the sweep of the first returns. The sweep of the second
	// tick may still be running.
	tick := func() {
		ticks <- time.Time{}
		ticks <- time.Time{}
	}

	set := func(ctx context.Context, key string, at telem.TimeStamp) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return table.Idempotency().Set(
				ctx,
				tx,
				"user",
				key,
				gorp.IdempotencyRecord[uint32]{Keys: []uint32{1}, CreatedAt: at},
			)
		})).To(Succeed())
	}

	exists := func(key string) bool {
		GinkgoHelper()
		_, err := table.Idempotency().Get(db, "user", key)
		if errors.Is(err, query.ErrNotFound) {
			return false
		}
		Expect(err).ToNot(HaveOccurred())
		return true
	}

	It("Should reject a TTL that is not positive", func() {
		Expect(idempotency.NewSweeper(idempotency.SweeperConfig{DB: db, TTL: -1})).
			Error().To(MatchError(validate.ErrValidation))
	})

	DescribeTable("Should sweep every 24th of the TTL, and at least every second",
		func(ctx SpecContext, ttl, expected time.Duration) {
			run(ctx, open(ttl))
			tick()
			Expect(interval).To(Equal(expected))
		},
		Entry("default", idempotency.DefaultTTL, 14*time.Hour),
		Entry("short", 10*time.Second, time.Second),
	)

	It("Should sweep once when it starts", func(ctx SpecContext) {
		set(ctx, "old", now().Add(-telem.TimeSpan(ttl)-1))
		run(ctx, open(ttl))
		Eventually(func() bool { return exists("old") }).Should(BeFalse())
	})

	It(
		"Should delete the records older than the TTL on each tick",
		func(ctx SpecContext) {
			set(ctx, "old", now().Add(-telem.TimeSpan(ttl)-1))
			set(ctx, "edge", now().Add(-telem.TimeSpan(ttl)))
			set(ctx, "new", now())
			run(ctx, open(ttl))
			tick()
			Expect(exists("old")).To(BeFalse())
			Expect(exists("edge")).To(BeTrue())
			Expect(exists("new")).To(BeTrue())
			clock.Store(int64(now().Add(telem.TimeSpan(2 * ttl))))
			tick()
			Expect(exists("edge")).To(BeFalse())
			Expect(exists("new")).To(BeFalse())
		},
	)
	It("Should keep running after a sweep fails", func(ctx SpecContext) {
		corrupt := []byte("gorp.idempotency.entry\x00\x04userbad")
		Expect(db.Set(ctx, corrupt, []byte{0xc1})).To(Succeed())
		set(ctx, "old", now().Add(-telem.TimeSpan(ttl)-1))
		run(ctx, open(ttl))
		tick()
		Expect(exists("old")).To(BeTrue())
		Expect(db.Delete(ctx, corrupt)).To(Succeed())
		tick()
		Expect(exists("old")).To(BeFalse())
	})

	It("Should sweep on a real ticker by default", func(ctx SpecContext) {
		set(ctx, "old", now().Add(-telem.TimeSpan(ttl)-1))
		s := MustSucceed(idempotency.NewSweeper(idempotency.SweeperConfig{
			DB:  db,
			TTL: ttl,
			Now: now,
		}))
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- s.Run(runCtx) }()
		Eventually(func() bool { return exists("old") }).Should(BeFalse())
		cancel()
		Eventually(done).Should(Receive(BeNil()))
	})
})
