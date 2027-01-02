// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

func set(path string, value any) secret.Action {
	return secret.NewSetAction(secret.SetPayload{Path: []string{path}, Value: value})
}

var _ = Describe("Dispatch", func() {
	type frame = actions.Scoped[secret.Key, secret.Action]
	var (
		e *env
		s secret.Secret
	)
	write := func(ctx context.Context, fn func(secret.Writer) error) error {
		return e.write(ctx, func(w secret.Writer) error {
			return fn(w.WithDispatchKey("dk"))
		})
	}
	apply := func(ctx context.Context, acts ...secret.Action) error {
		return write(ctx, func(w secret.Writer) error {
			_, err := w.Apply(ctx, s.Base().Key, acts...)
			return err
		})
	}
	record := func() *Recorder[secret.Key, secret.Action] {
		rec := &Recorder[secret.Key, secret.Action]{}
		DeferCleanup(e.svc.Actions().OnChange(rec.Record))
		return rec
	}
	BeforeEach(func(ctx SpecContext) {
		e = newEnv(ctx)
		s = e.createStored(ctx, "Before", "hunter2")
	})

	It("Should store the edited name and keep the value", func(ctx SpecContext) {
		Expect(apply(ctx, set("name", "After"))).To(Succeed())
		got := e.retrieve(ctx, s.Base().Key)
		Expect(got.Base().Name).To(Equal("After"))
		gotStored, ok := got.Variant.(secret.StoredSecret)
		Expect(ok).To(BeTrue())
		stored, ok := s.Variant.(secret.StoredSecret)
		Expect(ok).To(BeTrue())
		Expect(gotStored.Value).To(Equal(stored.Value))
	})

	DescribeTable(
		"Should refuse an edit",
		func(
			ctx SpecContext,
			act secret.Action,
			matcher string,
		) {
			err := apply(ctx, act)
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(err).To(MatchError(ContainSubstring(matcher)))
			Expect(e.retrieve(ctx, s.Base().Key)).To(Equal(s))
		},
		Entry(
			"of the value",
			set("value", "x"),
			`[value]: the path names no editable field`,
		),
		Entry(
			"of the source",
			set("source", "file"),
			`[source]: the path names no editable field`,
		),
		Entry(
			"that creates the secret",
			secret.NewCreateAction(secret.CreatePayload{}),
			"a secret create",
		),
		Entry(
			"that removes the name",
			secret.NewRemoveAction(secret.RemovePayload{Key: "name"}),
			"[name]: the document requires a value",
		),
		Entry(
			"that inserts into the name",
			secret.NewInsertAction(secret.InsertPayload{
				Path:  []string{"name"},
				Value: map[string]any{"key": "a"},
			}),
			"[name]: the value is not a list",
		),
		Entry(
			"that moves within the name",
			secret.NewMoveAction(secret.MovePayload{Path: []string{"name"}, Key: "a"}),
			"[name]: the value is not a list",
		),
	)

	Describe("Value replace", func() {
		replace := func(value string) secret.Action {
			return secret.NewReplaceValueAction(
				secret.ReplaceValuePayload{Value: value},
			)
		}

		It("Should encrypt the new value and set updated", func(ctx SpecContext) {
			e.now += telem.SecondTS
			Expect(apply(ctx, replace("hunter3"))).To(Succeed())
			Expect(e.svc.Reveal(ctx, e.db, s.Base().Key)).To(Equal(
				map[secret.Key][]byte{s.Base().Key: []byte("hunter3")},
			))
			got := e.retrieve(ctx, s.Base().Key)
			Expect(got.Base().Updated).To(Equal(e.now))
			Expect(got.Base().Name).To(Equal("Before"))
		})

		It("Should broadcast a value change in place of the replace",
			func(ctx SpecContext) {
				rec := record()
				var added []secret.Action
				Expect(write(ctx, func(w secret.Writer) error {
					var err error
					added, err = w.Apply(
						ctx,
						s.Base().Key,
						set("name", "After"),
						replace("hunter3"),
					)
					return err
				})).To(Succeed())
				frames := rec.Snapshot()
				Expect(frames).To(HaveLen(2))
				changed := secret.NewValueChangedAction(secret.ValueChangedPayload{
					Updated: e.retrieve(ctx, s.Base().Key).Base().Updated,
				})
				Expect(frames[0].Actions).To(Equal(
					[]secret.Action{set("name", "After"), changed},
				))
				Expect(frames[1].Actions).
					To(Equal([]secret.Action{set("handle", "after")}))
				Expect(added).To(Equal([]secret.Action{changed}))
			},
		)

		DescribeTable("Should refuse a replace",
			func(ctx SpecContext, act secret.Action, matcher string) {
				Expect(apply(ctx, act)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(matcher)),
				))
				Expect(e.retrieve(ctx, s.Base().Key)).To(Equal(s))
			},
			Entry("with an empty value", replace(""), "value: required"),
			Entry(
				"that a client sends as a value change",
				secret.NewValueChangedAction(secret.ValueChangedPayload{}),
				"a value change",
			),
		)

		It("Should refuse a replace of a file secret", func(ctx SpecContext) {
			s = e.createFile(ctx, "File", "token", otherRack)
			Expect(apply(ctx, replace("hunter3"))).To(MatchError(ContainSubstring(
				"source: must be stored to replace the value",
			)))
		})
	})

	It("Should refuse an empty name", func(ctx SpecContext) {
		Expect(
			apply(ctx, set("name", "")),
		).To(MatchError(ContainSubstring("name: required")))
		Expect(e.retrieve(ctx, s.Base().Key)).To(Equal(s))
	})

	It("Should broadcast a create without the value", func(ctx SpecContext) {
		rec := record()
		created := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Created"},
		}}
		Expect(write(ctx, func(w secret.Writer) error {
			return w.Create(ctx, &created, []byte("hunter2"))
		})).To(Succeed())
		frames := rec.Snapshot()
		Expect(frames).To(HaveLen(1))
		Expect(frames[0].Actions).To(HaveLen(1))
		payload := frames[0].Actions[0].Create.Secret
		Expect(payload.Base()).To(Equal(created.Base()))
		stored, ok := payload.Variant.(secret.StoredSecret)
		Expect(ok).To(BeTrue())
		Expect(stored.Value).To(BeNil())
	})

	It(
		"Should broadcast an applied batch with its dispatch key",
		func(ctx SpecContext) {
			rec := record()
			Expect(apply(ctx, set("name", "After"))).To(Succeed())
			frames := rec.Snapshot()
			Expect(frames).To(Equal([]frame{{
				Key:         s.Base().Key,
				DispatchKey: "dk",
				Seq:         frames[0].Seq,
				ID:          frames[0].ID,
				Actions:     []secret.Action{set("name", "After")},
			}, {
				Key:     s.Base().Key,
				Seq:     frames[1].Seq,
				ID:      frames[1].ID,
				Actions: []secret.Action{set("handle", "after")},
			}}))
		},
	)

	It("Should broadcast the set that a rename applies", func(ctx SpecContext) {
		rec := record()
		Expect(write(ctx, func(w secret.Writer) error {
			return w.Rename(ctx, s.Base().Key, "After")
		})).To(Succeed())
		frames := rec.Snapshot()
		Expect(frames).To(HaveLen(2))
		Expect(frames[0].Actions).To(Equal([]secret.Action{set("name", "After")}))
		Expect(frames[1].Actions).To(Equal([]secret.Action{set("handle", "after")}))
	})
})
