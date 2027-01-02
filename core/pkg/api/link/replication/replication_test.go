// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package replication_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apireplication "github.com/synnaxlabs/synnax/pkg/api/link/replication"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	allRules   = resource.ID{Type: resource.TypeReplicationRule}
	allSamples = resource.ID{Type: resource.TypeFramer}
)

func createLink(ctx context.Context, u user.User) link.Key {
	GinkgoHelper()
	l := link.Link{
		Name:   uuid.New().String(),
		Route:  link.Route{Variant: link.AnswerRoute{User: u.Key}},
		Secret: apiKey,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Link.NewWriter(tx).Create(ctx, &l)
	})).To(Succeed())
	return l.Key
}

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
		Name: channeltestutil.UniqueChannelName(), DataType: telem.Float64T,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Channel.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch.Key()
}

// newRule returns a rule for targets, or for everything without one.
func newRule(l link.Key, targets ...resource.ID) replication.Rule {
	return replication.Rule{
		Link: l, Everything: len(targets) == 0, Targets: targets,
		Samples: replication.Samples{Variant: replication.AllSamples{}},
	}
}

func store(ctx context.Context, l link.Key, target resource.ID) replication.Rule {
	GinkgoHelper()
	r := newRule(l, target)
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Replication.NewWriter(tx).Create(ctx, &r)
	})).To(Succeed())
	return r
}

// storeEmptied stores a rule that has lost its last target.
func storeEmptied(ctx context.Context, l link.Key) replication.Rule {
	GinkgoHelper()
	key := createChannel(ctx)
	r := store(ctx, l, channel.ResourceID(key))
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Channel.NewWriter(tx).Delete(ctx, key, false)
	})).To(Succeed())
	Expect(rulesOf(ctx, l)).To(HaveExactElements(HaveField("Targets", BeEmpty())))
	return r
}

func rulesOf(ctx context.Context, l link.Key) []replication.Rule {
	GinkgoHelper()
	var rules []replication.Rule
	Expect(svc.Replication.NewRetrieve().
		Where(replication.MatchLinks(l)).
		Entries(&rules).
		Exec(ctx, db)).To(Succeed())
	return rules
}

// samplesOf names the samples of the channel that target names.
func samplesOf(target resource.ID) resource.ID {
	return resource.ID{Type: resource.TypeFramer, Key: target.Key}
}

var _ = Describe("Service", func() {
	var (
		u      user.User
		line   link.Key
		folder resource.ID
	)
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, svc)
		line = createLink(ctx, u)
		folder = createFolder(ctx)
	})

	Describe("NewService", func() {
		DescribeTable("Should need each service",
			func(unset func(*apireplication.ServiceConfig), message string) {
				cfg := fullConfig()
				unset(&cfg)
				Expect(apireplication.NewService(cfg)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("replication", func(c *apireplication.ServiceConfig) {
				c.Replication = nil
			}, "replication: must be non-nil"),
			Entry("runtime", func(c *apireplication.ServiceConfig) {
				c.Runtime = nil
			}, "runtime: must be non-nil"),
			Entry("link", func(c *apireplication.ServiceConfig) {
				c.Link = nil
			}, "link: must be non-nil"),
			Entry("status", func(c *apireplication.ServiceConfig) {
				c.Status = nil
			}, "status: must be non-nil"),
			Entry("db", func(c *apireplication.ServiceConfig) {
				c.DB = nil
			}, "db: must be non-nil"),
			Entry("rbac", func(c *apireplication.ServiceConfig) {
				c.RBAC = nil
			}, "rbac: must be non-nil"),
		)

		It("Should let a later config override an earlier one", func() {
			full, empty := fullConfig(), apireplication.ServiceConfig{}
			Expect(empty.Override(full)).To(Equal(full))
			Expect(full.Override(empty)).To(Equal(full))
		})
	})

	Describe("Create", func() {
		createAs := func(
			ctx context.Context,
			targets ...resource.ID,
		) (apireplication.CreateResponse, error) {
			return create(ctx, apireplication.CreateRequest{
				Rules:       []replication.Rule{newRule(line, targets...)},
				DispatchKey: "dk-create",
			})
		}

		It("Should create a rule for a user who can only retrieve the link", func(
			ctx SpecContext,
		) {
			grant(ctx, access.ActionCreate, u.ResourceID(), allRules)
			grant(ctx, access.ActionRetrieve, u.ResourceID(),
				link.ResourceID(line), allSamples)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), folder)
			rec := &Recorder[replication.Key, replication.Action]{}
			DeferCleanup(svc.Replication.Actions().OnChange(rec.Record))
			res := MustSucceed(createAs(AuthedCtx(ctx, u), folder))
			Expect(res.Rules).To(HaveLen(1))
			Expect(res.Rules).To(Equal(rulesOf(ctx, line)))
			Expect(rec.Snapshot()).To(
				HaveExactElements(HaveField("DispatchKey", "dk-create")),
			)
		})

		It("Should refuse a user who cannot retrieve the link", func(ctx SpecContext) {
			grant(ctx, access.ActionCreate, u.ResourceID(), allRules)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), allSamples)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), folder)
			Expect(createAs(AuthedCtx(ctx, u), folder)).Error().
				To(Denied(u, access.ActionRetrieve, link.ResourceID(line)))
			Expect(rulesOf(ctx, line)).To(BeEmpty())
		})

		It("Should need the samples of a channel alone for its rule", func(
			ctx SpecContext,
		) {
			target := channel.ResourceID(createChannel(ctx))
			grant(ctx, access.ActionCreate, u.ResourceID(), allRules)
			grant(ctx, access.ActionRetrieve, u.ResourceID(),
				link.ResourceID(line), samplesOf(target))
			grant(ctx, access.ActionRetrieve, u.ResourceID(), target)
			MustSucceed(createAs(AuthedCtx(ctx, u), target))
			Expect(createAs(AuthedCtx(ctx, u), folder)).Error().
				To(Denied(u, access.ActionRetrieve, allSamples))
			Expect(createAs(AuthedCtx(ctx, u))).Error().
				To(Denied(u, access.ActionRetrieve, allSamples))
			Expect(rulesOf(ctx, line)).To(HaveLen(1))
		})

		It("Should need the samples of each channel that a rule names", func(
			ctx SpecContext,
		) {
			first := channel.ResourceID(createChannel(ctx))
			second := channel.ResourceID(createChannel(ctx))
			grant(ctx, access.ActionCreate, u.ResourceID(), allRules)
			grant(ctx, access.ActionRetrieve, u.ResourceID(),
				link.ResourceID(line), first, second, samplesOf(first))
			Expect(createAs(AuthedCtx(ctx, u), first, second)).Error().
				To(Denied(u, access.ActionRetrieve, samplesOf(second)))
			grant(ctx, access.ActionRetrieve, u.ResourceID(), samplesOf(second))
			MustSucceed(createAs(AuthedCtx(ctx, u), first, second))
		})

		It("Should refuse a user who cannot retrieve a target", func(ctx SpecContext) {
			grant(ctx, access.ActionCreate, u.ResourceID(), allRules)
			grant(ctx, access.ActionRetrieve, u.ResourceID(),
				link.ResourceID(line), allSamples)
			Expect(createAs(AuthedCtx(ctx, u), folder)).Error().
				To(Denied(u, access.ActionRetrieve, folder))
			Expect(rulesOf(ctx, line)).To(BeEmpty())
		})

		It("Should return the same rule for a retry with the same key", func(
			ctx SpecContext,
		) {
			grant(ctx, access.ActionCreate, u.ResourceID(), allRules)
			grant(ctx, access.ActionRetrieve, u.ResourceID(),
				link.ResourceID(line), allSamples, allRules)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), folder)
			keyed := KeyedCtx(AuthedCtx(ctx, u), uuid.New().String())
			first := MustSucceed(createAs(keyed, folder))
			Expect(createAs(keyed, folder)).To(Equal(first))
			Expect(rulesOf(ctx, line)).To(HaveLen(1))
		})
	})

	Describe("Dispatch", func() {
		leaveOut := func(part resource.ID) []replication.Action {
			return []replication.Action{replication.NewSetAction(
				replication.SetPayload{
					Path: []string{"except"}, Value: []resource.ID{part},
				},
			)}
		}

		It("Should change the rule", func(ctx SpecContext) {
			r := store(ctx, line, folder)
			grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
			grant(ctx, access.ActionRetrieve, u.ResourceID(), allSamples)
			MustSucceed(dispatch(AuthedCtx(ctx, u), apireplication.DispatchRequest{
				Key: r.Key,
				Actions: []replication.Action{replication.NewSetAction(
					replication.SetPayload{
						Path: []string{"samples"},
						Value: replication.Samples{Variant: replication.ReducedSamples{
							Every: 10, Aggregation: telem.AggregationAverage,
						}},
					},
				)},
			}))
			Expect(rulesOf(ctx, line)).To(HaveExactElements(HaveField(
				"Samples.Variant",
				replication.ReducedSamples{
					Every: 10, Aggregation: telem.AggregationAverage,
				},
			)))
		})

		It("Should refuse a user who cannot retrieve the samples", func(
			ctx SpecContext,
		) {
			r := store(ctx, line, folder)
			grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
			Expect(dispatch(AuthedCtx(ctx, u), apireplication.DispatchRequest{
				Key: r.Key, Actions: leaveOut(folder),
			})).Error().To(Denied(u, access.ActionRetrieve, allSamples))
			Expect(rulesOf(ctx, line)).To(Equal([]replication.Rule{r}))
		})

		It("Should refuse a change to samples that the user cannot retrieve", func(
			ctx SpecContext,
		) {
			target := channel.ResourceID(createChannel(ctx))
			r := store(ctx, line, target)
			grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
			grant(ctx, access.ActionRetrieve, u.ResourceID(),
				target, folder, samplesOf(target))
			for path, value := range map[string]any{
				"targets": []resource.ID{target, folder}, "everything": true,
			} {
				Expect(dispatch(AuthedCtx(ctx, u), apireplication.DispatchRequest{
					Key: r.Key,
					Actions: []replication.Action{replication.NewSetAction(
						replication.SetPayload{Path: []string{path}, Value: value},
					)},
				})).Error().To(Denied(u, access.ActionRetrieve, allSamples))
			}
			Expect(rulesOf(ctx, line)).To(Equal([]replication.Rule{r}))
		})

		It("Should refuse a change of a rule for samples that the user cannot retrieve",
			func(ctx SpecContext) {
				r := store(ctx, line, folder)
				target := channel.ResourceID(createChannel(ctx))
				grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
				grant(ctx, access.ActionRetrieve, u.ResourceID(),
					target, samplesOf(target))
				Expect(dispatch(AuthedCtx(ctx, u), apireplication.DispatchRequest{
					Key: r.Key,
					Actions: []replication.Action{replication.NewSetAction(
						replication.SetPayload{
							Path: []string{"targets"}, Value: []resource.ID{target},
						},
					)},
				})).Error().To(Denied(u, access.ActionRetrieve, allSamples))
				Expect(rulesOf(ctx, line)).To(Equal([]replication.Rule{r}))
			},
		)

		It("Should need update on a rule that has lost its last target", func(
			ctx SpecContext,
		) {
			r := storeEmptied(ctx, line)
			Expect(dispatch(AuthedCtx(ctx, u), apireplication.DispatchRequest{
				Key: r.Key,
				Actions: []replication.Action{replication.NewSetAction(
					replication.SetPayload{
						Path: []string{"samples"},
						Value: replication.Samples{Variant: replication.ReducedSamples{
							Every: 10, Aggregation: telem.AggregationAverage,
						}},
					},
				)},
			})).Error().To(Denied(u, access.ActionUpdate, r.ResourceID()))
			Expect(rulesOf(ctx, line)).
				To(HaveExactElements(HaveField("Samples", r.Samples)))
		})

		DescribeTable(
			"Should refuse a user who cannot retrieve the samples that a rule gets "+
				"after it lost its last target",
			func(ctx SpecContext, path string, isAll bool) {
				r := storeEmptied(ctx, line)
				target := channel.ResourceID(createChannel(ctx))
				grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
				grant(ctx, access.ActionRetrieve, u.ResourceID(), target)
				var (
					value  any = []resource.ID{target}
					denied     = samplesOf(target)
				)
				if isAll {
					value, denied = true, allSamples
				}
				Expect(dispatch(AuthedCtx(ctx, u), apireplication.DispatchRequest{
					Key: r.Key,
					Actions: []replication.Action{replication.NewSetAction(
						replication.SetPayload{Path: []string{path}, Value: value},
					)},
				})).Error().To(Denied(u, access.ActionRetrieve, denied))
				Expect(rulesOf(ctx, line)).To(HaveExactElements(SatisfyAll(
					HaveField("Targets", BeEmpty()), HaveField("Everything", BeFalse()),
				)))
			},
			Entry("with a channel", "targets", false),
			Entry("with everything", "everything", true),
		)

		It("Should refuse a rule that does not exist", func(ctx SpecContext) {
			Expect(dispatch(AuthedCtx(ctx, u), apireplication.DispatchRequest{
				Key: uuid.New(), Actions: leaveOut(folder),
			})).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Retrieve", func() {
		It("Should leave out the rules that the user cannot retrieve", func(
			ctx SpecContext,
		) {
			granted := store(ctx, line, folder)
			store(ctx, line, createFolder(ctx))
			grant(ctx, access.ActionRetrieve, u.ResourceID(), granted.ResourceID())
			Expect(MustSucceed(retrieve(
				AuthedCtx(ctx, u), apireplication.RetrieveRequest{},
			)).Rules).To(Equal([]replication.Rule{granted}))
		})

		It("Should refuse a rule by key that the user cannot retrieve", func(
			ctx SpecContext,
		) {
			r := store(ctx, line, folder)
			Expect(retrieve(AuthedCtx(ctx, u), apireplication.RetrieveRequest{
				Where: &replication.Where{
					Key: &filter.Set[replication.Key]{Eq: &r.Key},
				},
			})).Error().To(Denied(u, access.ActionRetrieve, r.ResourceID()))
		})
	})

	Describe("Applied", func() {
		It("Should answer for the links and rules that the user can retrieve", func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx)
			r := store(ctx, line, channel.ResourceID(ch))
			createLink(ctx, CreateUser(ctx, db, svc))
			appliedAs := func() []replication.Applied {
				GinkgoHelper()
				return MustSucceed(applied(
					AuthedCtx(ctx, u),
					apireplication.AppliedRequest{Keys: channel.Keys{ch}},
				)).Applied
			}
			grant(ctx, access.ActionRetrieve, u.ResourceID(), channel.ResourceID(ch))
			Expect(appliedAs()).To(BeEmpty())
			grant(ctx, access.ActionRetrieve, u.ResourceID(), link.ResourceID(line))
			Expect(appliedAs()).To(BeEmpty())
			grant(ctx, access.ActionRetrieve, u.ResourceID(), r.ResourceID())
			Expect(appliedAs()).To(Equal([]replication.Applied{{
				Channel: ch, Link: line, Outcome: replication.Outcome{
					Variant: replication.CopiedOutcome{Rule: r.Key},
				},
			}}))
		})

		It("Should refuse a channel that the user cannot retrieve", func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx)
			Expect(applied(
				AuthedCtx(ctx, u),
				apireplication.AppliedRequest{Keys: channel.Keys{ch}},
			)).Error().To(Denied(u, access.ActionRetrieve, channel.ResourceID(ch)))
		})
	})

	Describe("Delete", func() {
		It("Should delete the rule and ignore a key with no rule", func(
			ctx SpecContext,
		) {
			r := store(ctx, line, folder)
			grant(ctx, access.ActionDelete, u.ResourceID(), r.ResourceID())
			grant(ctx, access.ActionRetrieve, u.ResourceID(), allSamples)
			MustSucceed(del(AuthedCtx(ctx, u), apireplication.DeleteRequest{
				Keys: []replication.Key{r.Key, uuid.New()},
			}))
			Expect(rulesOf(ctx, line)).To(BeEmpty())
		})

		It("Should need delete on a rule that has lost its last target", func(
			ctx SpecContext,
		) {
			r := storeEmptied(ctx, line)
			Expect(del(AuthedCtx(ctx, u), apireplication.DeleteRequest{
				Keys: []replication.Key{r.Key},
			})).Error().To(Denied(u, access.ActionDelete, r.ResourceID()))
			Expect(rulesOf(ctx, line)).To(HaveLen(1))
		})

		It("Should need no samples for a rule that has lost its last target", func(
			ctx SpecContext,
		) {
			r := storeEmptied(ctx, line)
			grant(ctx, access.ActionDelete, u.ResourceID(), r.ResourceID())
			MustSucceed(del(AuthedCtx(ctx, u), apireplication.DeleteRequest{
				Keys: []replication.Key{r.Key},
			}))
			Expect(rulesOf(ctx, line)).To(BeEmpty())
		})

		It("Should refuse a user who cannot retrieve the samples", func(
			ctx SpecContext,
		) {
			r := store(ctx, line, folder)
			grant(ctx, access.ActionDelete, u.ResourceID(), r.ResourceID())
			Expect(del(AuthedCtx(ctx, u), apireplication.DeleteRequest{
				Keys: []replication.Key{r.Key},
			})).Error().To(Denied(u, access.ActionRetrieve, allSamples))
			Expect(rulesOf(ctx, line)).To(HaveLen(1))
		})
	})

	Describe("Preview", func() {
		It("Should answer and store nothing", func(ctx SpecContext) {
			target := channel.ResourceID(createChannel(ctx))
			grant(ctx, access.ActionRetrieve, u.ResourceID(),
				link.ResourceID(line), samplesOf(target))
			p := MustSucceed(apiSvc.Preview(
				AuthedCtx(ctx, u),
				apireplication.PreviewRequest{Rule: newRule(line, target)},
			))
			Expect(p.Changes).To(Equal([]replication.Change{{Channels: 1}}))
			Expect(p.Size).To(BeZero())
			Expect(p.Oldest).To(BeNil())
			Expect(rulesOf(ctx, line)).To(BeEmpty())
		})

		It("Should need the link and the samples", func(ctx SpecContext) {
			req := apireplication.PreviewRequest{Rule: newRule(line)}
			Expect(apiSvc.Preview(AuthedCtx(ctx, u), req)).Error().
				To(Denied(u, access.ActionRetrieve, link.ResourceID(line)))
			grant(ctx, access.ActionRetrieve, u.ResourceID(), link.ResourceID(line))
			Expect(apiSvc.Preview(AuthedCtx(ctx, u), req)).Error().
				To(Denied(u, access.ActionRetrieve, allSamples))
		})
	})

	Describe("Destinations", func() {
		BeforeEach(func(ctx SpecContext) {
			grant(ctx, access.ActionRetrieve, u.ResourceID(),
				link.ResourceID(line), replication.DestinationID(line))
		})
		retrieveAs := func(
			ctx context.Context,
			req apireplication.RetrieveDestinationsRequest,
		) []replication.Destination {
			GinkgoHelper()
			return MustSucceed(
				retrieveDestinations(AuthedCtx(ctx, u), req),
			).Destinations
		}

		It("Should give the defaults for a link with nothing set", func(
			ctx SpecContext,
		) {
			createLink(ctx, CreateUser(ctx, db, svc))
			Expect(retrieveAs(ctx, apireplication.RetrieveDestinationsRequest{})).
				To(Equal([]replication.Destination{{Link: line}}))
		})

		It("Should give what a user set who can only retrieve the link", func(
			ctx SpecContext,
		) {
			d := replication.Destination{
				Link: line, From: 5 * telem.SecondTS, KeepDeleted: true,
			}
			req := apireplication.SetDestinationRequest{Destination: d}
			Expect(setDestination(AuthedCtx(ctx, u), req)).Error().To(Denied(
				u, access.ActionCreate, replication.DestinationID(line),
			))
			grant(ctx, access.ActionCreate, u.ResourceID(),
				replication.DestinationID(line))
			MustSucceed(setDestination(AuthedCtx(ctx, u), req))
			Expect(retrieveAs(ctx, apireplication.RetrieveDestinationsRequest{
				Links: []link.Key{line},
			})).To(Equal([]replication.Destination{d}))
		})

		It("Should refuse to set it for a user who cannot retrieve the samples that "+
			"the rules of the link copy", func(ctx SpecContext) {
			target := channel.ResourceID(createChannel(ctx))
			store(ctx, line, target)
			d := replication.Destination{Link: line, From: 5 * telem.SecondTS}
			req := apireplication.SetDestinationRequest{Destination: d}
			grant(ctx, access.ActionCreate, u.ResourceID(),
				replication.DestinationID(line))
			Expect(setDestination(AuthedCtx(ctx, u), req)).Error().
				To(Denied(u, access.ActionRetrieve, samplesOf(target)))
			grant(ctx, access.ActionRetrieve, u.ResourceID(), samplesOf(target))
			MustSucceed(setDestination(AuthedCtx(ctx, u), req))
		})

		It("Should find each link that leads to a Core", func(ctx SpecContext) {
			cluster := uuid.New()
			req := apireplication.RetrieveDestinationsRequest{Cluster: &cluster}
			Expect(retrieveAs(ctx, req)).To(BeEmpty())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, &link.Status{
					Owner:   new(link.ResourceID(line)),
					Name:    "Core A",
					Time:    telem.Now(),
					Variant: status.VariantSuccess,
					Message: "Connected",
					Details: link.StatusDetails{
						Link: line, State: link.StateConnected, Cluster: &cluster,
					},
				})
			})).To(Succeed())
			Expect(retrieveAs(ctx, req)).
				To(Equal([]replication.Destination{{Link: line}}))
		})

		It("Should refuse a link that the user cannot retrieve", func(
			ctx SpecContext,
		) {
			hidden := createLink(ctx, CreateUser(ctx, db, svc))
			Expect(retrieveDestinations(
				AuthedCtx(ctx, u),
				apireplication.RetrieveDestinationsRequest{Links: []link.Key{hidden}},
			)).Error().To(Denied(u, access.ActionRetrieve, link.ResourceID(hidden)))
		})
	})

	Describe("CopyAgain", func() {
		It("Should need update on the destination", func(ctx SpecContext) {
			req := apireplication.CopyAgainRequest{Link: line}
			Expect(apiSvc.CopyAgain(AuthedCtx(ctx, u), req)).Error().To(Denied(
				u, access.ActionUpdate, replication.DestinationID(line),
			))
			grant(ctx, access.ActionUpdate, u.ResourceID(),
				replication.DestinationID(line))
			Expect(apiSvc.CopyAgain(AuthedCtx(ctx, u), req)).Error().
				To(MatchError(link.ErrDown))
		})
	})

	Describe("ReadBack", func() {
		It("Should need update on the destination", func(ctx SpecContext) {
			req := apireplication.ReadBackRequest{
				Link: line, TimeRange: &telem.TimeRange{Start: 1, End: 2},
			}
			Expect(apiSvc.ReadBack(AuthedCtx(ctx, u), req)).Error().To(Denied(
				u, access.ActionUpdate, replication.DestinationID(line),
			))
			grant(ctx, access.ActionUpdate, u.ResourceID(),
				replication.DestinationID(line))
			Expect(apiSvc.ReadBack(AuthedCtx(ctx, u), req)).Error().
				To(MatchError(link.ErrDown))
		})
	})

	Describe("StopReadBack", func() {
		It("Should need update on the destination", func(ctx SpecContext) {
			req := apireplication.StopReadBackRequest{Link: line}
			Expect(apiSvc.StopReadBack(AuthedCtx(ctx, u), req)).Error().To(Denied(
				u, access.ActionUpdate, replication.DestinationID(line),
			))
			grant(ctx, access.ActionUpdate, u.ResourceID(),
				replication.DestinationID(line))
			MustSucceed(apiSvc.StopReadBack(AuthedCtx(ctx, u), req))
		})
	})
})
