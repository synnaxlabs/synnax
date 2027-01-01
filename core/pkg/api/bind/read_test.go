// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bind_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	fmock "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
)

// labelQuery selects labels by key without naming them.
type labelQuery struct {
	keys  []label.Key
	limit int
}

// namedQuery selects labels by key and names them.
type namedQuery struct{ labelQuery }

var _ bind.Named = namedQuery{}

func (q namedQuery) Named() []resource.ID {
	return lo.Map(q.keys, func(k label.Key, _ int) resource.ID {
		return label.ResourceID(k)
	})
}

func labelKeys(labels []label.Label) []label.Key {
	return lo.Map(labels, func(l label.Label, _ int) label.Key { return l.Key })
}

// retrieveLabels is a retrieve route that keeps the labels the subject can retrieve.
func retrieveLabels(
	ctx context.Context,
	snap bind.Snapshot,
	q labelQuery,
) ([]label.Label, error) {
	var res []label.Label
	err := svc.Label.NewRetrieve().
		Where(label.MatchKeys(q.keys...)).
		Where(bind.Filter(snap, label.Match)).
		Limit(q.limit).
		Entries(&res).
		Exec(ctx, snap)
	return res, err
}

// createLabels creates n labels whose keys a table scan visits in the order created.
func createLabels(ctx context.Context, n int) []label.Label {
	GinkgoHelper()
	base := uuid.New()
	labels := make([]label.Label, n)
	for i := range labels {
		labels[i] = label.Label{
			Key: base, Name: uuid.New().String(), Color: labelColor,
		}
		labels[i].Key[15] = byte(i)
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Label.NewWriter(tx).CreateMany(ctx, &labels)
	})).To(Succeed())
	return labels
}

var _ = Describe("Read", func() {
	var (
		read  func(context.Context, labelQuery) ([]label.Label, error)
		named func(context.Context, namedQuery) ([]label.Label, error)
	)
	BeforeEach(func() {
		read = bind.Read(binder, retrieveLabels)
		named = bind.Read(
			binder,
			func(
				ctx context.Context,
				snap bind.Snapshot,
				q namedQuery,
			) ([]label.Label, error) {
				return retrieveLabels(ctx, snap, q.labelQuery)
			},
		)
	})

	It("Should return every match to a subject that can retrieve the type", func(
		ctx SpecContext,
	) {
		labels := createLabels(ctx, 3)
		u := newUser(ctx)
		grant(ctx, u, access.ActionRetrieve, resource.ID{Type: resource.TypeLabel})
		res := MustSucceed(read(AuthedCtx(ctx, u), labelQuery{keys: labelKeys(labels)}))
		Expect(labelKeys(res)).To(Equal(labelKeys(labels)))
	})

	It("Should leave out the matches that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		labels := createLabels(ctx, 3)
		u := newUser(ctx)
		grant(ctx, u, access.ActionRetrieve, labels[1].ResourceID())
		res := MustSucceed(read(AuthedCtx(ctx, u), labelQuery{keys: labelKeys(labels)}))
		Expect(labelKeys(res)).To(Equal([]label.Key{labels[1].Key}))
	})

	It("Should pass retrieve the rights of the subject", func(ctx SpecContext) {
		u := newUser(ctx)
		labels := createLabels(ctx, 2)
		seen, hidden := labels[0].ResourceID(), labels[1].ResourceID()
		grant(ctx, u, access.ActionRetrieve, seen)
		Expect(bind.Read(
			binder,
			func(_ context.Context, snap bind.Snapshot, _ string) ([]bool, error) {
				rights := snap.Rights()
				return []bool{
					rights.Allows(access.ActionRetrieve, seen),
					rights.Allows(access.ActionUpdate, seen),
					rights.Allows(access.ActionRetrieve, hidden),
				}, nil
			},
		)(AuthedCtx(ctx, u), "request")).To(Equal([]bool{true, false, false}))
	})

	It("Should fill the limit with the matches that the subject can retrieve", func(
		ctx SpecContext,
	) {
		labels := createLabels(ctx, 4)
		u := newUser(ctx)
		grant(
			ctx,
			u,
			access.ActionRetrieve,
			labels[2].ResourceID(),
			labels[3].ResourceID(),
		)
		res := MustSucceed(read(
			AuthedCtx(ctx, u),
			labelQuery{keys: labelKeys(labels), limit: 2},
		))
		Expect(labelKeys(res)).To(Equal(labelKeys(labels[2:])))
	})

	It("Should return the named records that the subject can retrieve", func(
		ctx SpecContext,
	) {
		labels := createLabels(ctx, 2)
		u := newUser(ctx)
		grant(
			ctx,
			u,
			access.ActionRetrieve,
			labels[0].ResourceID(),
			labels[1].ResourceID(),
		)
		res := MustSucceed(named(
			AuthedCtx(ctx, u),
			namedQuery{labelQuery{keys: labelKeys(labels)}},
		))
		Expect(labelKeys(res)).To(Equal(labelKeys(labels)))
	})

	It("Should deny a named record that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		labels := createLabels(ctx, 2)
		u := newUser(ctx)
		grant(ctx, u, access.ActionRetrieve, labels[0].ResourceID())
		Expect(named(
			AuthedCtx(ctx, u),
			namedQuery{labelQuery{keys: labelKeys(labels)}},
		)).Error().To(denied(u, access.ActionRetrieve, labels[1].ResourceID()))
	})

	It("Should deny a named key with no record that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		u := newUser(ctx)
		missing := uuid.New()
		Expect(named(
			AuthedCtx(ctx, u),
			namedQuery{labelQuery{keys: []label.Key{missing}}},
		)).Error().To(denied(u, access.ActionRetrieve, label.ResourceID(missing)))
	})

	It("Should return a zero response when the retrieve fails", func(ctx SpecContext) {
		fail := errors.New("retrieve failed")
		u := newUser(ctx)
		Expect(bind.Read(
			binder,
			func(context.Context, bind.Snapshot, labelQuery) ([]label.Label, error) {
				return []label.Label{{Name: "partial", Color: labelColor}}, fail
			},
		)(AuthedCtx(ctx, u), labelQuery{})).Error().To(MatchError(fail))
	})
})

var _ = Describe("Retrieve", func() {
	var (
		subject resource.ID
		server  *fmock.UnaryServer[namedQuery, []label.Label]
		client  *fmock.UnaryClient[namedQuery, []label.Label]
	)
	BeforeEach(func() {
		network := fmock.NewNetwork[namedQuery, []label.Label]()
		server = network.UnaryServer("")
		bind.Retrieve(binder, server, func(
			ctx context.Context,
			snap bind.Snapshot,
			q namedQuery,
		) ([]label.Label, error) {
			return retrieveLabels(ctx, snap, q.labelQuery)
		})
		client = network.UnaryClient()
		client.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			ctx.Set("Session", auth.Session{Subject: subject})
			return next(ctx)
		}))
	})

	It("Should bind a read that returns what the subject can retrieve", func(
		ctx SpecContext,
	) {
		labels := createLabels(ctx, 2)
		u := newUser(ctx)
		subject = u.ResourceID()
		grant(ctx, u, access.ActionRetrieve, labels[0].ResourceID())
		res := MustSucceed(client.Send(
			ctx,
			server.Address(),
			namedQuery{labelQuery{keys: labelKeys(labels[:1])}},
		))
		Expect(labelKeys(res)).To(Equal(labelKeys(labels[:1])))
		Expect(client.Send(
			ctx,
			server.Address(),
			namedQuery{labelQuery{keys: labelKeys(labels)}},
		)).Error().To(denied(u, access.ActionRetrieve, labels[1].ResourceID()))
	})
})

// heldQuery reads the API keys or sessions of holders.
type heldQuery struct{ holders []resource.ID }

var _ bind.Held = heldQuery{}

func (q heldQuery) Holders() []resource.ID { return q.holders }

var _ = Describe("Read of a Held request", func() {
	var held func(context.Context, heldQuery) (struct{}, error)
	BeforeEach(func() {
		held = bind.Read(
			binder,
			func(context.Context, bind.Snapshot, heldQuery) (struct{}, error) {
				return struct{}{}, nil
			},
		)
	})

	It("Should let a subject read its own records with no policy", func(
		ctx SpecContext,
	) {
		u := newUser(ctx)
		Expect(held(AuthedCtx(ctx, u), heldQuery{[]resource.ID{u.ResourceID()}})).
			Error().ToNot(HaveOccurred())
	})

	It("Should deny the records of another holder without retrieve", func(
		ctx SpecContext,
	) {
		u, other := newUser(ctx), newUser(ctx)
		Expect(held(
			AuthedCtx(ctx, u),
			heldQuery{[]resource.ID{u.ResourceID(), other.ResourceID()}},
		)).Error().To(denied(u, access.ActionRetrieve, other.ResourceID()))
	})

	It("Should let a subject with retrieve on another holder read its records", func(
		ctx SpecContext,
	) {
		u, other := newUser(ctx), newUser(ctx)
		grant(ctx, u, access.ActionRetrieve, other.ResourceID())
		Expect(held(AuthedCtx(ctx, u), heldQuery{[]resource.ID{other.ResourceID()}})).
			Error().ToNot(HaveOccurred())
	})
})

var _ = Describe("Snapshot", func() {
	It("Should report the number of the last commit that it reads", func(
		ctx SpecContext,
	) {
		var last uint64
		DeferCleanup(db.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
			last = c.Seq
		}))
		u := newUser(ctx)
		seq := MustSucceed(bind.Read(
			binder,
			func(_ context.Context, snap bind.Snapshot, _ labelQuery) (uint64, error) {
				return snap.Seq(), nil
			},
		)(AuthedCtx(ctx, u), labelQuery{}))
		Expect(seq).To(Equal(last))
		Expect(seq).ToNot(BeZero())
	})

	It("Should report whether the subject can retrieve a record", func(
		ctx SpecContext,
	) {
		labels := createLabels(ctx, 2)
		u := newUser(ctx)
		grant(ctx, u, access.ActionRetrieve, labels[0].ResourceID())
		var allowed []bool
		MustSucceed(bind.Read(
			binder,
			func(
				_ context.Context,
				snap bind.Snapshot,
				_ labelQuery,
			) (struct{}, error) {
				allowed = []bool{
					snap.Allowed(labels[0].ResourceID()),
					snap.Allowed(labels[1].ResourceID()),
				}
				return struct{}{}, nil
			},
		)(
			AuthedCtx(ctx, u),
			labelQuery{},
		))
		Expect(allowed).To(Equal([]bool{true, false}))
	})

	It("Should keep the records the subject can retrieve, a task config as its task",
		func(ctx SpecContext) {
			labels := createLabels(ctx, 2)
			taskKey := uuid.New().String()
			taskID := resource.ID{Type: resource.TypeTask, Key: taskKey}
			configID := resource.ID{
				Type: resource.Type(taskconfig.TableName("opc_read")),
				Key:  taskKey,
			}
			u := newUser(ctx)
			grant(ctx, u, access.ActionRetrieve, labels[0].ResourceID(), taskID)
			var visible []resource.ID
			MustSucceed(bind.Read(
				binder,
				func(
					_ context.Context,
					snap bind.Snapshot,
					_ labelQuery,
				) (struct{}, error) {
					visible = snap.Visible([]resource.ID{
						labels[0].ResourceID(),
						labels[1].ResourceID(),
						configID,
					})
					return struct{}{}, nil
				},
			)(
				AuthedCtx(ctx, u),
				labelQuery{},
			))
			Expect(visible).To(Equal([]resource.ID{labels[0].ResourceID(), taskID}))
		},
	)

	Describe("FillUses", func() {
		// fill returns the uses that FillUses gives each of labels for u.
		fill := func(
			ctx SpecContext,
			u user.User,
			labels []label.Label,
			usesOf func(
				context.Context, gorp.Snapshot, label.Key,
			) ([]resource.ID, error),
		) (map[label.Key][]resource.ID, error) {
			filled := make(map[label.Key][]resource.ID)
			_, err := bind.Read(
				binder,
				func(
					ctx context.Context,
					snap bind.Snapshot,
					_ labelQuery,
				) (struct{}, error) {
					return struct{}{}, bind.FillUses(
						ctx,
						snap,
						labels,
						usesOf,
						func(l *label.Label, uses []resource.ID) {
							filled[l.Key] = uses
						},
					)
				},
			)(AuthedCtx(ctx, u), labelQuery{})
			if err != nil {
				return nil, err
			}
			return filled, nil
		}

		It("Should give each entry the uses that the subject can retrieve", func(
			ctx SpecContext,
		) {
			labels := createLabels(ctx, 3)
			readable, hidden := labels[0].ResourceID(), labels[1].ResourceID()
			uses := map[label.Key][]resource.ID{
				labels[0].Key: {readable, hidden},
				labels[1].Key: {hidden},
			}
			u := newUser(ctx)
			grant(ctx, u, access.ActionRetrieve, readable)
			Expect(fill(ctx, u, labels, func(
				_ context.Context, _ gorp.Snapshot, key label.Key,
			) ([]resource.ID, error) {
				return uses[key], nil
			})).To(Equal(map[label.Key][]resource.ID{
				labels[0].Key: {readable},
				labels[1].Key: {},
				labels[2].Key: {},
			}))
		})

		It("Should return the error of a read of the uses", func(ctx SpecContext) {
			failure := errors.New("read failed")
			Expect(fill(ctx, newUser(ctx), createLabels(ctx, 1), func(
				context.Context, gorp.Snapshot, label.Key,
			) ([]resource.ID, error) {
				return nil, failure
			})).Error().To(MatchError(failure))
		})
	})

	It("Should deny the first record that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		labels := createLabels(ctx, 3)
		u := newUser(ctx)
		grant(ctx, u, access.ActionRetrieve, labels[0].ResourceID())
		var errs []error
		MustSucceed(bind.Read(
			binder,
			func(
				_ context.Context,
				snap bind.Snapshot,
				_ labelQuery,
			) (struct{}, error) {
				errs = []error{
					snap.Enforce(labels[0].ResourceID()),
					snap.Enforce(
						labels[0].ResourceID(),
						labels[1].ResourceID(),
						labels[2].ResourceID(),
					),
				}
				return struct{}{}, nil
			},
		)(AuthedCtx(ctx, u), labelQuery{}))
		Expect(errs[0]).ToNot(HaveOccurred())
		Expect(errs[1]).To(denied(u, access.ActionRetrieve, labels[1].ResourceID()))
	})
})

var _ = Describe("Keys", func() {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	DescribeTable("Should return the resource ID of each key the set selects", func(
		set *filter.Set[label.Key],
		expected []label.Key,
	) {
		Expect(bind.Keys(set, label.ResourceID)).To(Equal(
			lo.Map(expected, func(k label.Key, _ int) resource.ID {
				return label.ResourceID(k)
			}),
		))
	},
		Entry("an empty set", &filter.Set[label.Key]{}, []label.Key{}),
		Entry("eq", &filter.Set[label.Key]{Eq: &a}, []label.Key{a}),
		Entry("in", &filter.Set[label.Key]{In: []label.Key{b, c}}, []label.Key{b, c}),
		Entry(
			"eq and in",
			&filter.Set[label.Key]{Eq: &a, In: []label.Key{b, c}},
			[]label.Key{a, b, c},
		),
	)

	It("Should return no IDs for a nil set", func() {
		Expect(bind.Keys(nil, label.ResourceID)).To(BeNil())
	})
})

var labelColor = servicecolor.Ref{Variant: servicecolor.FixedRef{}}
