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
	"math"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/noop"
	fmock "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type labelsRequest struct {
	Labels      []label.Label  `json:"labels"`
	DispatchKey string         `json:"dispatch_key"`
	Data        map[string]any `json:"data"`
	Names       []resource.ID  `json:"names"`
	Copies      []resource.ID  `json:"copies"`
}

var (
	_ bind.Named = labelsRequest{}
	_ bind.Reads = labelsRequest{}
)

func (r labelsRequest) Named() []resource.ID { return r.Names }

func (r labelsRequest) Sources() []resource.ID { return r.Copies }

type labelsResponse struct {
	Labels []label.Label `json:"labels"`
}

var _ bind.Returns = labelsResponse{}

func (r labelsResponse) Returned() []resource.ID {
	return lo.Map(r.Labels, func(l label.Label, _ int) resource.ID {
		return label.ResourceID(l.Key)
	})
}

var _ = Describe("Create", func() {
	var (
		u        user.User
		network  *fmock.Network[labelsRequest, labelsResponse]
		server   *fmock.UnaryServer[labelsRequest, labelsResponse]
		client   *fmock.UnaryClient[labelsRequest, labelsResponse]
		creates  int
		block    chan struct{}
		started  chan struct{}
		fail     error
		subject  resource.ID
		key      string
		name     string
		binder   *bind.Service
		allLabel = resource.ID{Type: resource.TypeLabel}
	)

	BeforeEach(func(ctx SpecContext) {
		binder = MustSucceed(bind.NewService(bind.ServiceConfig{
			IdempotencySecret: []byte("secret"),
			Holders:           svc.TaskHolders,
			DB:                db,
			RBAC:              svc.RBAC,
			Held:              []string{"held"},
			Now:               func() telem.TimeStamp { return 42 },
		}))
		u = newUser(ctx)
		subject = u.ResourceID()
		grant(ctx, u, access.ActionCreate, allLabel)
		grant(ctx, u, access.ActionRetrieve, allLabel)
		creates, block, started, fail = 0, nil, nil, nil
		name = uuid.New().String()
		key = `"` + uuid.New().String() + `"`
		network = fmock.NewNetwork[labelsRequest, labelsResponse]()
		server = network.UnaryServer("")
		client = network.UnaryClient()
		client.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			ctx.Set("Session", auth.Session{Subject: subject})
			if key != "" {
				ctx.Set(idempotency.Header, key)
			}
			return next(ctx)
		}))
		replay := bind.Replay[labelsResponse, label.Key]{
			Index: svc.Label.Idempotency(),
			Keys: func(res labelsResponse) []label.Key {
				return lo.Map(res.Labels, func(l label.Label, _ int) label.Key {
					return l.Key
				})
			},
			Retrieve: func(
				ctx context.Context,
				tx gorp.Tx,
				rec gorp.IdempotencyRecord[label.Key],
			) (labelsResponse, error) {
				var res labelsResponse
				err := svc.Label.NewRetrieve().
					Where(label.MatchKeys(rec.Keys...)).
					Entries(&res.Labels).
					Exec(ctx, tx)
				return res, err
			},
		}
		bind.Create(
			binder,
			server,
			func(ctx context.Context, tx gorp.Tx, req labelsRequest) (labelsResponse, error) {
				creates++
				if started != nil {
					close(started)
					<-block
				}
				if fail != nil {
					return labelsResponse{}, fail
				}
				err := svc.Label.NewWriter(tx).CreateMany(ctx, &req.Labels)
				return labelsResponse{Labels: req.Labels}, err
			},
			replay,
		)
		binder.RejectKeys(server)
	})

	send := func(ctx context.Context, names ...string) (labelsResponse, error) {
		req := labelsRequest{Labels: lo.Map(names, func(n string, _ int) label.Label {
			return label.Label{Name: n + " " + name, Color: labelColor}
		})}
		return client.Send(ctx, server.Address(), req)
	}

	It("Should create on each request with no key", func(ctx SpecContext) {
		key = ""
		first := MustSucceed(send(ctx, "a"))
		second := MustSucceed(send(ctx, "b"))
		Expect(first.Labels[0].Key).ToNot(Equal(second.Labels[0].Key))
		Expect(creates).To(Equal(2))
	})

	It("Should replay a create with the same key and request", func(ctx SpecContext) {
		first := MustSucceed(send(ctx, "a", "b"))
		second := MustSucceed(send(ctx, "a", "b"))
		Expect(creates).To(Equal(1))
		Expect(second.Labels).To(Equal(first.Labels))
	})

	It("Should record when a keyed create ran", func(ctx SpecContext) {
		MustSucceed(send(ctx, "a"))
		unquoted := key[1 : len(key)-1]
		rec := MustSucceed(svc.Label.Idempotency().Get(db, subject.String(), unquoted))
		Expect(rec.CreatedAt).To(Equal(telem.TimeStamp(42)))
	})

	It("Should match a retry that carries another dispatch key", func(ctx SpecContext) {
		req := labelsRequest{
			Labels:      []label.Label{{Name: name, Color: labelColor}},
			DispatchKey: "first",
		}
		first := MustSucceed(client.Send(ctx, server.Address(), req))
		req.Labels = []label.Label{{Name: name, Color: labelColor}}
		req.DispatchKey = "second"
		second := MustSucceed(client.Send(ctx, server.Address(), req))
		Expect(second.Labels).To(Equal(first.Labels))
		Expect(creates).To(Equal(1))
	})

	It(
		"Should return a mismatch for the same key and another request",
		func(ctx SpecContext) {
			MustSucceed(send(ctx, "a"))
			Expect(send(ctx, "b")).Error().To(MatchError(idempotency.ErrMismatch))
		},
	)

	It("Should keep the keys of each subject apart", func(ctx SpecContext) {
		first := MustSucceed(send(ctx, "a"))
		other := newUser(ctx)
		grant(ctx, other, access.ActionCreate, allLabel)
		subject = other.ResourceID()
		second := MustSucceed(send(ctx, "b"))
		Expect(second.Labels[0].Key).ToNot(Equal(first.Labels[0].Key))
		Expect(creates).To(Equal(2))
	})

	It(
		"Should return a not found error when a created record is gone",
		func(ctx SpecContext) {
			first := MustSucceed(send(ctx, "a"))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Label.NewWriter(tx).Delete(ctx, first.Labels[0].Key)
			})).To(Succeed())
			Expect(send(ctx, "a")).Error().To(MatchError(query.ErrNotFound))
		},
	)

	It("Should leave no record when the create fails", func(ctx SpecContext) {
		fail = errors.New("boom")
		Expect(send(ctx, "a")).Error().To(MatchError("boom"))
		fail = nil
		MustSucceed(send(ctx, "a"))
		Expect(creates).To(Equal(2))
	})

	It(
		"Should need retrieve on the records that a replay returns",
		func(ctx SpecContext) {
			other := newUser(ctx)
			grant(ctx, other, access.ActionCreate, allLabel)
			subject = other.ResourceID()
			first := MustSucceed(send(ctx, "a"))
			Expect(send(ctx, "a")).Error().To(denied(
				other,
				access.ActionRetrieve,
				label.ResourceID(first.Labels[0].Key),
			))
		},
	)

	It("Should return in progress while the same key runs", func(ctx SpecContext) {
		block, started = make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			_, err := send(ctx, "a")
			done <- err
		}()
		Eventually(started).Should(BeClosed())
		Expect(send(ctx, "a")).Error().To(MatchError(idempotency.ErrInProgress))
		close(block)
		Eventually(done).Should(Receive(BeNil()))
		MustSucceed(send(ctx, "a"))
		Expect(creates).To(Equal(1))
	})

	It("Should reject a key that is not a quoted string", func(ctx SpecContext) {
		key = "unquoted"
		Expect(send(ctx, "a")).Error().To(MatchError(validate.ErrValidation))
		Expect(creates).To(BeZero())
	})

	It("Should reject a key on a route that no Create bound", func(ctx SpecContext) {
		other := network.UnaryServer("")
		other.BindHandler(func(context.Context, labelsRequest) (labelsResponse, error) {
			return labelsResponse{}, nil
		})
		binder.RejectKeys(other)
		Expect(client.Send(ctx, other.Address(), labelsRequest{})).
			Error().To(MatchError(validate.ErrValidation))
		key = ""
		MustSucceed(client.Send(ctx, other.Address(), labelsRequest{}))
	})

	It("Should skip a server held by value", func() {
		Expect(func() {
			binder.RejectKeys(noop.UnaryServer[labelsRequest, labelsResponse]{})
		}).ToNot(Panic())
	})

	It(
		"Should replay a request that carries NaN and infinities",
		func(ctx SpecContext) {
			req := labelsRequest{
				Labels: []label.Label{{Name: name, Color: labelColor}},
				Data:   map[string]any{"nan": math.NaN(), "inf": math.Inf(1)},
			}
			first := MustSucceed(client.Send(ctx, server.Address(), req))
			req.Labels = []label.Label{{Name: name, Color: labelColor}}
			second := MustSucceed(client.Send(ctx, server.Address(), req))
			Expect(second.Labels).To(Equal(first.Labels))
			Expect(creates).To(Equal(1))
		},
	)

	It(
		"Should replay a request that carries a map with integer keys",
		func(ctx SpecContext) {
			req := labelsRequest{
				Labels: []label.Label{{Name: name, Color: labelColor}},
				Data:   map[string]any{"ports": map[uint16]string{2: "b", 1: "a"}},
			}
			first := MustSucceed(client.Send(ctx, server.Address(), req))
			req.Labels = []label.Label{{Name: name, Color: labelColor}}
			second := MustSucceed(client.Send(ctx, server.Address(), req))
			Expect(second.Labels).To(Equal(first.Labels))
			Expect(creates).To(Equal(1))
		},
	)

	DescribeTable(
		"Should need retrieve on what a keyed request reads",
		func(ctx SpecContext, set func(*labelsRequest, resource.ID)) {
			hidden := newUser(ctx).ResourceID()
			req := labelsRequest{Labels: []label.Label{{Name: name, Color: labelColor}}}
			set(&req, hidden)
			Expect(client.Send(ctx, server.Address(), req)).Error().To(denied(
				u,
				access.ActionRetrieve,
				hidden,
			))
		},
		Entry("a named record", func(r *labelsRequest, id resource.ID) {
			r.Names = []resource.ID{id}
		}),
		Entry("a source", func(r *labelsRequest, id resource.ID) {
			r.Copies = []resource.ID{id}
		}),
	)

	// bindReplay binds a create that makes the labels of the request, whose replay
	// runs retrieve, and returns the address of its server. edit changes the replay.
	bindReplay := func(
		retrieve func(
			context.Context,
			gorp.Tx,
			gorp.IdempotencyRecord[label.Key],
		) (labelsResponse, error),
		edit ...func(*bind.Replay[labelsResponse, label.Key]),
	) address.Address {
		srv := network.UnaryServer("")
		replay := bind.Replay[labelsResponse, label.Key]{
			Index: svc.Label.Idempotency(),
			Keys: func(res labelsResponse) []label.Key {
				return lo.Map(res.Labels, func(l label.Label, _ int) label.Key {
					return l.Key
				})
			},
			Retrieve: retrieve,
		}
		for _, e := range edit {
			e(&replay)
		}
		bind.Create(
			binder,
			srv,
			func(ctx context.Context, tx gorp.Tx, req labelsRequest) (labelsResponse, error) {
				err := svc.Label.NewWriter(tx).CreateMany(ctx, &req.Labels)
				return labelsResponse{Labels: req.Labels}, err
			},
			replay,
		)
		return srv.Address()
	}

	It("Should deny a write of a replay that the subject cannot create", func(
		ctx SpecContext,
	) {
		addr := bindReplay(func(
			ctx context.Context,
			tx gorp.Tx,
			_ gorp.IdempotencyRecord[label.Key],
		) (labelsResponse, error) {
			r := role.Role{Name: "role-" + uuid.New().String()}
			err := svc.RBAC.Role.NewWriter(tx, false).Create(ctx, &r)
			return labelsResponse{}, err
		})
		req := labelsRequest{Labels: []label.Label{{Name: name, Color: labelColor}}}
		MustSucceed(client.Send(ctx, addr, req))
		req.Labels = []label.Label{{Name: name, Color: labelColor}}
		Expect(client.Send(ctx, addr, req)).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring("%s cannot create", subject)),
		))
	})

	It("Should need no create to replay a response that returns no records", func(
		ctx SpecContext,
	) {
		addr := bindReplay(func(
			context.Context,
			gorp.Tx,
			gorp.IdempotencyRecord[label.Key],
		) (labelsResponse, error) {
			return labelsResponse{}, nil
		})
		subject = newUser(ctx).ResourceID()
		MustSucceed(client.Send(ctx, addr, labelsRequest{}))
		Expect(client.Send(ctx, addr, labelsRequest{})).To(Equal(labelsResponse{}))
	})

	It("Should give a replay the data that Seal stored", func(ctx SpecContext) {
		addr := bindReplay(
			func(
				_ context.Context,
				_ gorp.Tx,
				rec gorp.IdempotencyRecord[label.Key],
			) (labelsResponse, error) {
				return labelsResponse{Labels: []label.Label{{
					Key:   rec.Keys[0],
					Name:  string(rec.Data),
					Color: labelColor,
				}}}, nil
			},
			func(r *bind.Replay[labelsResponse, label.Key]) {
				r.Seal = func(res labelsResponse) []byte {
					return []byte("sealed " + res.Labels[0].Name)
				}
			},
		)
		req := labelsRequest{Labels: []label.Label{{Name: name, Color: labelColor}}}
		first := MustSucceed(client.Send(ctx, addr, req))
		req.Labels = []label.Label{{Name: name, Color: labelColor}}
		second := MustSucceed(client.Send(ctx, addr, req))
		Expect(second.Labels[0].Key).To(Equal(first.Labels[0].Key))
		Expect(second.Labels[0].Name).To(Equal("sealed " + name))
	})

	retrieveLabels := func(
		ctx context.Context,
		tx gorp.Tx,
		rec gorp.IdempotencyRecord[label.Key],
	) (labelsResponse, error) {
		var res labelsResponse
		err := svc.Label.NewRetrieve().
			Where(label.MatchKeys(rec.Keys...)).
			Entries(&res.Labels).
			Exec(ctx, tx)
		return res, err
	}

	It("Should need only retrieve to replay a record that the create found", func(
		ctx SpecContext,
	) {
		stored := label.Label{Name: "stored", Color: labelColor}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Label.NewWriter(tx).Create(ctx, &stored)
		})).To(Succeed())
		reader := newUser(ctx)
		grant(ctx, reader, access.ActionRetrieve, label.ResourceID(stored.Key))
		subject = reader.ResourceID()
		srv := network.UnaryServer("")
		bind.Create(
			binder,
			srv,
			func(context.Context, gorp.Tx, labelsRequest) (labelsResponse, error) {
				return labelsResponse{Labels: []label.Label{stored}}, nil
			},
			bind.Replay[labelsResponse, label.Key]{
				Index: svc.Label.Idempotency(),
				Keys: func(res labelsResponse) []label.Key {
					return lo.Map(res.Labels, func(l label.Label, _ int) label.Key {
						return l.Key
					})
				},
				Retrieve: retrieveLabels,
			},
		)
		MustSucceed(client.Send(ctx, srv.Address(), labelsRequest{}))
		second := MustSucceed(client.Send(ctx, srv.Address(), labelsRequest{}))
		Expect(second.Labels).To(HaveLen(1))
		Expect(second.Labels[0].Key).To(Equal(stored.Key))
		rec := MustSucceed(svc.Label.Idempotency().Get(
			db,
			subject.String(),
			strings.Trim(key, `"`),
		))
		Expect(rec.Found).To(Equal([]label.Key{stored.Key}))
	})

	It("Should record no found keys for a create that made every record", func(
		ctx SpecContext,
	) {
		MustSucceed(send(ctx, "a"))
		rec := MustSucceed(svc.Label.Idempotency().Get(
			db,
			subject.String(),
			strings.Trim(key, `"`),
		))
		Expect(rec.Found).To(BeEmpty())
	})

	DescribeTable("Should need create on each owner other than the caller",
		func(ctx SpecContext, other bool) {
			owner := subject
			if other {
				owner = newUser(ctx).ResourceID()
			}
			addr := bindReplay(
				func(
					ctx context.Context,
					tx gorp.Tx,
					rec gorp.IdempotencyRecord[label.Key],
				) (labelsResponse, error) {
					var res labelsResponse
					err := svc.Label.NewRetrieve().
						Where(label.MatchKeys(rec.Keys...)).
						Entries(&res.Labels).
						Exec(ctx, tx)
					return res, err
				},
				func(r *bind.Replay[labelsResponse, label.Key]) {
					r.Owners = func(labelsResponse) []resource.ID {
						return []resource.ID{owner}
					}
				},
			)
			req := labelsRequest{Labels: []label.Label{{Name: name, Color: labelColor}}}
			MustSucceed(client.Send(ctx, addr, req))
			req.Labels = []label.Label{{Name: name, Color: labelColor}}
			if !other {
				MustSucceed(client.Send(ctx, addr, req))
				return
			}
			Expect(client.Send(ctx, addr, req)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring("%s", owner)),
			))
		},
		Entry("the caller", false),
		Entry("another subject", true),
	)
})

type panelsRequest struct {
	Panels []panel.Panel `json:"panels"`
}

type panelsResponse struct {
	Panels []panel.Panel `json:"panels"`
}

var _ bind.Returns = panelsResponse{}

func (r panelsResponse) Returned() []resource.ID {
	return lo.Map(r.Panels, func(p panel.Panel, _ int) resource.ID {
		return p.ResourceID()
	})
}

var _ = Describe("Create of an owned record", func() {
	It("Should replay a draft that the subject owns with no access on it", func(
		ctx SpecContext,
	) {
		u := newUser(ctx)
		proj := project.Project{Name: "drafts-" + uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
		grant(ctx, u, access.ActionRetrieve, proj.ResourceID(), u.ResourceID())
		network := fmock.NewNetwork[panelsRequest, panelsResponse]()
		server := network.UnaryServer("")
		client := network.UnaryClient()
		key := `"` + uuid.New().String() + `"`
		client.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			ctx.Set("Session", auth.Session{Subject: u.ResourceID()})
			ctx.Set(idempotency.Header, key)
			return next(ctx)
		}))
		bind.Create(
			binder,
			server,
			func(ctx context.Context, tx gorp.Tx, req panelsRequest) (panelsResponse, error) {
				err := svc.Panel.NewWriter(tx).CreateMany(ctx, &req.Panels)
				return panelsResponse(req), err
			},
			bind.Replay[panelsResponse, panel.Key]{
				Index: svc.Panel.Idempotency(),
				Keys: func(res panelsResponse) []panel.Key {
					return lo.Map(res.Panels, func(p panel.Panel, _ int) panel.Key {
						return p.Key
					})
				},
				Retrieve: func(
					ctx context.Context,
					tx gorp.Tx,
					rec gorp.IdempotencyRecord[panel.Key],
				) (panelsResponse, error) {
					var res panelsResponse
					err := svc.Panel.NewRetrieve().
						Where(panel.MatchKeys(rec.Keys...)).
						Entries(&res.Panels).
						Exec(ctx, tx)
					return res, err
				},
			},
		)
		draft := panel.Panel{
			Key:     uuid.New(),
			Name:    "draft",
			Project: &proj.Key,
			Owner:   &u.Key,
		}
		req := func() panelsRequest {
			return panelsRequest{Panels: []panel.Panel{draft}}
		}
		first := MustSucceed(client.Send(ctx, server.Address(), req()))
		second := MustSucceed(client.Send(ctx, server.Address(), req()))
		Expect(second.Panels).To(HaveLen(1))
		Expect(second.Panels[0].Key).To(Equal(first.Panels[0].Key))
	})
})

// keyRequest asks for an API key for a holder.
type keyRequest struct {
	Holder resource.ID `json:"holder"`
}

type keyResponse struct {
	Key apikey.APIKey `json:"key"`
}

var _ bind.Returns = keyResponse{}

func (keyResponse) Returned() []resource.ID { return nil }

var _ = Describe("Create of a credential", func() {
	var (
		u, holder user.User
		send      func(context.Context) (keyResponse, error)
	)
	BeforeEach(func(ctx SpecContext) {
		u, holder = newUser(ctx), newUser(ctx)
		network := fmock.NewNetwork[keyRequest, keyResponse]()
		server, client := network.UnaryServer(""), network.UnaryClient()
		key := `"` + uuid.New().String() + `"`
		client.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			ctx.Set("Session", auth.Session{Subject: u.ResourceID()})
			ctx.Set(idempotency.Header, key)
			return next(ctx)
		}))
		bind.Create(
			binder,
			server,
			func(ctx context.Context, tx gorp.Tx, req keyRequest) (keyResponse, error) {
				k, _, err := svc.APIKey.NewWriter(tx).
					Create(ctx, req.Holder, "key", apikey.Expiry{})
				return keyResponse{Key: k}, err
			},
			bind.Replay[keyResponse, apikey.Key]{
				Index: svc.APIKey.Idempotency(),
				Keys: func(res keyResponse) []apikey.Key {
					return []apikey.Key{res.Key.Key}
				},
				Retrieve: func(
					ctx context.Context,
					tx gorp.Tx,
					rec gorp.IdempotencyRecord[apikey.Key],
				) (res keyResponse, err error) {
					err = svc.APIKey.NewRetrieve().
						Where(apikey.MatchKeys(rec.Keys...)).
						Entry(&res.Key).
						Exec(ctx, tx)
					return res, err
				},
				Owners: func(res keyResponse) []resource.ID {
					return []resource.ID{res.Key.Subject}
				},
			},
		)
		send = func(ctx context.Context) (keyResponse, error) {
			req := keyRequest{Holder: holder.ResourceID()}
			return client.Send(ctx, server.Address(), req)
		}
	})

	DescribeTable(
		"Should need create and update on another holder, on the create and on a retry",
		func(ctx SpecContext, needed, granted access.Action) {
			grant(ctx, u, granted, holder.ResourceID())
			Expect(send(ctx)).Error().To(denied(u, needed, holder.ResourceID()))
			p := MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				svc.RBAC,
				svc.User,
				u.Key,
				[]access.Action{needed},
				holder.ResourceID(),
			))
			first := MustSucceed(send(ctx))
			Expect(MustSucceed(send(ctx)).Key.Key).To(Equal(first.Key.Key))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.RBAC.Policy.NewWriter(tx, false).Delete(ctx, p.Key)
			})).To(Succeed())
			Expect(send(ctx)).Error().To(denied(u, needed, holder.ResourceID()))
		},
		Entry("create", access.ActionCreate, access.ActionUpdate),
		Entry("update", access.ActionUpdate, access.ActionCreate),
	)
})
