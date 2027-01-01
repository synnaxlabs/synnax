// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package actions_test

import (
	"context"
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	gorptestutil "github.com/synnaxlabs/gorp/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Scoped", func() {
	It("Should marshal to snake_case JSON with all fields", func() {
		key := uuid.MustParse("11111111-1111-1111-1111-111111111111")
		scoped := actions.Scoped[uuid.UUID, testAction]{
			Key:         key,
			DispatchKey: "batch-7",
			Seq:         42,
			Actions:     []testAction{{Type: "rename", Payload: "next"}},
		}
		b := MustSucceed(json.Marshal(scoped))
		var decoded map[string]any
		Expect(json.Unmarshal(b, &decoded)).To(Succeed())
		Expect(decoded).To(HaveKeyWithValue("key", key.String()))
		Expect(decoded).To(HaveKeyWithValue("dispatch_key", "batch-7"))
		Expect(decoded).To(HaveKeyWithValue("seq", float64(42)))
		Expect(decoded).To(HaveKey("actions"))
	})

	It("Should round-trip an action sequence through JSON", func() {
		key := uuid.New()
		original := actions.Scoped[uuid.UUID, testAction]{
			Key:         key,
			DispatchKey: "dk",
			Seq:         3,
			Actions: []testAction{
				{Type: "a", Payload: "one"},
				{Type: "b", Payload: "two"},
			},
		}
		b := MustSucceed(json.Marshal(original))
		var decoded actions.Scoped[uuid.UUID, testAction]
		Expect(json.Unmarshal(b, &decoded)).To(Succeed())
		Expect(decoded).To(Equal(original))
	})

	DescribeTable(
		"Should leave the ID out of the encoded batch",
		func(marshal func(any) ([]byte, error)) {
			scoped := actions.Scoped[uuid.UUID, testAction]{
				Key:     uuid.New(),
				Seq:     3,
				Actions: []testAction{{Type: "a", Payload: "one"}},
			}
			withID := scoped
			withID.ID = 7
			Expect(marshal(withID)).To(Equal(MustSucceed(marshal(scoped))))
		},
		Entry("JSON", func(v any) ([]byte, error) { return json.Marshal(v) }),
		Entry("MessagePack", msgpack.Codec.Encode),
	)
})

var _ = Describe("DispatchRequest", func() {
	It("Should marshal to the same wire shape as Scoped without Seq", func() {
		req := actions.DispatchRequest[uuid.UUID, testAction]{
			Key:         uuid.MustParse("22222222-2222-2222-2222-222222222222"),
			DispatchKey: "dk",
			Actions:     []testAction{{Type: "x", Payload: "y"}},
		}
		b := MustSucceed(json.Marshal(req))
		var decoded map[string]any
		Expect(json.Unmarshal(b, &decoded)).To(Succeed())
		Expect(decoded).To(HaveKeyWithValue("dispatch_key", "dk"))
		Expect(decoded).NotTo(HaveKey("seq"))
	})
})

var _ = Describe("DispatchResponse", func() {
	It("Should marshal its actions under the actions key", func() {
		res := actions.DispatchResponse[testAction]{
			Actions: []testAction{{Type: "x", Payload: "y"}},
		}
		b := MustSucceed(json.Marshal(res))
		var decoded map[string]any
		Expect(json.Unmarshal(b, &decoded)).To(Succeed())
		Expect(decoded).To(HaveKeyWithValue("actions", HaveLen(1)))
	})
	It("Should send an empty list when the Core added no actions", func() {
		res := MustSucceed(actions.NoneAdded[testAction](nil))
		Expect(string(MustSucceed(json.Marshal(res)))).To(Equal(`{"actions":[]}`))
	})
	It("Should return a zero response and the error of a failed dispatch", func() {
		err := errors.New("failed")
		Expect(actions.NoneAdded[testAction](err)).Error().To(MatchError(err))
	})
	It("Should send the actions the Core added", func() {
		added := []testAction{{Type: "x", Payload: "y"}}
		res := MustSucceed(actions.Added(added, nil))
		Expect(res.Actions).To(Equal(added))
	})
	It(
		"Should return a zero response and the error of a failed added dispatch",
		func() {
			err := errors.New("failed")
			Expect(actions.Added([]testAction{{Type: "x"}}, err)).
				Error().To(MatchError(err))
		},
	)
})

var _ = Describe("State", func() {
	var (
		db    *gorp.DB
		state *actions.State[uuid.UUID, testAction]
		rec   *Recorder[uuid.UUID, testAction]
	)
	BeforeEach(func() {
		db = DeferClose(gorptestutil.OpenGorpMsgpackDB())
		StartRun(db.Run)
		state = actions.NewState[uuid.UUID, testAction](db)
		rec = &Recorder[uuid.UUID, testAction]{}
		DeferCleanup(state.OnChange(rec.Record))
	})

	attach := func(
		ctx SpecContext,
		d actions.Dispatcher[uuid.UUID, testAction],
		key uuid.UUID,
		acts ...testAction,
	) uint64 {
		GinkgoHelper()
		var id uint64
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			id = d.Attach(tx, key, acts...)
			return nil
		})).To(Succeed())
		return id
	}

	It("Should deliver an attached batch with its commit", func(ctx SpecContext) {
		key := uuid.New()
		id := attach(ctx, state.Dispatcher(), key, testAction{Type: "ping"})
		Expect(rec.Snapshot()).To(Equal([]actions.Scoped[uuid.UUID, testAction]{{
			Key:     key,
			Seq:     1,
			ID:      id,
			Actions: []testAction{{Type: "ping"}},
		}}))
	})

	It("Should give each batch a higher Seq than the batches before it", func(
		ctx SpecContext,
	) {
		key := uuid.New()
		for range 3 {
			attach(ctx, state.Dispatcher(), key)
		}
		Expect(rec.Snapshot()).To(HaveExactElements(
			HaveField("Seq", uint64(1)),
			HaveField("Seq", uint64(2)),
			HaveField("Seq", uint64(3)),
		))
	})

	It(
		"Should deliver the batches of one transaction in order with its Seq",
		func(ctx SpecContext) {
			a, b := uuid.New(), uuid.New()
			var aID, bID uint64
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				aID = state.Dispatcher().
					WithDispatchKey("dk").
					Attach(tx, a, testAction{Type: "a"})
				bID = state.Dispatcher().Attach(tx, b, testAction{Type: "b"})
				return nil
			})).To(Succeed())
			Expect(rec.Snapshot()).To(Equal([]actions.Scoped[uuid.UUID, testAction]{
				{
					Key:         a,
					DispatchKey: "dk",
					Seq:         1,
					ID:          aID,
					Actions:     []testAction{{Type: "a"}},
				},
				{Key: b, Seq: 1, ID: bID, Actions: []testAction{{Type: "b"}}},
			}))
		},
	)

	It("Should give each batch the Seq of its commit", func(ctx SpecContext) {
		var commits []gorp.Commit
		DeferCleanup(db.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
			commits = append(commits, c)
		}))
		other := actions.NewState[uuid.UUID, testAction](db)
		attach(ctx, other.Dispatcher(), uuid.New())
		attach(ctx, state.Dispatcher(), uuid.New())
		Expect(commits).To(HaveLen(2))
		Expect(rec.Snapshot()).To(HaveExactElements(
			HaveField("Seq", commits[1].Seq),
		))
		Expect(commits[1].Seq).To(Equal(uint64(2)))
	})

	It("Should take no number for an aborted transaction", func(ctx SpecContext) {
		txErr := errors.New("abort")
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			state.Dispatcher().Attach(tx, uuid.New())
			return txErr
		})).To(MatchError(txErr))
		attach(ctx, state.Dispatcher(), uuid.New())
		Expect(rec.Snapshot()).To(HaveExactElements(HaveField("Seq", uint64(1))))
	})

	It("Should deliver nothing when the transaction aborts", func(ctx SpecContext) {
		txErr := errors.New("abort")
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			state.Dispatcher().Attach(tx, uuid.New(), testAction{Type: "a"})
			return txErr
		})).To(MatchError(txErr))
		Expect(rec.Snapshot()).To(BeEmpty())
	})

	It("Should keep the batches of two States apart", func(ctx SpecContext) {
		other := actions.NewState[uuid.UUID, testAction](db)
		otherRec := &Recorder[uuid.UUID, testAction]{}
		DeferCleanup(other.OnChange(otherRec.Record))
		attach(ctx, other.Dispatcher(), uuid.New(), testAction{Type: "other"})
		Expect(rec.Snapshot()).To(BeEmpty())
		Expect(otherRec.Snapshot()).To(HaveLen(1))
	})

	It("Should stop calling a handler after Disconnect", func(ctx SpecContext) {
		var hits int
		disconnect := state.OnChange(
			func(context.Context, actions.Scoped[uuid.UUID, testAction]) { hits++ },
		)
		attach(ctx, state.Dispatcher(), uuid.New())
		disconnect()
		attach(ctx, state.Dispatcher(), uuid.New())
		Expect(hits).To(Equal(1))
	})

	Describe("Of", func() {
		It("Should return the batches of a commit", func(ctx SpecContext) {
			var commits []gorp.Commit
			DeferCleanup(db.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
				commits = append(commits, c)
			}))
			key := uuid.New()
			id := attach(ctx, state.Dispatcher(), key, testAction{Type: "a"})
			Expect(commits).To(HaveLen(1))
			Expect(
				state.Of(commits[0]),
			).To(Equal([]actions.Scoped[uuid.UUID, testAction]{
				{Key: key, Seq: 1, ID: id, Actions: []testAction{{Type: "a"}}},
			}))
		})
	})
})

var _ = Describe("Dispatcher", func() {
	var (
		db    *gorp.DB
		state *actions.State[uuid.UUID, testAction]
		rec   *Recorder[uuid.UUID, testAction]
	)
	BeforeEach(func() {
		db = DeferClose(gorptestutil.OpenGorpMsgpackDB())
		StartRun(db.Run)
		state = actions.NewState[uuid.UUID, testAction](db)
		rec = &Recorder[uuid.UUID, testAction]{}
		DeferCleanup(state.OnChange(rec.Record))
	})

	Describe("WithDispatchKey", func() {
		It("Should stamp the dispatch key onto each batch", func(ctx SpecContext) {
			d := state.Dispatcher().WithDispatchKey("dk")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				d.Attach(tx, uuid.New())
				d.Attach(tx, uuid.New())
				return nil
			})).To(Succeed())
			Expect(rec.Snapshot()).To(HaveExactElements(
				HaveField("DispatchKey", "dk"),
				HaveField("DispatchKey", "dk"),
			))
		})

		It("Should leave the original Dispatcher unchanged", func(ctx SpecContext) {
			d := state.Dispatcher()
			d.WithDispatchKey("dk")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				d.Attach(tx, uuid.New())
				return nil
			})).To(Succeed())
			Expect(rec.Snapshot()).To(HaveExactElements(HaveField("DispatchKey", "")))
		})
	})

	Describe("Attach", func() {
		It("Should panic when the transaction is a DB", func() {
			Expect(func() { state.Dispatcher().Attach(db, uuid.New()) }).To(Panic())
		})

		It("Should return a different ID for each batch", func(ctx SpecContext) {
			key := uuid.New()
			var first, second, third uint64
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				first = state.Dispatcher().Attach(tx, key)
				second = state.Dispatcher().WithDispatchKey("dk").Attach(tx, key)
				return nil
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				third = state.Dispatcher().Attach(tx, key)
				return nil
			})).To(Succeed())
			Expect(second).NotTo(Equal(first))
			Expect(third).NotTo(BeElementOf(first, second))
			Expect(rec.Snapshot()).To(HaveExactElements(
				HaveField("ID", first),
				HaveField("ID", second),
				HaveField("ID", third),
			))
		})
	})

	Describe("Drop", func() {
		It(
			"Should leave out each batch on a dropped key, before and after the drop",
			func(
				ctx SpecContext,
			) {
				d := state.Dispatcher()
				dropped, kept := uuid.New(), uuid.New()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					d.Attach(tx, dropped, testAction{Type: "before"})
					d.Attach(tx, kept, testAction{Type: "kept"})
					d.Drop(tx, dropped)
					d.Attach(tx, dropped, testAction{Type: "after"})
					return nil
				})).To(Succeed())
				Expect(rec.Snapshot()).To(HaveExactElements(SatisfyAll(
					HaveField("Key", kept),
					HaveField("Actions", []testAction{{Type: "kept"}}),
				)))
			},
		)

		It("Should leave the batches of a later commit alone", func(ctx SpecContext) {
			d := state.Dispatcher()
			key := uuid.New()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				d.Attach(tx, uuid.New())
				d.Drop(tx, key)
				return nil
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				d.Attach(tx, key)
				return nil
			})).To(Succeed())
			Expect(rec.Snapshot()).To(ContainElement(HaveField("Key", key)))
		})

		It("Should panic when the transaction is a DB", func() {
			Expect(func() { state.Dispatcher().Drop(db, uuid.New()) }).To(Panic())
		})
	})
})
