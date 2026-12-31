// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retention_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiretention "github.com/synnaxlabs/synnax/pkg/api/retention"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/retention/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const day = 24 * telem.Hour

var (
	allRules   = resource.ID{Type: resource.TypeRetentionRule}
	allSamples = resource.ID{Type: resource.TypeFramer}
)

func createFolder(ctx context.Context) resource.ID {
	GinkgoHelper()
	g := group.Group{
		Name:  channeltestutil.UniqueChannelName(),
		Scope: resource.TypeChannel,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Group.NewWriter(tx).Create(ctx, &g)
	})).To(Succeed())
	return g.ResourceID()
}

func createChannel(ctx context.Context) channel.Key {
	GinkgoHelper()
	ch := channel.Channel{
		Handle:     channeltestutil.UniqueChannelName(),
		DataType: telem.Float64T,
		Virtual:  true,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Channel.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch.Key()
}

func store(ctx context.Context, target resource.ID) retention.Rule {
	GinkgoHelper()
	r := retention.Rule{Target: &target, Keep: new(30 * day)}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Retention.NewWriter(tx).Create(ctx, &r)
	})).To(Succeed())
	return r
}

func rulesOf(ctx context.Context, targets ...resource.ID) []retention.Rule {
	GinkgoHelper()
	var rules []retention.Rule
	Expect(svc.Retention.NewRetrieve().
		Where(retention.MatchTargets(targets...)).
		Entries(&rules).
		Exec(ctx, db)).To(Succeed())
	return rules
}

func keepOneDay() []retention.Action {
	return []retention.Action{retention.NewSetAction(retention.SetPayload{
		Path:  []string{"keep"},
		Value: day,
	})}
}

var _ = Describe("Create", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) { u = CreateUser(ctx, db, svc) })
	createAs := func(
		ctx context.Context,
		target *resource.ID,
	) (apiretention.CreateResponse, error) {
		return create(ctx, apiretention.CreateRequest{
			Rules:       []retention.Rule{{Target: target, Keep: new(30 * day)}},
			DispatchKey: "dk-create",
		})
	}

	It("Should create the rule of a folder", func(ctx SpecContext) {
		folder := createFolder(ctx)
		grant(ctx, access.ActionCreate, u.ResourceID(), allRules)
		grant(ctx, access.ActionUpdate, u.ResourceID(), folder)
		grant(ctx, access.ActionDelete, u.ResourceID(), allSamples)
		rec := &Recorder[retention.Key, retention.Action]{}
		DeferCleanup(svc.Retention.Actions().OnChange(rec.Record))
		res := MustSucceed(createAs(AuthedCtx(ctx, u), &folder))
		Expect(res.Rules).To(Equal(rulesOf(ctx, folder)))
		Expect(res.Rules).To(HaveLen(1))
		frames := rec.Snapshot()
		Expect(frames).To(HaveLen(1))
		Expect(frames[0].DispatchKey).To(Equal("dk-create"))
	})

	It("Should create the rule of a channel whose samples alone the user can delete",
		func(ctx SpecContext) {
			key := createChannel(ctx)
			target := channel.ResourceID(key)
			grant(ctx, access.ActionCreate, u.ResourceID(), allRules)
			grant(ctx, access.ActionUpdate, u.ResourceID(), target)
			grant(ctx, access.ActionDelete, u.ResourceID(), resource.ID{
				Type: resource.TypeFramer, Key: key.String(),
			})
			MustSucceed(createAs(AuthedCtx(ctx, u), &target))
			Expect(rulesOf(ctx, target)).To(HaveLen(1))
		},
	)

	It("Should refuse a folder to a user who can delete the samples of one channel",
		func(ctx SpecContext) {
			folder := createFolder(ctx)
			grant(ctx, access.ActionCreate, u.ResourceID(), allRules)
			grant(ctx, access.ActionUpdate, u.ResourceID(), folder)
			grant(ctx, access.ActionDelete, u.ResourceID(), resource.ID{
				Type: resource.TypeFramer, Key: createChannel(ctx).String(),
			})
			Expect(createAs(AuthedCtx(ctx, u), &folder)).Error().
				To(Denied(u, access.ActionDelete, allSamples))
			Expect(rulesOf(ctx, folder)).To(BeEmpty())
		},
	)

	It("Should refuse the whole Core to a user who cannot delete every sample", func(
		ctx SpecContext,
	) {
		grant(ctx, access.ActionCreate, u.ResourceID(), allRules)
		Expect(createAs(AuthedCtx(ctx, u), nil)).Error().
			To(Denied(u, access.ActionDelete, allSamples))
	})

	It("Should refuse a user who cannot create rules", func(ctx SpecContext) {
		folder := createFolder(ctx)
		grant(ctx, access.ActionUpdate, u.ResourceID(), folder)
		grant(ctx, access.ActionDelete, u.ResourceID(), allSamples)
		Expect(createAs(AuthedCtx(ctx, u), &folder)).Error().
			To(MatchError(access.ErrDenied))
		Expect(rulesOf(ctx, folder)).To(BeEmpty())
	})

	It("Should return the same rule for a retry with the same key", func(
		ctx SpecContext,
	) {
		folder := createFolder(ctx)
		grant(ctx, access.ActionCreate, u.ResourceID(), allRules)
		grant(ctx, access.ActionRetrieve, u.ResourceID(), allRules)
		grant(ctx, access.ActionUpdate, u.ResourceID(), folder)
		grant(ctx, access.ActionDelete, u.ResourceID(), allSamples)
		keyed := KeyedCtx(AuthedCtx(ctx, u), uuid.New().String())
		first := MustSucceed(createAs(keyed, &folder))
		Expect(createAs(keyed, &folder)).To(Equal(first))
		Expect(rulesOf(ctx, folder)).To(HaveLen(1))
	})
})

var _ = Describe("Dispatch", func() {
	var (
		u user.User
		r retention.Rule
	)
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, svc)
		r = store(ctx, createFolder(ctx))
	})
	dispatchAs := func(
		ctx context.Context,
		key retention.Key,
		acts []retention.Action,
	) (struct{}, error) {
		return dispatch(AuthedCtx(ctx, u), apiretention.DispatchRequest{
			Key: key, DispatchKey: "dk", Actions: acts,
		})
	}

	It("Should change the rule", func(ctx SpecContext) {
		grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
		grant(ctx, access.ActionDelete, u.ResourceID(), allSamples)
		rec := &Recorder[retention.Key, retention.Action]{}
		DeferCleanup(svc.Retention.Actions().OnChange(rec.Record))
		Expect(dispatchAs(ctx, r.Key, keepOneDay())).Error().ToNot(HaveOccurred())
		Expect(rulesOf(ctx, *r.Target)).
			To(HaveExactElements(HaveField("Keep", new(day))))
		frames := rec.Snapshot()
		Expect(frames).To(HaveLen(1))
		Expect(frames[0].DispatchKey).To(Equal("dk"))
	})

	It("Should refuse a user who cannot delete the samples", func(ctx SpecContext) {
		grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
		Expect(dispatchAs(ctx, r.Key, keepOneDay())).Error().
			To(Denied(u, access.ActionDelete, allSamples))
		Expect(rulesOf(ctx, *r.Target)).To(Equal([]retention.Rule{r}))
	})

	It("Should refuse a user who cannot change the rule", func(ctx SpecContext) {
		grant(ctx, access.ActionDelete, u.ResourceID(), allSamples)
		Expect(dispatchAs(ctx, r.Key, keepOneDay())).Error().
			To(MatchError(access.ErrDenied))
		Expect(rulesOf(ctx, *r.Target)).To(Equal([]retention.Rule{r}))
	})

	It("Should refuse a rule that does not exist", func(ctx SpecContext) {
		grant(ctx, access.ActionDelete, u.ResourceID(), allSamples)
		Expect(dispatchAs(ctx, uuid.New(), keepOneDay())).Error().
			To(MatchError(query.ErrNotFound))
	})
})

var _ = Describe("Retrieve", func() {
	It("Should leave out the rules that the user cannot retrieve", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		granted := store(ctx, createFolder(ctx))
		store(ctx, createFolder(ctx))
		grant(ctx, access.ActionRetrieve, u.ResourceID(), granted.ResourceID())
		Expect(MustSucceed(retrieve(
			AuthedCtx(ctx, u), apiretention.RetrieveRequest{},
		)).Rules).To(Equal([]retention.Rule{granted}))
	})
})

var _ = Describe("Applied", func() {
	var (
		u      user.User
		ch     channel.Key
		stored retention.Rule
	)
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, svc)
		c := channel.Channel{
			Handle:     channeltestutil.UniqueChannelName(),
			DataType: telem.Float64T,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		ch = c.Key()
		stored = store(ctx, c.ResourceID())
	})
	appliedAs := func(
		ctx context.Context,
		keys ...channel.Key,
	) (apiretention.AppliedResponse, error) {
		return applied(AuthedCtx(ctx, u), apiretention.AppliedRequest{Keys: keys})
	}

	It("Should return the rule of a channel, and none that the user cannot retrieve",
		func(ctx SpecContext) {
			grant(ctx, access.ActionRetrieve, u.ResourceID(), channel.ResourceID(ch))
			Expect(MustSucceed(appliedAs(ctx, ch)).Applied).To(BeEmpty())
			grant(ctx, access.ActionRetrieve, u.ResourceID(), stored.ResourceID())
			Expect(MustSucceed(appliedAs(ctx, ch)).Applied).To(Equal([]runtime.Applied{
				{Rule: stored, Channels: channel.Keys{ch}},
			}))
		})

	It("Should refuse a channel that the user cannot retrieve", func(ctx SpecContext) {
		grant(ctx, access.ActionRetrieve, u.ResourceID(), allRules)
		Expect(appliedAs(ctx, ch)).Error().To(MatchError(access.ErrDenied))
	})
})

var _ = Describe("Delete", func() {
	It("Should delete the rule and ignore a key with no rule", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		r := store(ctx, createFolder(ctx))
		grant(ctx, access.ActionDelete, u.ResourceID(), r.ResourceID())
		grant(ctx, access.ActionUpdate, u.ResourceID(), *r.Target)
		grant(ctx, access.ActionDelete, u.ResourceID(), allSamples)
		MustSucceed(del(AuthedCtx(ctx, u), apiretention.DeleteRequest{
			Keys: []retention.Key{r.Key, uuid.New()},
		}))
		Expect(rulesOf(ctx, *r.Target)).To(BeEmpty())
	})

	It("Should delete the rule of a channel whose samples alone the user can delete",
		func(ctx SpecContext) {
			u := CreateUser(ctx, db, svc)
			r := store(ctx, channel.ResourceID(createChannel(ctx)))
			grant(ctx, access.ActionDelete, u.ResourceID(), r.ResourceID(), resource.ID{
				Type: resource.TypeFramer, Key: r.Target.Key,
			})
			grant(ctx, access.ActionUpdate, u.ResourceID(), *r.Target)
			MustSucceed(del(AuthedCtx(ctx, u), apiretention.DeleteRequest{
				Keys: []retention.Key{r.Key},
			}))
			Expect(rulesOf(ctx, *r.Target)).To(BeEmpty())
		},
	)

	It("Should refuse a user who cannot delete the samples", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		r := store(ctx, createFolder(ctx))
		grant(ctx, access.ActionDelete, u.ResourceID(), r.ResourceID())
		grant(ctx, access.ActionUpdate, u.ResourceID(), *r.Target)
		Expect(del(AuthedCtx(ctx, u), apiretention.DeleteRequest{
			Keys: []retention.Key{r.Key},
		})).Error().To(Denied(u, access.ActionDelete, allSamples))
		Expect(rulesOf(ctx, *r.Target)).To(Equal([]retention.Rule{r}))
	})

	It("Should refuse a user who cannot delete the rule", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		r := store(ctx, createFolder(ctx))
		grant(ctx, access.ActionUpdate, u.ResourceID(), *r.Target)
		grant(ctx, access.ActionDelete, u.ResourceID(), allSamples)
		Expect(del(AuthedCtx(ctx, u), apiretention.DeleteRequest{
			Keys: []retention.Key{r.Key},
		})).Error().To(Denied(u, access.ActionDelete, r.ResourceID()))
		Expect(rulesOf(ctx, *r.Target)).To(HaveLen(1))
	})
})

var _ = Describe("Preview", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) { u = CreateUser(ctx, db, svc) })
	previewAs := func(
		ctx context.Context,
		target *resource.ID,
	) (retention.Preview, error) {
		return apiSvc.Preview(ctx, apiretention.PreviewRequest{
			Rule: retention.Rule{Target: target, Keep: new(30 * day)},
		})
	}

	It("Should preview a rule and store nothing", func(ctx SpecContext) {
		folder := createFolder(ctx)
		grant(ctx, access.ActionDelete, u.ResourceID(), allSamples)
		before := telem.Now()
		preview := MustSucceed(previewAs(AuthedCtx(ctx, u), &folder))
		Expect(preview.Starts).To(BeNumerically("~", before.Add(day), telem.Minute))
		Expect(preview.Size).To(BeZero())
		Expect(rulesOf(ctx, folder)).To(BeEmpty())
	})

	It("Should need access to delete the samples of the target", func(ctx SpecContext) {
		var (
			ch     = channel.ResourceID(createChannel(ctx))
			folder = createFolder(ctx)
		)
		Expect(
			previewAs(AuthedCtx(ctx, u), &ch),
		).Error().
			To(MatchError(access.ErrDenied))
		grant(ctx, access.ActionDelete, u.ResourceID(), resource.ID{
			Type: resource.TypeFramer, Key: ch.Key,
		})
		MustSucceed(previewAs(AuthedCtx(ctx, u), &ch))
		for _, target := range []*resource.ID{&folder, nil} {
			Expect(previewAs(AuthedCtx(ctx, u), target)).Error().
				To(MatchError(access.ErrDenied))
		}
	})
})
