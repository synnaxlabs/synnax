// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resource_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

func resourcesOf(matches []resource.Match) []resource.Resource {
	return lo.Map(matches, func(m resource.Match, _ int) resource.Resource {
		return m.Resource
	})
}

var _ = Describe("Service", func() {
	var (
		db       *gorp.DB
		channels fixture[*channelEntry]
		racks    fixture[*rackEntry]
		svc      *resource.Service
	)
	all := func(resource.ID) bool { return true }
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		channels = openFixture[*channelEntry](ctx, db, resource.TypeChannel)
		racks = openFixture[*rackEntry](ctx, db, resource.TypeRack)
		svc = MustSucceed(resource.NewService(resource.ServiceConfig{
			Providers: map[resource.Type]resource.Provider{
				resource.TypeChannel: channels.provider,
				resource.TypeRack:    racks.provider,
			},
		}))
		channels.create(
			ctx,
			db,
			&channelEntry{Key: "1", Name: "pump pressure"},
			&channelEntry{Key: "2", Name: "pump"},
			&channelEntry{Key: "3", Name: "valve"},
		)
		racks.create(
			ctx,
			db,
			&rackEntry{Key: "1", Name: "pump"},
			&rackEntry{Key: "2", Name: "pump station rack"},
		)
	})

	// readsChannel is a Denial in which rack "1" reads channel "1".
	readsChannel := func(
		_ context.Context,
		_ gorp.Snapshot,
		ids []resource.ID,
		allowed func(resource.ID) bool,
	) error {
		for _, id := range ids {
			if !allowed(id) {
				return resource.DeniedError{ID: id, Refused: id}
			}
			if id == racks.id("1") && !allowed(channels.id("1")) {
				return resource.DeniedError{ID: id, Refused: channels.id("1")}
			}
		}
		return nil
	}
	var denied *resource.Service
	BeforeEach(func() {
		denied = MustSucceed(resource.NewService(resource.ServiceConfig{
			Providers: map[resource.Type]resource.Provider{
				resource.TypeChannel: channels.provider,
				resource.TypeRack:    racks.provider,
			},
			Denied: map[resource.Type]resource.Denial{
				resource.TypeRack: readsChannel,
			},
		}))
	})

	Describe("NewService", func() {
		It("Should require providers", func() {
			Expect(resource.NewService(resource.ServiceConfig{})).Error().
				To(MatchError(ContainSubstring("providers: must be non-nil")))
		})

		It("Should refuse a nil Provider", func() {
			Expect(resource.NewService(resource.ServiceConfig{
				Providers: map[resource.Type]resource.Provider{
					resource.TypeChannel: nil,
				},
			})).Error().
				To(MatchError(ContainSubstring("providers.channel: must be non-nil")))
		})

		It("Should refuse a Denial of a type with no Provider", func() {
			Expect(resource.NewService(resource.ServiceConfig{
				Providers: map[resource.Type]resource.Provider{
					resource.TypeChannel: channels.provider,
				},
				Denied: map[resource.Type]resource.Denial{
					resource.TypeRack: func(
						context.Context,
						gorp.Snapshot,
						[]resource.ID,
						func(resource.ID) bool,
					) error {
						return nil
					},
				},
			})).Error().To(MatchError(
				ContainSubstring(`denied.rack: no provider for type "rack"`),
			))
		})

		It("Should refuse a nil Denial", func() {
			Expect(resource.NewService(resource.ServiceConfig{
				Providers: map[resource.Type]resource.Provider{
					resource.TypeChannel: channels.provider,
				},
				Denied: map[resource.Type]resource.Denial{resource.TypeChannel: nil},
			})).Error().To(MatchError(ContainSubstring("denied.channel: must be non-nil")))
		})
	})

	Describe("Provides", func() {
		It("Should report whether a type has a Provider", func() {
			Expect(svc.Provides(resource.TypeChannel)).To(BeTrue())
			Expect(svc.Provides(resource.TypeTask)).To(BeFalse())
		})
	})

	Describe("Search", func() {
		It("Should rank equal names of two types alike, and closer names lower",
			func(ctx SpecContext) {
				res := MustSucceed(
					svc.Search(ctx, db, resource.SearchQuery{Term: "pump"}),
				)
				Expect(res).To(HaveLen(4))
				Expect(res[0].Rank).To(Equal(res[1].Rank))
				Expect(res[1].Rank).To(BeNumerically("<", res[2].Rank))
				Expect(res[2].Rank).To(BeNumerically("<", res[3].Rank))
				Expect(res).To(HaveEach(HaveField("Partial", BeFalse())))
			},
		)

		It("Should mark each match that lacks a word of the term partial",
			func(ctx SpecContext) {
				res := MustSucceed(svc.Search(ctx, db, resource.SearchQuery{
					Term: "valve pump",
				}))
				Expect(res).ToNot(BeEmpty())
				Expect(res).To(HaveEach(HaveField("Partial", BeTrue())))
			},
		)

		It("Should not mark a match partial that has every word with its description",
			func(ctx SpecContext) {
				channels.create(ctx, db, &channelEntry{
					Key: "4", Name: "PT-1", Description: "pump valve",
				})
				res := MustSucceed(svc.Search(ctx, db, resource.SearchQuery{
					Term: "valve pump",
				}))
				Expect(len(res)).To(BeNumerically(">", 1))
				for _, m := range res {
					Expect(m.Partial).To(Equal(m.ID != channels.id("4")), m.Name)
				}
			},
		)

		It("Should give no rank for an empty term", func(ctx SpecContext) {
			res := MustSucceed(svc.Search(ctx, db, resource.SearchQuery{}))
			Expect(res).ToNot(BeEmpty())
			Expect(res).To(HaveEach(And(
				HaveField("Rank", BeZero()), HaveField("Partial", BeFalse()),
			)))
		})

		It("Should merge the matches of every type, closest match first",
			func(ctx SpecContext) {
				Expect(resourcesOf(MustSucceed(svc.Search(ctx, db, resource.SearchQuery{
					Term: "pump",
				})))).To(Equal([]resource.Resource{
					{ID: channels.id("2"), Name: "pump"},
					{ID: racks.id("1"), Name: "pump"},
					{ID: channels.id("1"), Name: "pump pressure"},
					{ID: racks.id("2"), Name: "pump station rack"},
				}))
			},
		)

		It("Should search only the given types", func(ctx SpecContext) {
			Expect(resourcesOf(MustSucceed(svc.Search(ctx, db, resource.SearchQuery{
				Term:  "pump",
				Types: []resource.Type{resource.TypeRack},
			})))).To(Equal([]resource.Resource{
				{ID: racks.id("1"), Name: "pump"},
				{ID: racks.id("2"), Name: "pump station rack"},
			}))
		})

		It("Should keep the closest merged matches within the limit",
			func(ctx SpecContext) {
				Expect(resourcesOf(MustSucceed(svc.Search(ctx, db, resource.SearchQuery{
					Term:  "pump",
					Limit: 2,
				})))).To(Equal([]resource.Resource{
					{ID: channels.id("2"), Name: "pump"},
					{ID: racks.id("1"), Name: "pump"},
				}))
			},
		)

		It("Should fill the page with the matches that Except keeps",
			func(ctx SpecContext) {
				Expect(resourcesOf(MustSucceed(svc.Search(ctx, db, resource.SearchQuery{
					Term:   "pump",
					Limit:  2,
					Except: func(id resource.ID) bool { return id.Type == resource.TypeRack },
				})))).To(Equal([]resource.Resource{
					{ID: channels.id("2"), Name: "pump"},
					{ID: channels.id("1"), Name: "pump pressure"},
				}))
			},
		)

		Describe("Empty term", func() {
			It("Should list the resources of every type in order of type",
				func(ctx SpecContext) {
					Expect(
						resourcesOf(
							MustSucceed(svc.Search(ctx, db, resource.SearchQuery{})),
						),
					).
						To(Equal([]resource.Resource{
							{ID: channels.id("1"), Name: "pump pressure"},
							{ID: channels.id("2"), Name: "pump"},
							{ID: channels.id("3"), Name: "valve"},
							{ID: racks.id("1"), Name: "pump"},
							{ID: racks.id("2"), Name: "pump station rack"},
						}))
				},
			)

			It("Should list only the given types", func(ctx SpecContext) {
				Expect(resourcesOf(MustSucceed(svc.Search(ctx, db, resource.SearchQuery{
					Types: []resource.Type{resource.TypeRack},
				})))).To(Equal([]resource.Resource{
					{ID: racks.id("1"), Name: "pump"},
					{ID: racks.id("2"), Name: "pump station rack"},
				}))
			})

			It("Should fill the limit across types", func(ctx SpecContext) {
				Expect(resourcesOf(MustSucceed(svc.Search(ctx, db, resource.SearchQuery{
					Limit: 4,
				})))).To(Equal([]resource.Resource{
					{ID: channels.id("1"), Name: "pump pressure"},
					{ID: channels.id("2"), Name: "pump"},
					{ID: channels.id("3"), Name: "valve"},
					{ID: racks.id("1"), Name: "pump"},
				}))
			})

			It("Should fill the page with the resources that Except keeps",
				func(ctx SpecContext) {
					Expect(
						resourcesOf(
							MustSucceed(svc.Search(ctx, db, resource.SearchQuery{
								Limit:  3,
								Except: func(id resource.ID) bool { return id == channels.id("2") },
							})),
						),
					).To(Equal([]resource.Resource{
						{ID: channels.id("1"), Name: "pump pressure"},
						{ID: channels.id("3"), Name: "valve"},
						{ID: racks.id("1"), Name: "pump"},
					}))
				},
			)

			It("Should read the changes staged against the transaction",
				func(ctx SpecContext) {
					tx := db.OpenTx()
					defer func() { Expect(tx.Close()).To(Succeed()) }()
					racks.create(ctx, tx, &rackEntry{Key: "3", Name: "staged"})
					Expect(
						resourcesOf(
							MustSucceed(svc.Search(ctx, tx, resource.SearchQuery{
								Types: []resource.Type{resource.TypeRack},
							})),
						),
					).To(ContainElement(resource.Resource{
						ID:   racks.id("3"),
						Name: "staged",
					}))
				},
			)
		})

		It("Should read the changes staged against the transaction",
			func(ctx SpecContext) {
				tx := db.OpenTx()
				defer func() { Expect(tx.Close()).To(Succeed()) }()
				channels.create(ctx, tx, &channelEntry{Key: "4", Name: "staged"})
				Expect(resourcesOf(MustSucceed(svc.Search(ctx, tx, resource.SearchQuery{
					Term: "staged",
				})))).To(Equal([]resource.Resource{
					{ID: channels.id("4"), Name: "staged"},
				}))
			},
		)

		It("Should refuse a type with no Provider", func(ctx SpecContext) {
			Expect(svc.Search(ctx, db, resource.SearchQuery{
				Term:  "pump",
				Types: []resource.Type{resource.TypeChannel, "turbine"},
			})).Error().To(MatchError(`types: unknown resource type "turbine"`))
		})

		It("Should refuse a negative limit", func(ctx SpecContext) {
			Expect(svc.Search(ctx, db, resource.SearchQuery{
				Term:  "pump",
				Limit: -1,
			})).Error().To(MatchError("limit: must be greater than or equal to 0"))
		})

		It("Should refuse a limit past its bound", func(ctx SpecContext) {
			Expect(svc.Search(ctx, db, resource.SearchQuery{
				Limit: 1001,
			})).Error().To(MatchError("limit: must be less than or equal to 1000"))
		})

		It("Should panic when a Provider returns an ID of a type with no Provider",
			func(ctx SpecContext) {
				svc := MustSucceed(resource.NewService(resource.ServiceConfig{
					Providers: map[resource.Type]resource.Provider{
						resource.TypeChannel: channels.providerOf(resource.TypeUser),
					},
				}))
				Expect(func() {
					MustSucceed(
						svc.Search(ctx, db, resource.SearchQuery{Term: "pump"}),
					)
				}).To(PanicWith(ContainSubstring("no provider for type user")))
			},
		)
	})

	Describe("Placed", func() {
		It("Should return every record of the type", func(ctx SpecContext) {
			Expect(MustSucceed(svc.Placed(ctx, db, resource.TypeRack))).To(ConsistOf(
				resource.Placed{ID: racks.id("1"), Name: "pump"},
				resource.Placed{ID: racks.id("2"), Name: "pump station rack"},
			))
		})

		It("Should refuse a type with no Provider", func(ctx SpecContext) {
			Expect(svc.Placed(ctx, db, resource.TypeLog)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`unknown resource type "log"`)),
			))
		})
	})

	Describe("Retrieve", func() {
		It(
			"Should return the resources in the order of the IDs",
			func(ctx SpecContext) {
				Expect(MustSucceed(svc.Retrieve(
					ctx,
					db,
					all,
					racks.id("2"),
					channels.id("3"),
					racks.id("1"),
				))).To(Equal([]resource.Resource{
					{ID: racks.id("2"), Name: "pump station rack"},
					{ID: channels.id("3"), Name: "valve"},
					{ID: racks.id("1"), Name: "pump"},
				}))
			},
		)

		It("Should retrieve and search resources through a snapshot", func(
			ctx SpecContext,
		) {
			var (
				retrieved []resource.Resource
				found     []resource.Match
			)
			Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
				if retrieved, err = svc.Retrieve(
					ctx,
					snap,
					all,
					racks.id("1"),
				); err != nil {
					return err
				}
				found, err = svc.Search(ctx, snap, resource.SearchQuery{
					Term:  "pump",
					Types: []resource.Type{resource.TypeRack},
				})
				return err
			})).To(Succeed())
			Expect(retrieved).To(Equal([]resource.Resource{
				{ID: racks.id("1"), Name: "pump"},
			}))
			Expect(resourcesOf(found)).To(Equal([]resource.Resource{
				{ID: racks.id("1"), Name: "pump"},
				{ID: racks.id("2"), Name: "pump station rack"},
			}))
		})

		It("Should return each resource once", func(ctx SpecContext) {
			Expect(MustSucceed(svc.Retrieve(
				ctx,
				db,
				all,
				channels.id("3"),
				channels.id("3"),
			))).To(Equal([]resource.Resource{{ID: channels.id("3"), Name: "valve"}}))
		})

		It("Should leave out an ID that names no resource", func(ctx SpecContext) {
			Expect(MustSucceed(svc.Retrieve(
				ctx,
				db,
				all,
				channels.id("99"),
				racks.id("1"),
			))).To(Equal([]resource.Resource{{ID: racks.id("1"), Name: "pump"}}))
		})

		It("Should refuse an ID that allowed refuses", func(ctx SpecContext) {
			Expect(svc.Retrieve(
				ctx,
				db,
				func(id resource.ID) bool { return id != racks.id("1") },
				channels.id("3"),
				racks.id("1"),
			)).Error().To(MatchError(
				resource.DeniedError{ID: racks.id("1"), Refused: racks.id("1")},
			))
		})

		It("Should name the record and the resource that a subject cannot retrieve",
			func() {
				Expect(resource.DeniedError{
					ID:      racks.id("1"),
					Refused: channels.id("1"),
				}.Error()).To(Equal("cannot read rack:1: cannot retrieve channel:1"))
			})

		Context("With a Denial", func() {
			It("Should refuse a record whose Denial refuses another resource", func(
				ctx SpecContext,
			) {
				Expect(denied.Retrieve(
					ctx,
					db,
					func(id resource.ID) bool { return id != channels.id("1") },
					racks.id("1"),
				)).Error().To(MatchError(
					resource.DeniedError{ID: racks.id("1"), Refused: channels.id("1")},
				))
			})

			It("Should return a record that its Denial admits", func(ctx SpecContext) {
				Expect(MustSucceed(denied.Retrieve(
					ctx,
					db,
					func(id resource.ID) bool { return id != channels.id("1") },
					racks.id("2"),
				))).To(Equal([]resource.Resource{
					{ID: racks.id("2"), Name: "pump station rack"},
				}))
			})

			It("Should return the error of a Denial", func(ctx SpecContext) {
				failing := MustSucceed(resource.NewService(resource.ServiceConfig{
					Providers: map[resource.Type]resource.Provider{
						resource.TypeRack: racks.provider,
					},
					Denied: map[resource.Type]resource.Denial{
						resource.TypeRack: func(
							context.Context,
							gorp.Snapshot,
							[]resource.ID,
							func(resource.ID) bool,
						) error {
							return errors.New("read failed")
						},
					},
				}))
				Expect(failing.Retrieve(ctx, db, all, racks.id("1"))).Error().
					To(MatchError("read failed"))
			})
		})

		It("Should refuse an ID of a type with no Provider", func(ctx SpecContext) {
			Expect(svc.Retrieve(
				ctx,
				db,
				all,
				channels.id("1"),
				resource.ID{Type: resource.TypeUser, Key: "1"},
			)).Error().To(MatchError(`ids: unknown resource type "user"`))
		})
	})

	Describe("Refuse", func() {
		// The IDs are literals, since a table builds its entries before the fixtures.
		channelID := func(key string) resource.ID {
			return resource.ID{Type: resource.TypeChannel, Key: key}
		}
		rackID := func(key string) resource.ID {
			return resource.ID{Type: resource.TypeRack, Key: key}
		}
		It("Should return nil when allowed admits each record", func(ctx SpecContext) {
			Expect(denied.Refuse(
				ctx,
				db,
				all,
				[]resource.ID{channels.id("1"), racks.id("1")},
			)).To(Succeed())
		})

		DescribeTable("Should return the denial of the first record that a subject "+
			"cannot read", func(
			ctx SpecContext,
			allowed func(resource.ID) bool,
			ids []resource.ID,
			expected resource.DeniedError,
		) {
			Expect(denied.Refuse(ctx, db, allowed, ids)).To(MatchError(expected))
		},
			Entry(
				"a record that allowed refuses",
				func(id resource.ID) bool { return id != channelID("3") },
				[]resource.ID{channelID("3")},
				resource.DeniedError{ID: channelID("3"), Refused: channelID("3")},
			),
			Entry(
				"a resource that the Denial of a record needs",
				func(id resource.ID) bool { return id != channelID("1") },
				[]resource.ID{rackID("1")},
				resource.DeniedError{ID: rackID("1"), Refused: channelID("1")},
			),
			Entry(
				"a type with no Denial before a type with one",
				func(id resource.ID) bool {
					return id != channelID("1") && id != channelID("3")
				},
				[]resource.ID{rackID("1"), channelID("3")},
				resource.DeniedError{ID: channelID("3"), Refused: channelID("3")},
			),
		)
	})

	Describe("Named", func() {
		It("Should return the IDs of the records of a type with a name", func(
			ctx SpecContext,
		) {
			Expect(svc.Named(ctx, db, resource.TypeRack, "pump")).
				To(Equal([]resource.ID{racks.id("1")}))
		})

		It("Should return none for a name that only another type has", func(
			ctx SpecContext,
		) {
			Expect(svc.Named(ctx, db, resource.TypeRack, "valve")).To(BeEmpty())
		})

		It("Should refuse a type with no Provider", func(ctx SpecContext) {
			Expect(svc.Named(ctx, db, resource.TypeUser, "pump")).Error().
				To(MatchError(`type: unknown resource type "user"`))
		})
	})

	Describe("Names", func() {
		It("Should return the name of each ID in the order of the IDs", func(
			ctx SpecContext,
		) {
			Expect(MustSucceed(svc.Names(ctx, db, []resource.ID{
				racks.id("2"),
				channels.id("3"),
				channels.id("3"),
			}))).To(Equal([]string{"pump station rack", "valve", "valve"}))
		})

		It("Should keep an empty name for an ID that names no resource", func(
			ctx SpecContext,
		) {
			Expect(MustSucceed(svc.Names(ctx, db, []resource.ID{
				channels.id("99"),
				racks.id("1"),
			}))).To(Equal([]string{"", "pump"}))
		})

		It("Should read a record whose Denial needs a resource", func(ctx SpecContext) {
			Expect(MustSucceed(denied.Names(ctx, db, []resource.ID{racks.id("1")}))).
				To(Equal([]string{"pump"}))
		})

		It("Should refuse an ID of a type with no Provider", func(ctx SpecContext) {
			Expect(svc.Names(ctx, db, []resource.ID{
				{Type: resource.TypeUser, Key: "1"},
			})).Error().To(MatchError(`ids: unknown resource type "user"`))
		})
	})
})
