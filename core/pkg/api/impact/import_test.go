// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"encoding/json/v2"
	"fmt"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// upload is the body and the params of the plan or apply of an import.
type upload struct {
	file   apiimpact.ImportFile
	params apiimpact.ImportApplyParams
}

// paramsCtx returns ctx with params as the JSON of its "params" request param.
func paramsCtx(ctx freighter.Context, params any) freighter.Context {
	GinkgoHelper()
	ctx.Set("params", string(MustSucceed(json.Marshal(params))))
	return ctx
}

// uploadOf returns a handler that sends an upload to h with the params of the upload,
// and returns the plan of the import that the response of h carries.
func uploadOf(
	h freighter.UnaryHandler[apiimpact.ImportFile, apiimpact.Response],
) func(freighter.Context, upload) (impact.Plan, error) {
	return func(ctx freighter.Context, up upload) (impact.Plan, error) {
		GinkgoHelper()
		res, err := h(paramsCtx(ctx, up.params), up.file)
		if err != nil {
			return impact.Plan{}, err
		}
		imported, ok := res.Variant.(apiimpact.ImportResponse)
		Expect(ok).To(BeTrue())
		return imported.Plan, nil
	}
}

var _ = Describe("FileDecoder", func() {
	It("Should keep the bytes of the body as the file", func() {
		var f apiimpact.ImportFile
		Expect(apiimpact.FileDecoder.Decode([]byte(`{"a":1}`), &f)).To(Succeed())
		Expect(string(f)).To(Equal(`{"a":1}`))
	})

	It("Should keep the bytes of a stream as the file", func() {
		var f apiimpact.ImportFile
		Expect(apiimpact.FileDecoder.DecodeStream(
			strings.NewReader(`{"a":1}`),
			&f,
		)).To(Succeed())
		Expect(string(f)).To(Equal(`{"a":1}`))
	})

	It("Should refuse to decode into a value that is not a file", func() {
		var s string
		Expect(apiimpact.FileDecoder.Decode([]byte("{}"), &s)).
			To(MatchError(ContainSubstring("cannot decode a file into *string")))
	})

	It("Should take the content type of an import file", func() {
		Expect(apiimpact.FileDecoder.ContentType()).To(Equal(imex.Codec.ContentType()))
	})
})

var _ = Describe("Imports", Ordered, func() {
	var (
		layer    *service.Layer
		db       *gorp.DB
		proj     project.Project
		handlers []freighter.UnaryHandler[apiimpact.ImportFile, apiimpact.Response]
		plan     func(freighter.Context, upload) (impact.Plan, error)
		apply    func(freighter.Context, upload) (impact.Plan, error)
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		svc, binder := openRoutes(db, layer)
		handlers = []freighter.UnaryHandler[apiimpact.ImportFile, apiimpact.Response]{
			svc.ImportPlanHandler(binder),
			svc.ImportApplyHandler(binder),
		}
		plan, apply = uploadOf(handlers[0]), uploadOf(handlers[1])
		proj = project.Project{Name: "Stand"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})

	createChannel := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	deleteChannel := func(ctx SpecContext, k channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, k, false)
		})).To(Succeed())
	}
	// createImporter returns a user that may import a log into proj and retrieve proj
	// and each of readable.
	createImporter := func(ctx SpecContext, readable ...channel.Key) user.User {
		GinkgoHelper()
		u := MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			user.User{Name: uuid.New().String()},
		))
		grant := func(action access.Action, objects ...resource.ID) {
			GinkgoHelper()
			MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				layer.RBAC,
				layer.User,
				u.Key,
				[]access.Action{action},
				objects...,
			))
		}
		grant(access.ActionCreate, resource.ID{Type: resource.TypeLog})
		grant(access.ActionUpdate, project.ResourceID(proj.Key))
		grant(
			access.ActionRetrieve,
			append(
				channel.ResourceIDsFromKeys(readable),
				project.ResourceID(proj.Key),
			)...,
		)
		return u
	}
	// importOf returns the import into proj of a log file whose entries hold keys.
	importOf := func(keys ...channel.Key) upload {
		entries := make([]string, len(keys))
		for i, k := range keys {
			entries[i] = fmt.Sprintf(`{"channel":%d}`, k)
		}
		return upload{
			file: apiimpact.ImportFile(
				`{"version":2,"type":"log","name":"Pressures","channels":[` +
					strings.Join(entries, ",") + "]}",
			),
			params: apiimpact.ImportApplyParams{
				ImportPlanParams: apiimpact.ImportPlanParams{
					Filename: "Pressures.json",
					Parent:   new(project.ResourceID(proj.Key)),
				},
			},
		}
	}
	logChannels := func(ctx SpecContext, id resource.ID) []channel.Key {
		GinkgoHelper()
		var l log.Log
		Expect(layer.Log.NewRetrieve().
			Where(log.MatchKeys(uuid.MustParse(id.Key))).
			Entry(&l).
			Exec(ctx, db)).To(Succeed())
		keys := make([]channel.Key, len(l.Channels))
		for i, e := range l.Channels {
			keys[i] = e.Channel
		}
		return keys
	}

	It("Should plan an import, then write the file with the picks of its plan", func(
		ctx SpecContext,
	) {
		kept := createChannel(ctx)
		dropped := createChannel(ctx)
		lost := createChannel(ctx)
		deleteChannel(ctx, lost.Key())
		u := createImporter(ctx, kept.Key(), dropped.Key(), lost.Key())
		up := importOf(kept.Key(), dropped.Key(), lost.Key())
		up.params.Picks = map[string]impact.Effect{
			dropped.ResourceID().String(): impact.EffectDrop,
		}
		p := MustSucceed(plan(AuthedCtx(ctx, u), up))
		Expect(p.Entries).To(ConsistOf(
			impact.Entry{
				Record:  kept.ResourceID(),
				Effect:  impact.EffectKeep,
				Choices: []impact.Effect{impact.EffectKeep, impact.EffectDrop},
				Default: new(impact.EffectKeep),
				Path:    new(kept.Name),
			},
			impact.Entry{
				Record:  dropped.ResourceID(),
				Effect:  impact.EffectDrop,
				Choices: []impact.Effect{impact.EffectKeep, impact.EffectDrop},
				Default: new(impact.EffectKeep),
				Path:    new(dropped.Name),
			},
			impact.Entry{Record: lost.ResourceID(), Effect: impact.EffectDrop},
		))
		Expect(p.Records).To(BeEmpty())
		up.params.Token = p.Token
		applied := MustSucceed(apply(AuthedCtx(ctx, u), up))
		Expect(applied.Entries).To(Equal(p.Entries))
		Expect(applied.Records).To(HaveLen(1))
		Expect(applied.Records[0].Type).To(Equal(resource.TypeLog))
		Expect(
			logChannels(ctx, applied.Records[0]),
		).To(Equal([]channel.Key{kept.Key()}))
	})

	It("Should number a taken name when the params ask for it", func(ctx SpecContext) {
		u := createImporter(ctx)
		up := importOf()
		up.file = apiimpact.ImportFile(
			`{"version":2,"type":"log","name":"Fridge","channels":[]}`,
		)
		up.params.Token = MustSucceed(plan(AuthedCtx(ctx, u), up)).Token
		MustSucceed(apply(AuthedCtx(ctx, u), up))
		Expect(apply(AuthedCtx(ctx, u), up)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("Fridge already exists")),
		))
		up.params.RenameIfTaken = true
		up.params.Token = MustSucceed(plan(AuthedCtx(ctx, u), up)).Token
		applied := MustSucceed(apply(AuthedCtx(ctx, u), up))
		Expect(applied.Records).To(HaveLen(1))
		var l log.Log
		Expect(layer.Log.NewRetrieve().
			Where(log.MatchKeys(uuid.MustParse(applied.Records[0].Key))).
			Entry(&l).
			Exec(ctx, db)).To(Succeed())
		Expect(l.Name).To(Equal("Fridge (1)"))
	})

	It("Should refuse an apply with the token of a plan that changed", func(
		ctx SpecContext,
	) {
		kept, lost := createChannel(ctx), createChannel(ctx)
		u := createImporter(ctx, kept.Key(), lost.Key())
		up := importOf(kept.Key(), lost.Key())
		p := MustSucceed(plan(AuthedCtx(ctx, u), up))
		deleteChannel(ctx, lost.Key())
		up.params.Token = p.Token
		Expect(apply(AuthedCtx(ctx, u), up)).
			Error().To(BeAssignableToTypeOf(impact.PlanChangedError{}))
	})

	DescribeTable(
		"Should refuse to plan a file that links a key that the subject cannot "+
			"retrieve, or to apply it with a token, and name no record, whether or "+
			"not a channel holds it",
		func(ctx SpecContext, keyOf func(SpecContext) channel.Key) {
			k := keyOf(ctx)
			u := createImporter(ctx)
			up := importOf(k)
			denied := SatisfyAll(
				MatchError(access.ErrDenied),
				Not(MatchError(ContainSubstring(channel.ResourceID(k).String()))),
			)
			Expect(plan(AuthedCtx(ctx, u), up)).Error().To(denied)
			up.params.Token = "stale"
			Expect(apply(AuthedCtx(ctx, u), up)).Error().To(denied)
		},
		Entry("a live channel", func(ctx SpecContext) channel.Key {
			GinkgoHelper()
			return createChannel(ctx).Key()
		}),
		Entry("a deleted channel", func(ctx SpecContext) channel.Key {
			GinkgoHelper()
			lost := createChannel(ctx)
			deleteChannel(ctx, lost.Key())
			return lost.Key()
		}),
		Entry("a key that this Core never issued", func(SpecContext) channel.Key {
			return 4_000_000
		}),
	)

	DescribeTable(
		"Should refuse an import into a parent or a group that the subject cannot "+
			"retrieve, before any plan",
		func(
			ctx SpecContext,
			name func(SpecContext, *apiimpact.ImportPlanParams) resource.ID,
		) {
			u := createImporter(ctx)
			up := importOf()
			named := name(ctx, &up.params.ImportPlanParams)
			Expect(plan(AuthedCtx(ctx, u), up)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(named.String())),
			))
			Expect(
				apply(AuthedCtx(ctx, u), up),
			).Error().
				To(MatchError(access.ErrDenied))
		},
		Entry(
			"a parent",
			func(ctx SpecContext, c *apiimpact.ImportPlanParams) resource.ID {
				GinkgoHelper()
				other := project.Project{Name: "Other"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Project.NewWriter(tx).Create(ctx, &other)
				})).To(Succeed())
				c.Parent = new(project.ResourceID(other.Key))
				return *c.Parent
			},
		),
		Entry(
			"a group",
			func(ctx SpecContext, c *apiimpact.ImportPlanParams) resource.ID {
				GinkgoHelper()
				g := group.Group{Name: "Logs", Scope: resource.TypeLog}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Group.NewWriter(tx).Create(ctx, &g)
				})).To(Succeed())
				c.Group = &g.Key
				return g.ResourceID()
			},
		),
	)

	DescribeTable(
		"Should refuse an import with bad options",
		func(ctx SpecContext, edit func(*upload), field string) {
			u := createImporter(ctx)
			up := importOf()
			edit(&up)
			matcher := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			)
			Expect(plan(AuthedCtx(ctx, u), up)).Error().To(matcher)
			Expect(apply(AuthedCtx(ctx, u), up)).Error().To(matcher)
		},
		Entry(
			"no filename",
			func(up *upload) { up.params.Filename = "" },
			"filename",
		),
		Entry(
			"a parent with no key",
			func(up *upload) {
				up.params.Parent = new(resource.ID{Type: resource.TypeProject})
			},
			"parent",
		),
		Entry(
			"a file that is not JSON",
			func(up *upload) { up.file = apiimpact.ImportFile("{") },
			"file",
		),
	)

	DescribeTable(
		"Should refuse an upload whose params are missing or are not JSON",
		func(ctx SpecContext, set func(freighter.Context), field string) {
			u := createImporter(ctx)
			for _, h := range handlers {
				fctx := AuthedCtx(ctx, u)
				set(fctx)
				Expect(h(fctx, importOf().file)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(field)),
				))
			}
		},
		Entry("no params", func(freighter.Context) {}, "params"),
		Entry(
			"empty params",
			func(fctx freighter.Context) { fctx.Set("params", "") },
			"params",
		),
		Entry(
			"params that are not JSON",
			func(fctx freighter.Context) { fctx.Set("params", "{") },
			"invalid params",
		),
	)
})
