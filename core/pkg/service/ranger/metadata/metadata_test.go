// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metadata_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Metadata", Ordered, func() {
	var (
		db          *gorp.DB
		rangerSvc   *ranger.Service
		metadataSvc *metadata.Service
		tx          gorp.Tx
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		g := channeltestutil.OpenGroups(ctx, db)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{
			DB: db,
		}))
		rangerSvc = MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
			DB:    db,
			Group: g,
		}))
		metadataSvc = MustOpen(metadata.OpenService(ctx, metadata.ServiceConfig{
			DB: db,
		}))
	})
	BeforeEach(func() {
		tx = DeferClose(db.OpenTx())
	})

	// createRange creates a range from 5 to 10 seconds in tx.
	createRange := func(ctx SpecContext) *ranger.Range {
		GinkgoHelper()
		r := &ranger.Range{
			Name: "Range",
			TimeRange: telem.TimeRange{
				Start: telem.TimeStamp(5 * telem.Second),
				End:   telem.TimeStamp(10 * telem.Second),
			},
		}
		Expect(rangerSvc.NewWriter(tx).Create(ctx, r)).To(Succeed())
		return r
	}
	// createRangeWithPair creates a range in tx that holds the pair key=value.
	createRangeWithPair := func(ctx SpecContext) *ranger.Range {
		GinkgoHelper()
		r := createRange(ctx)
		Expect(
			metadataSvc.NewWriter(tx).
				Create(ctx, metadata.Pair{Range: r.Key, Key: "key", Value: "value"}),
		).To(Succeed())
		return r
	}

	It("Should be able to store key-value pairs in a range", func(ctx SpecContext) {
		createRangeWithPair(ctx)
	})

	It("Should retrieve key-value pairs through a snapshot", func(ctx SpecContext) {
		r := createRangeWithPair(ctx)
		Expect(tx.Commit(ctx)).To(Succeed())
		var pairs []metadata.Pair
		Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
			pairs, err = metadataSvc.NewReader(snap).
				GetMany(ctx, r.Key, []string{"key"})
			return err
		})).To(Succeed())
		Expect(
			pairs,
		).To(Equal([]metadata.Pair{{Range: r.Key, Key: "key", Value: "value"}}))
	})

	It("Should list key-value pairs through a snapshot", func(ctx SpecContext) {
		r := createRangeWithPair(ctx)
		Expect(tx.Commit(ctx)).To(Succeed())
		var pairs []metadata.Pair
		Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
			pairs, err = metadataSvc.NewReader(snap).List(ctx, r.Key)
			return err
		})).To(Succeed())
		Expect(
			pairs,
		).To(Equal([]metadata.Pair{{Range: r.Key, Key: "key", Value: "value"}}))
	})

	It(
		"Should be able to retrieve key-value pairs from a range",
		func(ctx SpecContext) {
			r := createRangeWithPair(ctx)
			Expect(metadataSvc.NewReader(tx).GetMany(ctx, r.Key, []string{"key"})).
				To(Equal([]metadata.Pair{{Range: r.Key, Key: "key", Value: "value"}}))
		},
	)

	It("Should be able to delete key-value pairs from a range", func(ctx SpecContext) {
		r := createRangeWithPair(ctx)
		Expect(metadataSvc.NewWriter(tx).Delete(ctx, r.Key, "key")).To(Succeed())
		Expect(metadataSvc.NewReader(tx).List(ctx, r.Key)).To(BeEmpty())
	})

	It("Should set many key-value pairs on the range", func(ctx SpecContext) {
		r := createRange(ctx)
		Expect(metadataSvc.NewWriter(tx).Create(ctx, []metadata.Pair{
			{Range: r.Key, Key: "key1", Value: "value1"},
			{Range: r.Key, Key: "key2", Value: "value2"},
		}...)).To(Succeed())
		Expect(
			metadataSvc.NewReader(tx).GetMany(ctx, r.Key, []string{"key1", "key2"}),
		).To(ConsistOf(
			metadata.Pair{Range: r.Key, Key: "key1", Value: "value1"},
			metadata.Pair{Range: r.Key, Key: "key2", Value: "value2"},
		))
	})

	It("Should refuse to create a pair whose key exists", func(ctx SpecContext) {
		r := &ranger.Range{Name: "Range", TimeRange: telem.NewRangeSeconds(5, 10)}
		Expect(rangerSvc.NewWriter(tx).Create(ctx, r)).To(Succeed())
		w := metadataSvc.NewWriter(tx)
		Expect(w.Create(ctx, metadata.Pair{Range: r.Key, Key: "key", Value: "a"})).
			To(Succeed())
		Expect(w.Create(ctx, metadata.Pair{Range: r.Key, Key: "key", Value: "b"})).
			To(MatchError(validate.ErrValidation))
		Expect(metadataSvc.NewReader(tx).List(ctx, r.Key)).
			To(Equal([]metadata.Pair{{Range: r.Key, Key: "key", Value: "a"}}))
	})

	It("Should name the position and the key of a pair that exists", func(
		ctx SpecContext,
	) {
		r := &ranger.Range{Name: "Range", TimeRange: telem.NewRangeSeconds(5, 10)}
		Expect(rangerSvc.NewWriter(tx).Create(ctx, r)).To(Succeed())
		w := metadataSvc.NewWriter(tx)
		Expect(w.Create(ctx, metadata.Pair{Range: r.Key, Key: "owner", Value: "a"})).
			To(Succeed())
		err := w.Create(
			ctx,
			metadata.Pair{Range: r.Key, Key: "shift", Value: "b"},
			metadata.Pair{Range: r.Key, Key: "owner", Value: "c"},
		)
		Expect(err).To(BeAssignableToTypeOf(validate.PathError{}))
		Expect(err).To(MatchError("1.key: owner already exists on the range"))
	})

	It("Should name the second position of a key that a request repeats", func(
		ctx SpecContext,
	) {
		r := &ranger.Range{Name: "Range", TimeRange: telem.NewRangeSeconds(5, 10)}
		Expect(rangerSvc.NewWriter(tx).Create(ctx, r)).To(Succeed())
		Expect(metadataSvc.NewWriter(tx).Create(
			ctx,
			metadata.Pair{Range: r.Key, Key: "owner", Value: "a"},
			metadata.Pair{Range: r.Key, Key: "owner", Value: "b"},
		)).To(MatchError("1.key: owner already exists on the range"))
	})

	It("Should reject a pair on a range that does not exist", func(ctx SpecContext) {
		missing := uuid.New()
		err := metadataSvc.NewWriter(tx).Create(ctx, []metadata.Pair{
			{Range: missing, Key: "key", Value: "value"},
		}...)
		Expect(err).To(BeAssignableToTypeOf(validate.PathError{}))
		Expect(err).To(MatchError(
			"range: range " + missing.String() + " does not exist: validation error",
		))
	})

	It("Should delete the pairs of a deleted range", func(ctx SpecContext) {
		r := &ranger.Range{Name: "Range", TimeRange: telem.NewRangeSeconds(5, 10)}
		Expect(rangerSvc.NewWriter(tx).Create(ctx, r)).To(Succeed())
		Expect(metadataSvc.NewWriter(tx).Create(ctx, []metadata.Pair{
			{Range: r.Key, Key: "key", Value: "value"},
		}...)).To(Succeed())
		Expect(rangerSvc.NewWriter(tx).Delete(ctx, r.Key)).To(Succeed())
		Expect(metadataSvc.NewReader(tx).List(ctx, r.Key)).To(BeEmpty())
	})

	It("Should be able to list all key-value pairs in a range", func(ctx SpecContext) {
		r := createRange(ctx)
		w := metadataSvc.NewWriter(tx)
		Expect(w.Create(ctx, []metadata.Pair{
			{Range: r.Key, Key: "key1", Value: "value1"},
			{Range: r.Key, Key: "key2", Value: "value2"},
		}...)).To(Succeed())
		pairs := MustSucceed(metadataSvc.NewReader(tx).List(ctx, r.Key))
		Expect(pairs).To(Equal([]metadata.Pair{
			{Range: r.Key, Key: "key1", Value: "value1"},
			{Range: r.Key, Key: "key2", Value: "value2"},
		}))
		Expect(w.Delete(ctx, r.Key, "key1")).To(Succeed())
		pairs = MustSucceed(metadataSvc.NewReader(tx).List(ctx, r.Key))
		Expect(pairs).To(Equal([]metadata.Pair{
			{Range: r.Key, Key: "key2", Value: "value2"},
		}))
	})
	It("Should list only the pairs of the range", func(ctx SpecContext) {
		tr := telem.TimeRange{
			Start: telem.TimeStamp(5 * telem.Second),
			End:   telem.TimeStamp(10 * telem.Second),
		}
		first := &ranger.Range{Name: "First", TimeRange: tr}
		second := &ranger.Range{Name: "Second", TimeRange: tr}
		w := rangerSvc.NewWriter(tx)
		Expect(w.Create(ctx, first)).To(Succeed())
		Expect(w.Create(ctx, second)).To(Succeed())
		Expect(metadataSvc.NewWriter(tx).Create(ctx, []metadata.Pair{
			{Range: first.Key, Key: "key", Value: "first"},
			{Range: second.Key, Key: "key", Value: "second"},
		}...)).To(Succeed())
		Expect(metadataSvc.NewReader(tx).List(ctx, first.Key)).To(Equal([]metadata.Pair{
			{Range: first.Key, Key: "key", Value: "first"},
		}))
	})
})

var _ = Describe("Dispatch", func() {
	type frame = actions.Scoped[string, metadata.Action]
	var (
		db          *gorp.DB
		metadataSvc *metadata.Service
		r           ranger.Range
		pair        metadata.Pair
	)
	write := func(ctx context.Context, fn func(metadata.Writer) error) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return fn(metadataSvc.NewWriter(tx).WithDispatchKey("dk"))
		})
	}
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		g := MustOpen(
			group.OpenService(
				ctx,
				group.ServiceConfig{DB: db, NameRules: channeltestutil.NameRules()},
			),
		)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		rangerSvc := MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
			DB:    db,
			Group: g,
		}))
		metadataSvc = MustOpen(
			metadata.OpenService(ctx, metadata.ServiceConfig{DB: db}),
		)
		r = ranger.Range{Name: "Range", TimeRange: telem.NewRangeSeconds(5, 10)}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rangerSvc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		pair = metadata.Pair{Range: r.Key, Key: "key", Value: "before"}
		Expect(write(ctx, func(w metadata.Writer) error {
			return w.Create(ctx, pair)
		})).To(Succeed())
	})
	set := func(path string, value any) metadata.Action {
		return metadata.NewSetAction(
			metadata.SetPayload{Path: []string{path}, Value: value},
		)
	}
	apply := func(ctx context.Context, key string, acts ...metadata.Action) error {
		return write(ctx, func(w metadata.Writer) error {
			return w.Apply(ctx, key, acts...)
		})
	}
	retrieve := func(ctx context.Context) []metadata.Pair {
		GinkgoHelper()
		return MustSucceed(
			metadataSvc.NewReader(db).GetMany(ctx, r.Key, []string{"key"}),
		)
	}

	It("Should store the edited value", func(ctx SpecContext) {
		Expect(apply(ctx, pair.GorpKey(), set("value", "after"))).To(Succeed())
		Expect(retrieve(ctx)).
			To(Equal([]metadata.Pair{{Range: r.Key, Key: "key", Value: "after"}}))
	})

	It("Should refuse a path outside the editable fields", func(ctx SpecContext) {
		err := apply(ctx, pair.GorpKey(), set("key", "other"))
		Expect(err).To(MatchError(validate.ErrValidation))
		Expect(err).
			To(MatchError(ContainSubstring(`[key]: the path names no editable field`)))
		Expect(retrieve(ctx)).To(Equal([]metadata.Pair{pair}))
	})

	It("Should refuse a pair that does not exist", func(ctx SpecContext) {
		other := metadata.Pair{Range: r.Key, Key: "other"}
		Expect(apply(ctx, other.GorpKey(), set("value", "after"))).
			To(MatchError(query.ErrNotFound))
	})

	It("Should broadcast a create for each created pair", func(ctx SpecContext) {
		rec := &Recorder[string, metadata.Action]{}
		DeferCleanup(metadataSvc.Actions().OnChange(rec.Record))
		created := []metadata.Pair{
			{Range: r.Key, Key: "a", Value: "1"},
			{Range: r.Key, Key: "b", Value: "2"},
		}
		Expect(write(ctx, func(w metadata.Writer) error {
			return w.Create(ctx, created...)
		})).To(Succeed())
		frames := rec.Snapshot()
		Expect(frames).To(HaveLen(2))
		for i, p := range created {
			Expect(frames[i]).To(Equal(frame{
				Key:         p.GorpKey(),
				DispatchKey: "dk",
				Seq:         frames[i].Seq,
				ID:          frames[i].ID,
				Actions: []metadata.Action{
					metadata.NewCreateAction(metadata.CreatePayload{Pair: p}),
				},
			}))
		}
	})

	It("Should broadcast a set and an applied batch", func(ctx SpecContext) {
		rec := &Recorder[string, metadata.Action]{}
		DeferCleanup(metadataSvc.Actions().OnChange(rec.Record))
		created := []metadata.Pair{
			{Range: r.Key, Key: "a", Value: "1"},
			{Range: r.Key, Key: "b", Value: "2"},
		}
		Expect(write(ctx, func(w metadata.Writer) error {
			return w.Create(ctx, created...)
		})).To(Succeed())
		Expect(apply(ctx, pair.GorpKey(), set("value", "after"))).To(Succeed())
		frames := rec.Snapshot()
		Expect(frames).To(Equal([]frame{
			{
				Key:         created[0].GorpKey(),
				DispatchKey: "dk",
				Seq:         frames[0].Seq,
				ID:          frames[0].ID,
				Actions: []metadata.Action{
					metadata.NewCreateAction(metadata.CreatePayload{Pair: created[0]}),
				},
			},
			{
				Key:         created[1].GorpKey(),
				DispatchKey: "dk",
				Seq:         frames[1].Seq,
				ID:          frames[1].ID,
				Actions: []metadata.Action{
					metadata.NewCreateAction(metadata.CreatePayload{Pair: created[1]}),
				},
			},
			{
				Key:         pair.GorpKey(),
				DispatchKey: "dk",
				Seq:         frames[2].Seq,
				ID:          frames[2].ID,
				Actions:     []metadata.Action{set("value", "after")},
			},
		}))
	})
})

var _ = Describe("RangeOf", func() {
	DescribeTable("Should return the resource ID of the range that owns the pair",
		func(key string) {
			pair := metadata.Pair{Range: uuid.New(), Key: key, Value: "value"}
			Expect(metadata.RangeOf(pair.GorpKey())).To(Equal(resource.ID{
				Type: resource.TypeRange,
				Key:  pair.Range.String(),
			}))
		},
		Entry("a plain key", "key"),
		Entry("a key that holds the separator", "a<--->b"),
	)
})
