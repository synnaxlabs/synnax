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
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	opcua "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	texttestutil "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtypes "github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

// readsRequest is a request that reads its sources.
type readsRequest struct{ sources []resource.ID }

var _ bind.Reads = readsRequest{}

func (r readsRequest) Sources() []resource.ID { return r.sources }

// namedRequest is a write request that names records.
type namedRequest struct{ records []resource.ID }

var _ bind.Named = namedRequest{}

func (r namedRequest) Named() []resource.ID { return r.records }

// unmapped is a record whose table has no resource type.
type unmapped struct{ Key string }

func (u unmapped) GorpKey() string { return u.Key }

func (u unmapped) EncodeOrc(w *orc.Writer) error {
	w.String(u.Key)
	return nil
}

func (u *unmapped) DecodeOrc(r *orc.Reader) (err error) {
	u.Key, err = r.String()
	return err
}

// taskConfig is a config record placed in the task that shares its key.
type taskConfig struct{ Key string }

func (taskConfig) CustomTypeName() string { return config.TableName("bind_spec") }

func (c taskConfig) GorpKey() string { return c.Key }

func (c taskConfig) EncodeOrc(w *orc.Writer) error {
	w.String(c.Key)
	return nil
}

func (c *taskConfig) DecodeOrc(r *orc.Reader) (err error) {
	c.Key, err = r.String()
	return err
}

// movedTaskConfig is a config record of the task type that a task changes to.
type movedTaskConfig struct{ taskConfig }

func (movedTaskConfig) CustomTypeName() string { return config.TableName("bind_moved") }

// placedTwice is a record with no resource type that is placed in two ranges.
type placedTwice struct{ Key, First, Second string }

func (p placedTwice) GorpKey() string { return p.Key }

func (p placedTwice) EncodeOrc(w *orc.Writer) error {
	w.String(p.Key)
	w.String(p.First)
	w.String(p.Second)
	return nil
}

func (p *placedTwice) DecodeOrc(r *orc.Reader) (err error) {
	if p.Key, err = r.String(); err != nil {
		return err
	}
	if p.First, err = r.String(); err != nil {
		return err
	}
	p.Second, err = r.String()
	return err
}

// openConfigs opens a table of config records, each placed in the task that shares its
// key, until the spec ends.
func openConfigs[E gorp.Entry[string]](ctx context.Context) *gorp.Table[string, E] {
	GinkgoHelper()
	task := string(resource.TypeTask)
	return MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, E]{
		DB:   db,
		Name: xtypes.Name[E](),
		References: []gorp.Reference[string, E]{
			gorp.NewTargetReference(gorp.TargetReferenceConfig[string, E]{
				Name:     "key",
				Tables:   []string{task},
				OnDelete: gorp.Cascade,
				Kind:     gorp.Place,
				Targets: func(c E) []gorp.Target {
					return []gorp.Target{gorp.NewTarget(task, c.GorpKey())}
				},
			}),
		},
	}))
}

// apply is the write of a spec.
type apply func(ctx context.Context, tx gorp.Tx) error

// newUser creates a user that can do nothing until a spec grants it access.
func newUser(ctx context.Context) user.User {
	GinkgoHelper()
	return MustSucceed(rbactestutil.CreateUser(ctx, db, svc.RBAC, svc.User, user.User{
		Name: "user-" + uuid.New().String(),
	}))
}

// grant gives u the action on the objects.
func grant(
	ctx context.Context,
	u user.User,
	action access.Action,
	objects ...resource.ID,
) {
	GinkgoHelper()
	MustSucceed(rbactestutil.Grant(
		ctx,
		db,
		svc.RBAC,
		svc.User,
		u.Key,
		[]access.Action{action},
		objects...,
	))
}

// write runs f through bind.Write as u, with a request that copies sources.
func write(ctx context.Context, u user.User, f apply, sources ...resource.ID) error {
	return writeAs(ctx, u.ResourceID(), f, sources...)
}

// writeAs runs f through bind.Write as subject, with a request that copies sources.
func writeAs(
	ctx context.Context,
	subject resource.ID,
	f apply,
	sources ...resource.ID,
) error {
	_, err := bind.Write(
		binder,
		func(ctx context.Context, tx gorp.Tx, _ readsRequest) (struct{}, error) {
			return struct{}{}, f(ctx, tx)
		},
	)(SubjectCtx(ctx, subject), readsRequest{sources: sources})
	return err
}

// returned is a response that returns records.
type returned struct{ records []resource.ID }

func (r returned) Returned() []resource.ID { return r.records }

// writeReturning runs f through bind.Write as u, with a response that returns records.
func writeReturning(
	ctx context.Context,
	u user.User,
	f apply,
	records ...resource.ID,
) error {
	_, err := bind.Write(
		binder,
		func(ctx context.Context, tx gorp.Tx, _ struct{}) (returned, error) {
			if err := f(ctx, tx); err != nil {
				return returned{}, err
			}
			return returned{records: records}, nil
		},
	)(AuthedCtx(ctx, u), struct{}{})
	return err
}

// denied matches an error that denies u the action on object.
func denied(u user.User, action access.Action, object resource.ID) types.GomegaMatcher {
	return SatisfyAll(
		MatchError(access.ErrDenied),
		MatchError(ContainSubstring(
			"%s cannot %s %s",
			u.ResourceID(),
			action,
			object,
		)),
	)
}

func createLabel(ctx context.Context) label.Label {
	GinkgoHelper()
	l := label.Label{Name: uuid.New().String(), Color: labelColor}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Label.NewWriter(tx).Create(ctx, &l)
	})).To(Succeed())
	return l
}

func newRange(parent *ranger.Key, labels ...label.Key) ranger.Range {
	return ranger.Range{
		Key:  uuid.New(),
		Name: "range",
		TimeRange: telem.TimeRange{
			Start: telem.TimeStamp(5 * telem.Second),
			End:   telem.TimeStamp(10 * telem.Second),
		},
		Parent: parent,
		Labels: labels,
	}
}

func createRange(
	ctx context.Context,
	parent *ranger.Key,
	labels ...label.Key,
) ranger.Range {
	GinkgoHelper()
	r := newRange(parent, labels...)
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Ranger.NewWriter(tx).Create(ctx, &r)
	})).To(Succeed())
	return r
}

func createTask(ctx context.Context) task.Task {
	GinkgoHelper()
	t := task.Task{
		Type: pagerduty.AlertTaskType,
		Rack: new(svc.Rack.EmbeddedKey),
		Name: uuid.New().String(),
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Task.NewWriter(tx).Create(ctx, &t)
	})).To(Succeed())
	return t
}

func createPair(ctx context.Context, tx gorp.Tx, rng ranger.Key, value string) error {
	return svc.RangeMetadata.NewWriter(tx).
		Create(ctx, metadata.Pair{Range: rng, Key: "k", Value: value})
}

func labelExists(ctx context.Context, key label.Key) bool {
	GinkgoHelper()
	err := svc.Label.NewRetrieve().
		Where(label.MatchKeys(key)).
		Entry(&label.Label{}).
		Exec(ctx, db)
	Expect(errors.Skip(err, query.ErrNotFound)).To(Succeed())
	return err == nil
}

// need is an action on an object.
type need struct {
	action access.Action
	object resource.ID
}

// rule is a write, the sources it copies, the access it needs besides needed, and the
// access that the rule under test requires.
type rule struct {
	write   apply
	sources []resource.ID
	granted []need
	needed  need
}

var _ = Describe("Write", func() {
	DescribeTable(
		"Should deny a write and name the record without the access a rule requires",
		func(ctx SpecContext, setup func(ctx context.Context) rule) {
			u := newUser(ctx)
			r := setup(ctx)
			for _, g := range r.granted {
				grant(ctx, u, g.action, g.object)
			}
			Expect(write(ctx, u, r.write, r.sources...)).
				To(denied(u, r.needed.action, r.needed.object))
			grant(ctx, u, r.needed.action, r.needed.object)
			Expect(write(ctx, u, r.write, r.sources...)).To(Succeed())
		},
		Entry("create on a new record", func(ctx context.Context) rule {
			key := uuid.New()
			return rule{
				write: func(ctx context.Context, tx gorp.Tx) error {
					l := label.Label{Key: key, Name: "new", Color: labelColor}
					return svc.Label.NewWriter(tx).Create(ctx, &l)
				},
				needed: need{access.ActionCreate, label.ResourceID(key)},
			}
		}),
		Entry("update on a changed record", func(ctx context.Context) rule {
			stored := createLabel(ctx)
			return rule{
				write: func(ctx context.Context, tx gorp.Tx) error {
					return svc.Label.NewWriter(tx).Apply(
						ctx,
						stored.Key,
						label.NewSetAction(
							label.SetPayload{Path: []string{"name"}, Value: "changed"},
						),
					)
				},
				needed: need{access.ActionUpdate, stored.ResourceID()},
			}
		}),
		Entry("delete on a deleted record", func(ctx context.Context) rule {
			l := createLabel(ctx)
			return rule{
				write: func(ctx context.Context, tx gorp.Tx) error {
					return svc.Label.NewWriter(tx).Delete(ctx, l.Key)
				},
				needed: need{access.ActionDelete, l.ResourceID()},
			}
		}),
		Entry("delete on a cascaded record", func(ctx context.Context) rule {
			parent := createRange(ctx, nil)
			child := createRange(ctx, &parent.Key)
			return rule{
				write: func(ctx context.Context, tx gorp.Tx) error {
					return svc.Ranger.NewWriter(tx).Delete(ctx, parent.Key)
				},
				granted: []need{
					{access.ActionDelete, parent.ResourceID()},
					{access.ActionRetrieve, child.ResourceID()},
				},
				needed: need{access.ActionDelete, child.ResourceID()},
			}
		}),
		Entry(
			"update on the place target of a deleted record",
			func(ctx context.Context) rule {
				parent := createRange(ctx, nil)
				child := createRange(ctx, &parent.Key)
				return rule{
					write: func(ctx context.Context, tx gorp.Tx) error {
						return svc.Ranger.NewWriter(tx).Delete(ctx, child.Key)
					},
					granted: []need{{access.ActionDelete, child.ResourceID()}},
					needed:  need{access.ActionUpdate, parent.ResourceID()},
				}
			},
		),
		Entry("update on a detached record", func(ctx context.Context) rule {
			l := createLabel(ctx)
			holder := createRange(ctx, nil, l.Key)
			return rule{
				write: func(ctx context.Context, tx gorp.Tx) error {
					return svc.Label.NewWriter(tx).Delete(ctx, l.Key)
				},
				granted: []need{
					{access.ActionDelete, l.ResourceID()},
					{access.ActionRetrieve, holder.ResourceID()},
				},
				needed: need{access.ActionUpdate, holder.ResourceID()},
			}
		}),
		Entry(
			"update on the target of a place link added",
			func(ctx context.Context) rule {
				parent := createRange(ctx, nil)
				child := newRange(&parent.Key)
				return rule{
					write: func(ctx context.Context, tx gorp.Tx) error {
						r := child
						return svc.Ranger.NewWriter(tx).Create(ctx, &r)
					},
					granted: []need{{access.ActionCreate, child.ResourceID()}},
					needed:  need{access.ActionUpdate, parent.ResourceID()},
				}
			},
		),
		Entry(
			"update on the target of a place link removed",
			func(ctx context.Context) rule {
				from := createRange(ctx, nil)
				to := createRange(ctx, nil)
				child := createRange(ctx, &from.Key)
				return rule{
					write: func(ctx context.Context, tx gorp.Tx) error {
						return svc.Ranger.NewWriter(tx).Apply(
							ctx,
							child.Key,
							ranger.NewSetAction(ranger.SetPayload{
								Path:  []string{"parent"},
								Value: to.Key,
							}),
						)
					},
					granted: []need{
						{access.ActionUpdate, child.ResourceID()},
						{access.ActionUpdate, to.ResourceID()},
					},
					needed: need{access.ActionUpdate, from.ResourceID()},
				}
			},
		),
		Entry("retrieve on a source", func(ctx context.Context) rule {
			source := createLabel(ctx)
			key := uuid.New()
			return rule{
				write: func(ctx context.Context, tx gorp.Tx) error {
					l := label.Label{Key: key, Name: key.String(), Color: labelColor}
					return svc.Label.NewWriter(tx).Create(ctx, &l)
				},
				sources: []resource.ID{source.ResourceID()},
				granted: []need{{access.ActionCreate, label.ResourceID(key)}},
				needed:  need{access.ActionRetrieve, source.ResourceID()},
			}
		}),
		Entry(
			"update on the task of a changed config record",
			func(ctx context.Context) rule {
				t := createTask(ctx)
				return rule{
					write: func(ctx context.Context, tx gorp.Tx) error {
						_, err := svc.Task.NewWriter(tx).Apply(
							ctx,
							t.Key,
							task.NewSetAction(task.SetPayload{
								Path:  []string{"config", "auto_start"},
								Value: true,
							}),
						)
						return err
					},
					needed: need{access.ActionUpdate, t.ResourceID()},
				}
			},
		),
		Entry(
			"retrieve on the target of a use link added",
			func(ctx context.Context) rule {
				l := createLabel(ctx)
				r := createRange(ctx, nil)
				return rule{
					write: func(ctx context.Context, tx gorp.Tx) error {
						return svc.Ranger.NewWriter(tx).
							Apply(ctx, r.Key, insertRangeLabel(l.Key))
					},
					granted: []need{{access.ActionUpdate, r.ResourceID()}},
					needed:  need{access.ActionRetrieve, l.ResourceID()},
				}
			},
		),
		Entry(
			"update on the range of a new range key-value pair",
			func(ctx context.Context) rule {
				r := createRange(ctx, nil)
				return rule{
					write: func(ctx context.Context, tx gorp.Tx) error {
						return createPair(ctx, tx, r.Key, "new")
					},
					needed: need{access.ActionUpdate, r.ResourceID()},
				}
			},
		),
		Entry(
			"update on the range of a changed range key-value pair",
			func(ctx context.Context) rule {
				r := createRange(ctx, nil)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return createPair(ctx, tx, r.Key, "stored")
				})).To(Succeed())
				return rule{
					write: func(ctx context.Context, tx gorp.Tx) error {
						return svc.RangeMetadata.NewWriter(tx).Apply(
							ctx,
							metadata.Pair{Range: r.Key, Key: "k"}.GorpKey(),
							metadata.NewSetAction(
								metadata.SetPayload{
									Path:  []string{"value"},
									Value: "changed",
								},
							),
						)
					},
					needed: need{access.ActionUpdate, r.ResourceID()},
				}
			},
		),
		Entry(
			"update on the range of a deleted range key-value pair",
			func(ctx context.Context) rule {
				r := createRange(ctx, nil)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return createPair(ctx, tx, r.Key, "stored")
				})).To(Succeed())
				return rule{
					write: func(ctx context.Context, tx gorp.Tx) error {
						return svc.RangeMetadata.NewWriter(tx).Delete(ctx, r.Key, "k")
					},
					needed: need{access.ActionUpdate, r.ResourceID()},
				}
			},
		),
		Entry("create on the user of a new API key", func(ctx context.Context) rule {
			other := newUser(ctx)
			return rule{
				write: func(ctx context.Context, tx gorp.Tx) error {
					_, _, err := svc.APIKey.NewWriter(tx).
						Create(ctx, other.ResourceID(), "key", apikey.Expiry{})
					return err
				},
				granted: []need{{access.ActionUpdate, other.ResourceID()}},
				needed:  need{access.ActionCreate, other.ResourceID()},
			}
		}),
		Entry("update on the user of a new API key", func(ctx context.Context) rule {
			other := newUser(ctx)
			return rule{
				write: func(ctx context.Context, tx gorp.Tx) error {
					_, _, err := svc.APIKey.NewWriter(tx).
						Create(ctx, other.ResourceID(), "key", apikey.Expiry{})
					return err
				},
				granted: []need{{access.ActionCreate, other.ResourceID()}},
				needed:  need{access.ActionUpdate, other.ResourceID()},
			}
		}),
		Entry(
			"only create on the user of a new avatar",
			func(ctx context.Context) rule {
				other := newUser(ctx)
				return rule{
					write: func(ctx context.Context, tx gorp.Tx) error {
						return svc.Avatar.NewWriter(tx).Remove(ctx, other.ResourceID())
					},
					needed: need{access.ActionCreate, other.ResourceID()},
				}
			},
		),
		Entry(
			"delete on the user of a deleted API key",
			func(ctx context.Context) rule {
				other := newUser(ctx)
				var k apikey.APIKey
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					k, _, err = svc.APIKey.NewWriter(tx).
						Create(ctx, other.ResourceID(), "key", apikey.Expiry{})
					return err
				})).To(Succeed())
				return rule{
					write: func(ctx context.Context, tx gorp.Tx) error {
						return svc.APIKey.NewWriter(tx).Delete(ctx, k.Key)
					},
					needed: need{access.ActionDelete, other.ResourceID()},
				}
			},
		),
		Entry("create on the user of a new password", func(ctx context.Context) rule {
			other := newUser(ctx)
			h := MustSucceed(svc.Password.Hash(ctx, "synnax-password"))
			return rule{
				write: func(ctx context.Context, tx gorp.Tx) error {
					return svc.Password.NewWriter(tx).
						Set(ctx, other.ResourceID(), other.Name, h)
				},
				granted: []need{{access.ActionUpdate, other.ResourceID()}},
				needed:  need{access.ActionCreate, other.ResourceID()},
			}
		}),
		Entry(
			"update on the user of a changed password",
			func(ctx context.Context) rule {
				other := newUser(ctx)
				stored := MustSucceed(svc.Password.Hash(ctx, "stored-password-1"))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Password.NewWriter(tx).
						Set(ctx, other.ResourceID(), other.Name, stored)
				})).To(Succeed())
				changed := MustSucceed(svc.Password.Hash(ctx, "changed-password"))
				return rule{
					write: func(ctx context.Context, tx gorp.Tx) error {
						return svc.Password.NewWriter(tx).SetHash(
							ctx,
							other.ResourceID(),
							changed,
						)
					},
					needed: need{access.ActionUpdate, other.ResourceID()},
				}
			},
		),
		Entry("create on a new child range", func(ctx context.Context) rule {
			parent := createRange(ctx, nil)
			child := newRange(&parent.Key)
			return rule{
				write: func(ctx context.Context, tx gorp.Tx) error {
					return svc.Ranger.NewWriter(tx).Create(ctx, &child)
				},
				granted: []need{{access.ActionUpdate, parent.ResourceID()}},
				needed:  need{access.ActionCreate, child.ResourceID()},
			}
		}),
		Entry("update on the task of a new task config record", func(
			ctx context.Context,
		) rule {
			configs := openConfigs[*taskConfig](ctx)
			t := createTask(ctx)
			return rule{
				write: func(ctx context.Context, tx gorp.Tx) error {
					return configs.NewCreate().
						Entry(&taskConfig{Key: t.Key.String()}).
						Exec(ctx, tx)
				},
				needed: need{access.ActionUpdate, task.ResourceID(t.Key)},
			}
		}),
		Entry("update on the task of a changed task config record", func(
			ctx context.Context,
		) rule {
			configs := openConfigs[*taskConfig](ctx)
			t := createTask(ctx)
			c := taskConfig{Key: t.Key.String()}
			Expect(configs.NewCreate().Entry(&c).Exec(ctx, db)).To(Succeed())
			return rule{
				write: func(ctx context.Context, tx gorp.Tx) error {
					return configs.NewCreate().Entry(&c).Exec(ctx, tx)
				},
				needed: need{access.ActionUpdate, task.ResourceID(t.Key)},
			}
		}),
		Entry(
			"update on the task of a task config record that moves to another table",
			func(ctx context.Context) rule {
				configs := openConfigs[*taskConfig](ctx)
				moved := openConfigs[*movedTaskConfig](ctx)
				t := createTask(ctx)
				c := taskConfig{Key: t.Key.String()}
				Expect(configs.NewCreate().Entry(&c).Exec(ctx, db)).To(Succeed())
				return rule{
					write: func(ctx context.Context, tx gorp.Tx) error {
						if err := configs.NewDelete().
							Where(gorp.MatchKeys[string, *taskConfig](c.Key)).
							Exec(ctx, tx); err != nil {
							return err
						}
						return moved.NewCreate().
							Entry(&movedTaskConfig{taskConfig: c}).
							Exec(ctx, tx)
					},
					needed: need{access.ActionUpdate, task.ResourceID(t.Key)},
				}
			},
		),
		Entry("update on the task of a deleted task config record", func(
			ctx context.Context,
		) rule {
			configs := openConfigs[*taskConfig](ctx)
			t := createTask(ctx)
			k := t.Key.String()
			Expect(configs.NewCreate().
				Entry(&taskConfig{Key: k}).
				Exec(ctx, db)).To(Succeed())
			return rule{
				write: func(ctx context.Context, tx gorp.Tx) error {
					return configs.NewDelete().
						Where(gorp.MatchKeys[string, *taskConfig](k)).
						Exec(ctx, tx)
				},
				needed: need{access.ActionUpdate, task.ResourceID(t.Key)},
			}
		}),
	)

	It(
		"Should not require access on the target of a use link removed",
		func(ctx SpecContext) {
			u := newUser(ctx)
			l := createLabel(ctx)
			r := createRange(ctx, nil, l.Key)
			grant(ctx, u, access.ActionUpdate, r.ResourceID())
			Expect(write(ctx, u, func(ctx context.Context, tx gorp.Tx) error {
				return svc.Ranger.NewWriter(tx).
					Apply(ctx, r.Key, removeRangeLabel(l.Key))
			})).To(Succeed())
		},
	)

	DescribeTable(
		"Should not require access on the target of a link when the write creates or "+
			"deletes the target",
		func(ctx SpecContext, setup func(ctx context.Context) (apply, []need)) {
			u := newUser(ctx)
			f, granted := setup(ctx)
			for _, g := range granted {
				grant(ctx, u, g.action, g.object)
			}
			Expect(write(ctx, u, f)).To(Succeed())
		},
		Entry("a place target created", func(context.Context) (apply, []need) {
			parent := newRange(nil)
			child := newRange(&parent.Key)
			return func(ctx context.Context, tx gorp.Tx) error {
				return svc.Ranger.NewWriter(tx).
					CreateMany(ctx, &[]ranger.Range{parent, child})
			}, []need{
				{access.ActionCreate, parent.ResourceID()},
				{access.ActionCreate, child.ResourceID()},
			}
		}),
		Entry("a place target deleted", func(ctx context.Context) (apply, []need) {
			parent := createRange(ctx, nil)
			child := createRange(ctx, &parent.Key)
			return func(ctx context.Context, tx gorp.Tx) error {
				return svc.Ranger.NewWriter(tx).Delete(ctx, parent.Key)
			}, []need{
				{access.ActionDelete, parent.ResourceID()},
				{access.ActionDelete, child.ResourceID()},
			}
		}),
		Entry("a use target created", func(context.Context) (apply, []need) {
			l := label.Label{
				Key: uuid.New(), Name: uuid.New().String(), Color: labelColor,
			}
			r := newRange(nil, l.Key)
			return func(ctx context.Context, tx gorp.Tx) error {
				if err := svc.Label.NewWriter(tx).Create(ctx, &l); err != nil {
					return err
				}
				return svc.Ranger.NewWriter(tx).Create(ctx, &r)
			}, []need{
				{access.ActionCreate, l.ResourceID()},
				{access.ActionCreate, r.ResourceID()},
			}
		}),
	)

	DescribeTable(
		"Should not require access on the owner of a record when the write creates or "+
			"deletes the owner",
		func(ctx SpecContext, setup func(ctx context.Context) (apply, need)) {
			u := newUser(ctx)
			f, granted := setup(ctx)
			grant(ctx, u, granted.action, granted.object)
			Expect(write(ctx, u, f)).To(Succeed())
		},
		Entry("an owner created", func(context.Context) (apply, need) {
			r := newRange(nil)
			return func(ctx context.Context, tx gorp.Tx) error {
				if err := svc.Ranger.NewWriter(tx).Create(ctx, &r); err != nil {
					return err
				}
				return createPair(ctx, tx, r.Key, "new")
			}, need{access.ActionCreate, r.ResourceID()}
		}),
		Entry("an owner deleted", func(ctx context.Context) (apply, need) {
			r := createRange(ctx, nil)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return createPair(ctx, tx, r.Key, "stored")
			})).To(Succeed())
			return func(ctx context.Context, tx gorp.Tx) error {
				return svc.Ranger.NewWriter(tx).Delete(ctx, r.Key)
			}, need{access.ActionDelete, r.ResourceID()}
		}),
	)

	It("Should let a user write its own API keys", func(ctx SpecContext) {
		u := newUser(ctx)
		var k apikey.APIKey
		Expect(write(ctx, u, func(ctx context.Context, tx gorp.Tx) (err error) {
			k, _, err = svc.APIKey.NewWriter(tx).
				Create(ctx, u.ResourceID(), "own", apikey.Expiry{})
			return err
		})).To(Succeed())
		Expect(write(ctx, u, func(ctx context.Context, tx gorp.Tx) error {
			return svc.APIKey.NewWriter(tx).Delete(ctx, k.Key)
		})).To(Succeed())
	})

	It(
		"Should require update on the user that loses an API key to the subject",
		func(ctx SpecContext) {
			u, other := newUser(ctx), newUser(ctx)
			var k apikey.APIKey
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				k, _, err = svc.APIKey.NewWriter(tx).
					Create(ctx, other.ResourceID(), "key", apikey.Expiry{})
				return err
			})).To(Succeed())
			Expect(write(ctx, u, func(ctx context.Context, tx gorp.Tx) error {
				return gorp.NewUpdate[apikey.Key, *apikey.APIKey]().
					Where(gorp.MatchKeys[apikey.Key, *apikey.APIKey](k.Key)).
					Change(func(_ gorp.Context, k *apikey.APIKey) *apikey.APIKey {
						k.Subject = u.ResourceID()
						return k
					}).
					Exec(ctx, tx)
			})).To(denied(u, access.ActionUpdate, other.ResourceID()))
		},
	)

	DescribeTable(
		"Should name no record in a denial on a record that only Gorp changed and the subject cannot retrieve",
		func(
			ctx SpecContext,
			setup func(ctx context.Context) (apply, resource.ID, access.Action),
		) {
			u := newUser(ctx)
			f, named, action := setup(ctx)
			grant(ctx, u, access.ActionDelete, named)
			Expect(write(ctx, u, f)).To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(fmt.Sprintf(
					"subject %s cannot %s a record that it cannot retrieve: %s",
					u.ResourceID(),
					action,
					access.ErrDenied,
				)),
			))
		},
		Entry(
			"a detached holder",
			func(ctx context.Context) (apply, resource.ID, access.Action) {
				l := createLabel(ctx)
				createRange(ctx, nil, l.Key)
				return func(ctx context.Context, tx gorp.Tx) error {
					return svc.Label.NewWriter(tx).Delete(ctx, l.Key)
				}, l.ResourceID(), access.ActionUpdate
			},
		),
		Entry(
			"a cascaded child",
			func(ctx context.Context) (apply, resource.ID, access.Action) {
				parent := createRange(ctx, nil)
				createRange(ctx, &parent.Key)
				return func(ctx context.Context, tx gorp.Tx) error {
					return svc.Ranger.NewWriter(tx).Delete(ctx, parent.Key)
				}, parent.ResourceID(), access.ActionDelete
			},
		),
	)
	Describe("A compound record", func() {
		var (
			out  channel.Channel
			calc calculation.Calculation
		)
		BeforeEach(func(ctx SpecContext) {
			out = channel.Channel{
				Handle:   "out_" + uuid.New().String()[:8],
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.Channel.NewWriter(tx).Create(ctx, &out); err != nil {
					return err
				}
				calc = calculation.Calculation{
					Output:     out.Key(),
					Expression: "return 2",
				}
				return svc.Calculation.NewWriter(tx).Create(ctx, &calc)
			})).To(Succeed())
		})
		deleteCalc := func(ctx context.Context, tx gorp.Tx) error {
			return svc.Calculation.NewWriter(tx).Delete(ctx, calc.Key)
		}

		It("Should name no record in a denial on a record that it links and the "+
			"subject cannot retrieve", func(ctx SpecContext) {
			u := newUser(ctx)
			grant(ctx, u, access.ActionDelete, calculation.ResourceID(calc.Key))
			Expect(write(ctx, u, deleteCalc)).To(MatchError(fmt.Sprintf(
				"subject %s cannot update a record that it cannot retrieve: %s",
				u.ResourceID(),
				access.ErrDenied,
			)))
		})

		It("Should name a record that it links when the subject can retrieve it", func(
			ctx SpecContext,
		) {
			u := newUser(ctx)
			grant(ctx, u, access.ActionDelete, calculation.ResourceID(calc.Key))
			grant(ctx, u, access.ActionRetrieve, channel.ResourceID(out.Key()))
			Expect(write(ctx, u, deleteCalc)).
				To(denied(u, access.ActionUpdate, channel.ResourceID(out.Key())))
		})
	})

	It("Should roll back every write when access is denied", func(ctx SpecContext) {
		u := newUser(ctx)
		allowed := label.Label{Key: uuid.New(), Name: "allowed", Color: labelColor}
		refused := label.Label{Key: uuid.New(), Name: "refused", Color: labelColor}
		grant(ctx, u, access.ActionCreate, allowed.ResourceID())
		Expect(write(ctx, u, func(ctx context.Context, tx gorp.Tx) error {
			return svc.Label.NewWriter(tx).
				CreateMany(ctx, &[]label.Label{allowed, refused})
		})).To(denied(u, access.ActionCreate, refused.ResourceID()))
		Expect(labelExists(ctx, allowed.Key)).To(BeFalse())
		Expect(labelExists(ctx, refused.Key)).To(BeFalse())
	})

	It(
		"Should return an error for a write to a table with no resource type",
		func(ctx SpecContext) {
			u := newUser(ctx)
			Expect(write(ctx, u, func(ctx context.Context, tx gorp.Tx) error {
				return gorp.NewCreate[string, *unmapped]().
					Entry(&unmapped{Key: "k"}).
					Exec(ctx, tx)
			})).To(MatchError(
				"[bind] - table unmapped has no resource type, and k is placed in 0 " +
					"records",
			))
			Expect(gorp.BindValue(gorp.NewRetrieve[string, *unmapped]().
				Where(gorp.MatchKeys[string, *unmapped]("k")), &unmapped{}).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
		},
	)

	It(
		"Should return an error for a record with no resource type that is placed in "+
			"two records",
		func(ctx SpecContext) {
			u := newUser(ctx)
			first, second := createRange(ctx, nil), createRange(ctx, nil)
			rng := string(resource.TypeRange)
			table := MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[string, *placedTwice]{
					DB: db,
					References: []gorp.Reference[string, *placedTwice]{
						gorp.NewTargetReference(
							gorp.TargetReferenceConfig[string, *placedTwice]{
								Name:     "ranges",
								Tables:   []string{rng},
								OnDelete: gorp.Cascade,
								Kind:     gorp.Place,
								Targets: func(p *placedTwice) []gorp.Target {
									return []gorp.Target{
										gorp.NewTarget(rng, p.First),
										gorp.NewTarget(rng, p.Second),
									}
								},
							},
						),
					},
				}),
			)
			Expect(write(ctx, u, func(ctx context.Context, tx gorp.Tx) error {
				return table.NewCreate().Entry(&placedTwice{
					Key:    "k",
					First:  first.Key.String(),
					Second: second.Key.String(),
				}).Exec(ctx, tx)
			})).To(MatchError(
				"[bind] - table placedTwice has no resource type, and k is placed in " +
					"2 records",
			))
		},
	)

	DescribeTable(
		"Should ignore access that the write itself grants",
		func(ctx SpecContext, stage func(context.Context, gorp.Tx, user.User) error) {
			u := newUser(ctx)
			f := func(ctx context.Context, tx gorp.Tx) error {
				if err := stage(ctx, tx, u); err != nil {
					return err
				}
				l := label.Label{Name: uuid.New().String(), Color: labelColor}
				return svc.Label.NewWriter(tx).Create(ctx, &l)
			}
			Expect(write(ctx, u, f)).To(MatchError(access.ErrDenied))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return stage(ctx, tx, u)
			})).To(Succeed())
			Expect(write(ctx, u, f)).To(Succeed())
		},
		Entry(
			"a policy",
			func(ctx context.Context, tx gorp.Tx, u user.User) error {
				p := policy.Policy{
					Name: uuid.New().String(),
					Role: u.Role,
					Objects: []resource.ID{
						{Type: resource.TypeLabel},
						{Type: resource.TypePolicy},
						{Type: resource.TypeRole},
					},
					Actions: access.AllActions,
				}
				return svc.RBAC.Policy.NewWriter(tx, false).Create(ctx, &p)
			},
		),
		Entry(
			"a role",
			func(ctx context.Context, tx gorp.Tx, u user.User) error {
				return svc.User.NewWriter(tx).
					SetRole(ctx, svc.RBAC.Builtin.OwnerKey, u.Key)
			},
		),
	)

	It(
		"Should require retrieve on a returned record that the write did not change",
		func(ctx SpecContext) {
			u := newUser(ctx)
			l := createLabel(ctx)
			unchanged := func(context.Context, gorp.Tx) error { return nil }
			Expect(writeReturning(ctx, u, unchanged, l.ResourceID())).
				To(denied(u, access.ActionRetrieve, l.ResourceID()))
			grant(ctx, u, access.ActionRetrieve, l.ResourceID())
			Expect(writeReturning(ctx, u, unchanged, l.ResourceID())).To(Succeed())
		},
	)

	It(
		"Should require only create on a returned record that the write created",
		func(ctx SpecContext) {
			u := newUser(ctx)
			l := label.Label{Key: uuid.New(), Name: "returned", Color: labelColor}
			grant(ctx, u, access.ActionCreate, l.ResourceID())
			Expect(writeReturning(ctx, u, func(ctx context.Context, tx gorp.Tx) error {
				return svc.Label.NewWriter(tx).Create(ctx, &l)
			}, l.ResourceID())).To(Succeed())
		},
	)

	It(
		"Should require retrieve on each record that a request names before apply runs",
		func(ctx SpecContext) {
			u := newUser(ctx)
			l := createLabel(ctx)
			ran := false
			write := bind.Write(
				binder,
				func(context.Context, gorp.Tx, namedRequest) (struct{}, error) {
					ran = true
					return struct{}{}, nil
				},
			)
			req := namedRequest{records: []resource.ID{l.ResourceID()}}
			Expect(write(AuthedCtx(ctx, u), req)).
				Error().To(denied(u, access.ActionRetrieve, l.ResourceID()))
			Expect(ran).To(BeFalse())
			grant(ctx, u, access.ActionRetrieve, l.ResourceID())
			MustSucceed(write(AuthedCtx(ctx, u), req))
			Expect(ran).To(BeTrue())
		},
	)

	It(
		"Should name the first named record that the subject cannot retrieve",
		func(ctx SpecContext) {
			u := newUser(ctx)
			seen, hidden := createLabel(ctx), createLabel(ctx)
			grant(ctx, u, access.ActionRetrieve, seen.ResourceID())
			ran := false
			write := bind.Write(
				binder,
				func(context.Context, gorp.Tx, namedRequest) (struct{}, error) {
					ran = true
					return struct{}{}, nil
				},
			)
			req := namedRequest{
				records: []resource.ID{seen.ResourceID(), hidden.ResourceID()},
			}
			Expect(write(AuthedCtx(ctx, u), req)).
				Error().To(denied(u, access.ActionRetrieve, hidden.ResourceID()))
			Expect(ran).To(BeFalse())
		},
	)

	It("Should return the response of apply", func(ctx SpecContext) {
		u := newUser(ctx)
		Expect(bind.Write(
			binder,
			func(context.Context, gorp.Tx, string) (string, error) {
				return "response", nil
			},
		)(AuthedCtx(ctx, u), "request")).To(Equal("response"))
	})

	It(
		"Should return a zero response and roll back when apply fails",
		func(ctx SpecContext) {
			u := newUser(ctx)
			l := label.Label{Key: uuid.New(), Name: "failed", Color: labelColor}
			grant(ctx, u, access.ActionCreate, l.ResourceID())
			failed := errors.New("failed")
			Expect(bind.Write(
				binder,
				func(ctx context.Context, tx gorp.Tx, _ struct{}) (string, error) {
					if err := svc.Label.NewWriter(tx).Create(ctx, &l); err != nil {
						return "", err
					}
					return "response", failed
				},
			)(AuthedCtx(ctx, u), struct{}{})).Error().To(MatchError(failed))
			Expect(labelExists(ctx, l.Key)).To(BeFalse())
		},
	)
})

var _ = Describe("Mirror records", func() {
	It("Should refuse a write that changes only mirror records", func(ctx SpecContext) {
		u := newUser(ctx)
		Expect(write(ctx, u, func(ctx context.Context, tx gorp.Tx) error {
			return gorp.NewCreate[channel.Key, *channel.Tombstone]().
				Entry(&channel.Tombstone{Key: 1, Handle: "orphan"}).
				Exec(ctx, tx)
		})).To(MatchError(
			"[bind] - a write changed mirror records and no record they mirror",
		))
	})

	Describe("Beside a checked change", func() {
		var ch channel.Channel
		BeforeEach(func(ctx SpecContext) {
			ch = channel.Channel{
				Handle:   channeltestutil.UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
		})
		deleteKeepingTombstone := func(ctx context.Context, tx gorp.Tx) error {
			if err := gorp.NewCreate[channel.Key, *channel.Tombstone]().
				Entry(&channel.Tombstone{Key: ch.Key(), Handle: ch.Handle}).
				Exec(ctx, tx); err != nil {
				return err
			}
			return svc.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
		}
		stored := func(ctx SpecContext) (channelStored, tombstoneStored bool) {
			GinkgoHelper()
			channelStored = MustSucceed(
				gorp.NewRetrieve[channel.Key, *channel.Channel]().
					Where(gorp.MatchKeys[channel.Key, *channel.Channel](ch.Key())).
					Exists(ctx, db),
			)
			tombstoneStored = MustSucceed(
				gorp.NewRetrieve[channel.Key, *channel.Tombstone]().
					Where(gorp.MatchKeys[channel.Key, *channel.Tombstone](ch.Key())).
					Exists(ctx, db),
			)
			return channelStored, tombstoneStored
		}

		It("Should need nothing for the mirror when the subject may make the change",
			func(ctx SpecContext) {
				u := newUser(ctx)
				grant(ctx, u, access.ActionDelete, ch.ResourceID())
				Expect(write(ctx, u, deleteKeepingTombstone)).To(Succeed())
				channelStored, tombstoneStored := stored(ctx)
				Expect(channelStored).To(BeFalse())
				Expect(tombstoneStored).To(BeTrue())
			},
		)

		It("Should still check the change beside the mirror", func(ctx SpecContext) {
			u := newUser(ctx)
			Expect(write(ctx, u, deleteKeepingTombstone)).
				To(denied(u, access.ActionDelete, ch.ResourceID()))
			channelStored, tombstoneStored := stored(ctx)
			Expect(channelStored).To(BeTrue())
			Expect(tombstoneStored).To(BeFalse())
		})
	})
})

var _ = Describe("Owned records", func() {
	var (
		owner, other user.User
		proj         project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		owner, other = newUser(ctx), newUser(ctx)
		proj = project.Project{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
		grant(ctx, owner, access.ActionRetrieve, proj.ResourceID())
	})
	createDraft := func(ctx context.Context, by, of user.User) (panel.Panel, error) {
		p := panel.Panel{
			Key:     uuid.New(),
			Name:    "draft",
			Project: &proj.Key,
			Owner:   &of.Key,
		}
		if err := write(ctx, by, func(ctx context.Context, tx gorp.Tx) error {
			return svc.Panel.NewWriter(tx).Create(ctx, &p)
		}); err != nil {
			return panel.Panel{}, err
		}
		return p, nil
	}
	setOwner := func(key panel.Key, to *user.Key) apply {
		return func(ctx context.Context, tx gorp.Tx) error {
			return gorp.NewUpdate[panel.Key, *panel.Panel]().
				Where(gorp.MatchKeys[panel.Key, *panel.Panel](key)).
				Change(func(_ gorp.Context, p *panel.Panel) *panel.Panel {
					p.Owner = to
					return p
				}).
				Exec(ctx, tx)
		}
	}

	It(
		"Should let a user create, edit, and delete its own draft",
		func(ctx SpecContext) {
			p := MustSucceed(createDraft(ctx, owner, owner))
			Expect(write(ctx, owner, func(ctx context.Context, tx gorp.Tx) error {
				return svc.Panel.NewWriter(tx).Apply(
					ctx,
					p.Key,
					panel.NewSetAction(panel.SetPayload{Path: []string{"name"}, Value: "x"}),
				)
			})).To(Succeed())
			Expect(write(ctx, owner, func(ctx context.Context, tx gorp.Tx) error {
				return svc.Panel.NewWriter(tx).Delete(ctx, p.Key)
			})).To(Succeed())
		},
	)

	It("Should require retrieve on the project of an own draft", func(ctx SpecContext) {
		Expect(createDraft(ctx, other, other)).
			Error().To(denied(other, access.ActionRetrieve, proj.ResourceID()))
	})

	It("Should require create to make a draft for another user", func(ctx SpecContext) {
		Expect(createDraft(ctx, owner, other)).
			Error().To(MatchError(access.ErrDenied))
	})

	It(
		"Should require update to edit the draft of another user",
		func(ctx SpecContext) {
			grant(ctx, other, access.ActionRetrieve, proj.ResourceID())
			grant(ctx, owner, access.ActionUpdate, proj.ResourceID())
			p := MustSucceed(createDraft(ctx, other, other))
			Expect(write(ctx, owner, func(ctx context.Context, tx gorp.Tx) error {
				return svc.Panel.NewWriter(tx).Delete(ctx, p.Key)
			})).To(denied(owner, access.ActionDelete, p.ResourceID()))
		},
	)

	It("Should require the usual access to share an own draft", func(ctx SpecContext) {
		p := MustSucceed(createDraft(ctx, owner, owner))
		Expect(write(ctx, owner, setOwner(p.Key, nil))).
			To(denied(owner, access.ActionUpdate, p.ResourceID()))
	})

	It("Should require the usual access to take the draft of another user", func(
		ctx SpecContext,
	) {
		grant(ctx, other, access.ActionRetrieve, proj.ResourceID())
		p := MustSucceed(createDraft(ctx, other, other))
		Expect(write(ctx, owner, setOwner(p.Key, &owner.Key))).
			To(denied(owner, access.ActionUpdate, p.ResourceID()))
	})

	It("Should require the usual access to give a draft away", func(ctx SpecContext) {
		p := MustSucceed(createDraft(ctx, owner, owner))
		grant(ctx, owner, access.ActionRetrieve, other.ResourceID())
		Expect(write(ctx, owner, setOwner(p.Key, &other.Key))).
			To(denied(owner, access.ActionUpdate, p.ResourceID()))
	})
})

// A rack holds the Driver role, which can edit every device and no project.
var _ = Describe("Carried records", func() {
	var (
		rck            rack.Rack
		stand3, stand4 project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		rck = rack.Rack{
			Name: "rack-" + uuid.New().String(),
			Integrations: []rack.Integration{
				rack.IntegrationNI, rack.IntegrationEtherCAT,
			},
		}
		stand3 = project.Project{Name: uuid.New().String()}
		stand4 = project.Project{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Rack.NewWriter(tx).Create(ctx, &rck); err != nil {
				return err
			}
			w := svc.Project.NewWriter(tx)
			if err := w.Create(ctx, &stand3); err != nil {
				return err
			}
			return w.Create(ctx, &stand4)
		})).To(Succeed())
	})
	createChassis := func(ctx context.Context, p *project.Key) chassis.Chassis {
		GinkgoHelper()
		c := chassis.Chassis{
			Rack:         rck.Key,
			Name:         "PXIe-1071 " + uuid.New().String(),
			Serial:       uuid.New().String(),
			ResourceName: uuid.New().String(),
			Model:        "PXIe-1071",
			Project:      p,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NI.Chassis.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		return c
	}
	newModule := func(in *chassis.Key, p *project.Key) device.Device {
		return device.Device{
			Key:          uuid.New(),
			Rack:         rck.Key,
			Name:         "PXI-6255 " + uuid.New().String(),
			Serial:       new(uuid.New().String()),
			ResourceName: uuid.New().String(),
			Model:        "PXI-6255",
			Chassis:      in,
			Project:      p,
		}
	}
	store := func(d device.Device) apply {
		return func(ctx context.Context, tx gorp.Tx) error {
			return svc.NI.Devices.NewWriter(tx).Create(ctx, &d)
		}
	}
	createModule := func(
		ctx context.Context, in *chassis.Key, p *project.Key,
	) device.Device {
		GinkgoHelper()
		d := newModule(in, p)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return store(d)(ctx, tx)
		})).To(Succeed())
		return d
	}
	edit := func(key device.Key, acts ...device.Action) apply {
		return func(ctx context.Context, tx gorp.Tx) error {
			return svc.NI.Devices.NewWriter(tx).Apply(ctx, key, acts...)
		}
	}
	moveTo := func(key device.Key, to chassis.Key) apply {
		return edit(key, device.NewSetAction(
			device.SetPayload{Path: []string{"chassis"}, Value: to},
		))
	}
	projectOf := func(ctx context.Context, key device.Key) *project.Key {
		GinkgoHelper()
		var d device.Device
		Expect(svc.NI.Devices.NewRetrieve().
			Where(device.MatchKeys(key)).
			Entry(&d).
			Exec(ctx, db)).To(Succeed())
		return d.Project
	}
	deniedUpdate := func(object resource.ID) OmegaMatcher {
		return SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring(
				"%s cannot update %s", rck.ResourceID(), object,
			)),
		)
	}

	It("Should let a rack add a module to a chassis in a project", func(
		ctx SpecContext,
	) {
		d := newModule(new(createChassis(ctx, &stand3.Key).Key), nil)
		Expect(writeAs(ctx, rck.ResourceID(), store(d))).To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand3.Key))
	})

	It("Should let a rack add a slave to a master in a project", func(
		ctx SpecContext,
	) {
		m := master.Master{
			Rack:      rck.Key,
			Name:      "EtherCAT eth0",
			Interface: "e" + uuid.New().String()[:8],
			Project:   &stand3.Key,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.EtherCAT.Masters.NewWriter(tx).Create(ctx, &m)
		})).To(Succeed())
		s := slave.Slave{Rack: rck.Key, Name: "EL3102", Serial: 1001, Master: m.Key}
		Expect(writeAs(
			ctx,
			rck.ResourceID(),
			func(ctx context.Context, tx gorp.Tx) error {
				return svc.EtherCAT.Slaves.NewWriter(tx).Create(ctx, &s)
			},
		)).To(Succeed())
		Expect(s.Project).To(Equal(&stand3.Key))
	})

	It("Should let a rack move a module to a chassis in another project", func(
		ctx SpecContext,
	) {
		from, to := createChassis(ctx, &stand3.Key), createChassis(ctx, &stand4.Key)
		d := createModule(ctx, &from.Key, nil)
		Expect(writeAs(ctx, rck.ResourceID(), moveTo(d.Key, to.Key))).To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand4.Key))
	})

	It("Should let a rack delete a module of a chassis in a project", func(
		ctx SpecContext,
	) {
		d := createModule(ctx, new(createChassis(ctx, &stand3.Key).Key), nil)
		Expect(writeAs(
			ctx,
			rck.ResourceID(),
			func(ctx context.Context, tx gorp.Tx) error {
				return svc.NI.Devices.NewWriter(tx).Delete(ctx, d.Key)
			},
		)).To(Succeed())
	})

	It("Should require update on the project to add a device with no chassis", func(
		ctx SpecContext,
	) {
		Expect(writeAs(ctx, rck.ResourceID(), store(newModule(nil, &stand3.Key)))).
			To(deniedUpdate(stand3.ResourceID()))
	})

	It("Should require update on the project of a module in a Core-wide chassis", func(
		ctx SpecContext,
	) {
		d := createModule(ctx, new(createChassis(ctx, nil).Key), &stand3.Key)
		Expect(writeAs(ctx, rck.ResourceID(), edit(d.Key, device.NewRemoveAction(
			device.RemovePayload{Key: "project"},
		)))).To(deniedUpdate(stand3.ResourceID()))
	})

	It("Should let a rack move a module with its own project to a chassis", func(
		ctx SpecContext,
	) {
		d := createModule(ctx, new(createChassis(ctx, nil).Key), &stand3.Key)
		to := createChassis(ctx, &stand4.Key)
		Expect(writeAs(ctx, rck.ResourceID(), moveTo(d.Key, to.Key))).To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand4.Key))
	})

	It("Should require update on the project that a chassis takes a module from", func(
		ctx SpecContext,
	) {
		c := createChassis(ctx, nil)
		d := createModule(ctx, &c.Key, &stand3.Key)
		u := newUser(ctx)
		grant(ctx, u, access.ActionRetrieve, stand3.ResourceID())
		grant(
			ctx,
			u,
			access.ActionUpdate,
			c.ResourceID(),
			d.ResourceID(),
			stand4.ResourceID(),
		)
		Expect(write(ctx, u, func(ctx context.Context, tx gorp.Tx) error {
			return svc.NI.Chassis.NewWriter(tx).Apply(ctx, c.Key, chassis.NewSetAction(
				chassis.SetPayload{Path: []string{"project"}, Value: stand4.Key},
			))
		})).To(denied(u, access.ActionUpdate, stand3.ResourceID()))
	})

	It("Should require update on the project to move the chassis", func(
		ctx SpecContext,
	) {
		c := createChassis(ctx, nil)
		createModule(ctx, &c.Key, nil)
		Expect(writeAs(
			ctx,
			rck.ResourceID(),
			func(ctx context.Context, tx gorp.Tx) error {
				return svc.NI.Chassis.NewWriter(tx).Apply(
					ctx,
					c.Key,
					chassis.NewSetAction(
						chassis.SetPayload{
							Path: []string{"project"}, Value: stand3.Key,
						},
					),
				)
			},
		)).To(deniedUpdate(stand3.ResourceID()))
	})

	It("Should require update on each module that moves with its chassis", func(
		ctx SpecContext,
	) {
		c := createChassis(ctx, nil)
		d := createModule(ctx, &c.Key, nil)
		u := newUser(ctx)
		grant(ctx, u, access.ActionRetrieve, d.ResourceID())
		grant(ctx, u, access.ActionUpdate, c.ResourceID(), stand3.ResourceID())
		move := func(ctx context.Context, tx gorp.Tx) error {
			return svc.NI.Chassis.NewWriter(tx).Apply(ctx, c.Key, chassis.NewSetAction(
				chassis.SetPayload{Path: []string{"project"}, Value: stand3.Key},
			))
		}
		Expect(write(ctx, u, move)).To(denied(u, access.ActionUpdate, d.ResourceID()))
		grant(ctx, u, access.ActionUpdate, d.ResourceID())
		Expect(write(ctx, u, move)).To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand3.Key))
	})

	It("Should not name a module that the user cannot retrieve", func(
		ctx SpecContext,
	) {
		c := createChassis(ctx, nil)
		createModule(ctx, &c.Key, nil)
		u := newUser(ctx)
		grant(ctx, u, access.ActionUpdate, c.ResourceID(), stand3.ResourceID())
		Expect(write(ctx, u, func(ctx context.Context, tx gorp.Tx) error {
			return svc.NI.Chassis.NewWriter(tx).Apply(ctx, c.Key, chassis.NewSetAction(
				chassis.SetPayload{Path: []string{"project"}, Value: stand3.Key},
			))
		})).To(MatchError(fmt.Sprintf(
			"subject %s cannot update a record that it cannot retrieve: %s",
			u.ResourceID(),
			access.ErrDenied,
		)))
	})

	It("Should let a user delete a chassis of a project with its modules", func(
		ctx SpecContext,
	) {
		c := createChassis(ctx, &stand3.Key)
		d := createModule(ctx, &c.Key, nil)
		u := newUser(ctx)
		grant(
			ctx,
			u,
			access.ActionDelete,
			c.ResourceID(),
			d.ResourceID(),
			resource.ID{Type: resource.TypeStatus},
		)
		grant(ctx, u, access.ActionUpdate, rck.ResourceID(), stand3.ResourceID())
		Expect(write(ctx, u, func(ctx context.Context, tx gorp.Tx) error {
			return svc.NI.Chassis.NewWriter(tx).Delete(ctx, c.Key)
		})).To(Succeed())
	})
})

var _ = Describe("Records placed in owned records", func() {
	var (
		rck, other rack.Rack
		cert       certificate.Certificate
	)
	BeforeEach(func(ctx SpecContext) {
		rck = rack.Rack{Name: "rack-" + uuid.New().String()}
		other = rack.Rack{Name: "rack-" + uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.Rack.NewWriter(tx)
			if err := w.Create(ctx, &rck); err != nil {
				return err
			}
			if err := w.Create(ctx, &other); err != nil {
				return err
			}
			cert = certificate.Certificate{Variant: certificate.FileCertificate{
				Base: certificate.Base{Name: uuid.New().String()},
				Path: "/var/lib/synnax/driver.der",
				Rack: rck.Key,
			}}
			return svc.Certificate.NewWriter(tx).Create(ctx, &cert, nil)
		})).To(Succeed())
	})
	newStatus := func() status.Status[any] {
		return status.Status[any]{
			Owner:   new(cert.ResourceID()),
			Name:    "expiry",
			Variant: status.VariantSuccess,
			Message: "valid",
			Time:    telem.Now(),
		}
	}
	setStatus := func(st *status.Status[any]) apply {
		return func(ctx context.Context, tx gorp.Tx) error {
			return svc.Status.NewWriter(tx).Set(ctx, st)
		}
	}
	deniedUpdate := func(subject resource.ID) OmegaMatcher {
		return SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring(
				"%s cannot update %s",
				subject,
				cert.ResourceID(),
			)),
		)
	}

	It("Should let a rack place a status in a certificate that it owns",
		func(ctx SpecContext) {
			st := newStatus()
			Expect(writeAs(ctx, rck.ResourceID(), setStatus(&st))).To(Succeed())
		},
	)

	It("Should let a rack take a status out of a certificate that it owns",
		func(ctx SpecContext) {
			st := newStatus()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return setStatus(&st)(ctx, tx)
			})).To(Succeed())
			Expect(
				writeAs(
					ctx,
					rck.ResourceID(),
					func(ctx context.Context, tx gorp.Tx) error {
						return svc.Status.NewWriter(tx).Delete(ctx, st.Key)
					},
				),
			).To(Succeed())
		},
	)

	It("Should require update to place a status in a certificate of another rack",
		func(ctx SpecContext) {
			st := newStatus()
			Expect(writeAs(ctx, other.ResourceID(), setStatus(&st))).
				To(deniedUpdate(other.ResourceID()))
		},
	)
})

var _ = Describe("Vouched records", func() {
	var (
		rck rack.Rack
		key secret.Key
	)
	newRack := func(ctx SpecContext) rack.Rack {
		GinkgoHelper()
		r := rack.Rack{
			Name:         "rack-" + uuid.New().String(),
			Integrations: []rack.Integration{environment.Integration},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Rack.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		return r
	}
	BeforeEach(func(ctx SpecContext) {
		rck = newRack(ctx)
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: uuid.New().String()},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Secret.NewWriter(tx).Create(ctx, &s, []byte("sift-api-key"))
		})).To(Succeed())
		key = s.Base().Key
	})
	siftEnvironment := func() environment.Environment {
		var e environment.Environment
		e.SetDefaults()
		e.Key = uuid.New()
		e.Rack = rck.Key
		e.Name = "sift " + e.Key.String()
		e.Address = xnet.Address{Host: "grpc-api.siftstack.com"}
		e.APIKey = &key
		return e
	}
	createEnvironment := func(e *environment.Environment) apply {
		return func(ctx context.Context, tx gorp.Tx) error {
			return svc.Sift.Environments.NewWriter(tx).Create(ctx, e)
		}
	}

	It("Should deny a rack that makes a record use a secret", func(ctx SpecContext) {
		e := siftEnvironment()
		Expect(writeAs(ctx, rck.ResourceID(), createEnvironment(&e))).To(SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring(
				"subject %s cannot make a record use %s",
				rck.ResourceID(),
				secret.ResourceID(key),
			)),
		))
	})

	It("Should let a user make a record use a secret", func(ctx SpecContext) {
		u := newUser(ctx)
		grant(
			ctx,
			u,
			access.ActionCreate,
			resource.ID{Type: resource.TypeSiftEnvironment},
		)
		grant(ctx, u, access.ActionCreate, resource.ID{Type: resource.TypeStatus})
		grant(ctx, u, access.ActionUpdate, rck.ResourceID())
		grant(ctx, u, access.ActionRetrieve, secret.ResourceID(key))
		e := siftEnvironment()
		Expect(write(ctx, u, createEnvironment(&e))).To(Succeed())
	})

	// opcServer returns a server on rck that signs with client and trusts trusted.
	opcServer := func(client *certificate.Key, trusted certificate.Key) opcua.Server {
		var ch opcua.SecuredChannel
		ch.SetDefaults()
		ch.Policy = opcua.SecurityPolicyBasic256Sha256
		ch.ClientCertificate = client
		ch.ServerTrust = opcua.Trust{Variant: opcua.PinnedTrust{Certificate: trusted}}
		var conn opcua.Connection
		conn.SetDefaults()
		conn.Endpoint = "opc.tcp://plc:4840"
		conn.Auth = opcua.Auth{Variant: opcua.AnonymousAuth{}}
		conn.Security = opcua.Security{Variant: opcua.SignSecurity{SecuredChannel: ch}}
		return opcua.Server{
			Key:        uuid.New(),
			Rack:       rck.Key,
			Name:       "plc " + uuid.New().String(),
			Connection: conn,
		}
	}
	createServer := func(s *opcua.Server) apply {
		return func(ctx context.Context, tx gorp.Tx) error {
			return svc.OPCUA.Servers.NewWriter(tx).Create(ctx, s)
		}
	}
	// createCertificate creates a stored certificate, with its private key when keyPEM
	// is not empty.
	createCertificate := func(ctx SpecContext, certPEM, keyPEM string) certificate.Key {
		GinkgoHelper()
		c := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: uuid.New().String()},
			Pem:  certPEM,
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Certificate.NewWriter(tx).Create(ctx, &c, []byte(keyPEM))
		})).To(Succeed())
		return c.Base().Key
	}
	// serverTrusting returns a server that trusts a stored certificate with no
	// private key and presents the Driver certificate.
	serverTrusting := func(ctx SpecContext) opcua.Server {
		GinkgoHelper()
		certPEM, _ := certtestutil.NewPair()
		return opcServer(nil, createCertificate(ctx, certPEM, ""))
	}

	It("Should deny a rack that makes a record use a certificate with a private key",
		func(ctx SpecContext) {
			certPEM, keyPEM := certtestutil.NewPair()
			client := createCertificate(ctx, certPEM, keyPEM)
			trustedPEM, _ := certtestutil.NewPair()
			s := opcServer(&client, createCertificate(ctx, trustedPEM, ""))
			Expect(writeAs(ctx, rck.ResourceID(), createServer(&s))).To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(
					"subject %s cannot make a record use %s",
					rck.ResourceID(),
					certificate.ResourceID(client),
				)),
			))
		},
	)

	It("Should let a rack make a record use a certificate with no private key",
		func(ctx SpecContext) {
			s := serverTrusting(ctx)
			Expect(writeAs(ctx, rck.ResourceID(), createServer(&s))).To(Succeed())
		},
	)

	It("Should let a rack change a record that already uses a secret", func(
		ctx SpecContext,
	) {
		e := siftEnvironment()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return createEnvironment(&e)(ctx, tx)
		})).To(Succeed())
		Expect(
			writeAs(ctx, rck.ResourceID(), func(ctx context.Context, tx gorp.Tx) error {
				return svc.Sift.Environments.NewWriter(tx).Apply(
					ctx,
					e.Key,
					environment.NewSetAction(environment.SetPayload{
						Path:  []string{"name"},
						Value: "renamed",
					}),
				)
			}),
		).To(Succeed())
	})

	Describe("Moves", func() {
		var other rack.Rack
		BeforeEach(func(ctx SpecContext) { other = newRack(ctx) })
		create := func(ctx SpecContext, f apply) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error { return f(ctx, tx) })).
				To(Succeed())
		}
		moveEnvironment := func(key environment.Key) apply {
			return func(ctx context.Context, tx gorp.Tx) error {
				return svc.Sift.Environments.NewWriter(tx).Apply(
					ctx,
					key,
					environment.NewSetAction(environment.SetPayload{
						Path:  []string{"rack"},
						Value: other.Key,
					}),
				)
			}
		}
		moveServer := func(key opcua.Key) apply {
			return func(ctx context.Context, tx gorp.Tx) error {
				return svc.OPCUA.Servers.NewWriter(tx).Apply(
					ctx,
					key,
					opcua.NewSetAction(opcua.SetPayload{
						Path:  []string{"rack"},
						Value: other.Key,
					}),
				)
			}
		}
		deniedMove := func() OmegaMatcher {
			return SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(
					"subject %s cannot move a record that uses %s onto a rack",
					other.ResourceID(),
					secret.ResourceID(key),
				)),
			)
		}

		It("Should deny a rack that moves a record that uses a secret onto itself",
			func(ctx SpecContext) {
				e := siftEnvironment()
				create(ctx, createEnvironment(&e))
				Expect(writeAs(ctx, other.ResourceID(), moveEnvironment(e.Key))).
					To(deniedMove())
			},
		)

		// createAlertTask creates an alert task on rck, then applies acts to it.
		createAlertTask := func(ctx SpecContext, acts ...task.Action) task.Task {
			GinkgoHelper()
			t := task.Task{
				Type: pagerduty.AlertTaskType,
				Rack: new(rck.Key),
				Name: uuid.New().String(),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.Task.NewWriter(tx)
				if err := w.Create(ctx, &t); err != nil || len(acts) == 0 {
					return err
				}
				_, err := w.Apply(ctx, t.Key, acts...)
				return err
			})).To(Succeed())
			return t
		}
		moveTask := func(key task.Key) apply {
			return func(ctx context.Context, tx gorp.Tx) error {
				_, err := svc.Task.NewWriter(tx).Apply(
					ctx,
					key,
					task.NewSetAction(task.SetPayload{
						Path:  []string{"rack"},
						Value: other.Key,
					}),
				)
				return err
			}
		}

		It(
			"Should deny a rack that moves a task whose config uses a secret onto itself",
			func(ctx SpecContext) {
				t := createAlertTask(ctx, task.NewSetAction(task.SetPayload{
					Path:  []string{"config", "routing_key"},
					Value: key.String(),
				}))
				Expect(writeAs(ctx, other.ResourceID(), moveTask(t.Key))).
					To(deniedMove())
			},
		)

		It("Should let a rack move a task whose config uses no secret onto itself",
			func(ctx SpecContext) {
				t := createAlertTask(ctx)
				Expect(writeAs(ctx, other.ResourceID(), moveTask(t.Key))).To(Succeed())
			},
		)

		It("Should refuse a rack that creates over a record that uses a secret", func(
			ctx SpecContext,
		) {
			e := siftEnvironment()
			create(ctx, createEnvironment(&e))
			moved := e
			moved.Rack = other.Key
			Expect(writeAs(ctx, other.ResourceID(), createEnvironment(&moved))).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("%s already exists", e.Key)),
				))
		})

		It("Should let a rack move a record that uses no secret onto itself", func(
			ctx SpecContext,
		) {
			s := opcServer(nil, uuid.Nil())
			s.Connection.Security = opcua.Security{Variant: opcua.NoneSecurity{}}
			create(ctx, createServer(&s))
			Expect(writeAs(ctx, other.ResourceID(), moveServer(s.Key))).To(Succeed())
		})

		It(
			"Should deny a rack that moves a record that uses a certificate with a "+
				"private key onto itself",
			func(ctx SpecContext) {
				certPEM, keyPEM := certtestutil.NewPair()
				client := createCertificate(ctx, certPEM, keyPEM)
				trustedPEM, _ := certtestutil.NewPair()
				s := opcServer(&client, createCertificate(ctx, trustedPEM, ""))
				create(ctx, createServer(&s))
				Expect(writeAs(ctx, other.ResourceID(), moveServer(s.Key))).
					To(SatisfyAll(
						MatchError(access.ErrDenied),
						MatchError(ContainSubstring(
							"subject %s cannot move a record that uses %s onto a rack",
							other.ResourceID(),
							certificate.ResourceID(client),
						)),
					))
			},
		)

		It(
			"Should let a rack move a record that uses a certificate with no private key "+
				"onto itself",
			func(ctx SpecContext) {
				s := serverTrusting(ctx)
				create(ctx, createServer(&s))
				Expect(
					writeAs(ctx, other.ResourceID(), moveServer(s.Key)),
				).To(Succeed())
			},
		)
	})
})

var _ = Describe("Shipped records", func() {
	var (
		u    user.User
		proj project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		u = newUser(ctx)
		proj = project.Project{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
		grant(ctx, u, access.ActionCreate, resource.ID{Type: resource.TypeLog})
		grant(ctx, u, access.ActionUpdate, proj.ResourceID())
	})
	createLog := func(style text.Ref) apply {
		return func(ctx context.Context, tx gorp.Tx) error {
			l := defaults.Fill(log.Log{
				Project:   &proj.Key,
				Name:      "log",
				TextStyle: style,
			})
			return svc.Log.NewWriter(tx).Create(ctx, &l)
		}
	}

	It("Should let a user with no policy on one use it", func(ctx SpecContext) {
		Expect(write(ctx, u, createLog(texttestutil.Builtin("Heading")))).To(Succeed())
	})

	It("Should let a user with no policy on one retrieve it", func(ctx SpecContext) {
		heading := text.Builtins()[1].ResourceID()
		other := text.ResourceID(uuid.New())
		var allowed []bool
		MustSucceed(bind.Read(binder, func(
			_ context.Context,
			snap bind.Snapshot,
			_ struct{},
		) (struct{}, error) {
			allowed = []bool{snap.Allowed(heading), snap.Allowed(other)}
			return struct{}{}, snap.Enforce(heading)
		})(AuthedCtx(ctx, u), struct{}{}))
		Expect(allowed).To(Equal([]bool{true, false}))
	})

	It("Should require update to change one", func(ctx SpecContext) {
		heading := text.Builtins()[1]
		Expect(write(ctx, u, func(ctx context.Context, tx gorp.Tx) error {
			return svc.Text.NewWriter(tx).Apply(
				ctx,
				heading.Key,
				text.NewSetAction(text.SetPayload{Path: []string{"size"}, Value: 20}),
			)
		})).To(denied(u, access.ActionUpdate, heading.ResourceID()))
	})

	It("Should require retrieve to use another record of the same type", func(
		ctx SpecContext,
	) {
		style := texttestutil.Create(ctx, db, svc.Text, text.Style{
			Name:   uuid.New().String(),
			Size:   20,
			Weight: 700,
		})
		Expect(write(ctx, u, createLog(texttestutil.Ref(style)))).To(
			denied(u, access.ActionRetrieve, text.ResourceID(style.Key)),
		)
	})
})

var _ = Describe("WritePrepared", func() {
	It("Should pass what prepare returns to apply", func(ctx SpecContext) {
		u := newUser(ctx)
		Expect(bind.WritePrepared(
			binder,
			func(_ context.Context, req string) (string, error) {
				return req + " prepared", nil
			},
			func(_ context.Context, _ gorp.Tx, _, prepared string) (string, error) {
				return prepared, nil
			},
		)(AuthedCtx(ctx, u), "request")).To(Equal("request prepared"))
	})
	It("Should return the error of prepare without running apply", func(
		ctx SpecContext,
	) {
		u := newUser(ctx)
		failed := errors.New("failed")
		applied := false
		Expect(bind.WritePrepared(
			binder,
			func(context.Context, string) (string, error) { return "", failed },
			func(context.Context, gorp.Tx, string, string) (string, error) {
				applied = true
				return "response", nil
			},
		)(AuthedCtx(ctx, u), "request")).Error().To(MatchError(failed))
		Expect(applied).To(BeFalse())
	})
})

var _ = Describe("WriteRetrievable", func() {
	It("Should pass apply what the subject can retrieve", func(ctx SpecContext) {
		u := newUser(ctx)
		seen, hidden := createLabel(ctx), createLabel(ctx)
		grant(ctx, u, access.ActionRetrieve, seen.ResourceID())
		Expect(bind.WriteRetrievable(
			binder,
			func(
				_ context.Context,
				_ gorp.Tx,
				retrievable bind.Retrievable,
				_ string,
			) ([]bool, error) {
				return []bool{
					retrievable(seen.ResourceID()),
					retrievable(hidden.ResourceID()),
				}, nil
			},
		)(AuthedCtx(ctx, u), "request")).To(Equal([]bool{true, false}))
	})
})

var _ = Describe("WriteRights", func() {
	It("Should pass apply the rights of the subject", func(ctx SpecContext) {
		u := newUser(ctx)
		seen, hidden := createLabel(ctx), createLabel(ctx)
		grant(ctx, u, access.ActionRetrieve, seen.ResourceID())
		Expect(bind.WriteRights(
			binder,
			func(
				_ context.Context,
				_ gorp.Tx,
				rights rbac.Rights,
				_ string,
			) ([]bool, error) {
				return []bool{
					rights.Allows(access.ActionRetrieve, seen.ResourceID()),
					rights.Allows(access.ActionUpdate, seen.ResourceID()),
					rights.Allows(access.ActionRetrieve, hidden.ResourceID()),
				}, nil
			},
		)(AuthedCtx(ctx, u), "request")).To(Equal([]bool{true, false, false}))
	})
})

// rehearsal is a request that rehearses when it is true.
type rehearsal bool

func (r rehearsal) Rehearses() bool { return bool(r) }

var _ = Describe("Rehearsal", func() {
	createLabelIn := func(l label.Label) func(
		context.Context, gorp.Tx, rehearsal,
	) (label.Label, error) {
		return func(
			ctx context.Context,
			tx gorp.Tx,
			_ rehearsal,
		) (label.Label, error) {
			err := svc.Label.NewWriter(tx).Create(ctx, &l)
			return l, err
		}
	}
	exists := func(ctx SpecContext, l label.Label) bool {
		GinkgoHelper()
		return MustSucceed(svc.Label.NewRetrieve().
			Where(label.MatchKeys(l.Key)).
			Exists(ctx, db))
	}

	DescribeTable("Should return the response, and store it unless it rehearses",
		func(ctx SpecContext, rehearse rehearsal, stored bool) {
			u := newUser(ctx)
			grant(ctx, u, access.ActionCreate, resource.ID{Type: resource.TypeLabel})
			key := uuid.New()
			l := label.Label{Key: key, Name: key.String(), Color: labelColor}
			res := MustSucceed(bind.Write(binder, createLabelIn(l))(
				AuthedCtx(ctx, u), rehearse,
			))
			Expect(res.Key).To(Equal(l.Key))
			Expect(exists(ctx, l)).To(Equal(stored))
		},
		Entry("a write", rehearsal(false), true),
		Entry("a rehearsal", rehearsal(true), false),
	)

	It("Should deny a rehearsal of a write that the user cannot make", func(
		ctx SpecContext,
	) {
		l := label.Label{Key: uuid.New(), Name: "denied", Color: labelColor}
		Expect(bind.Write(binder, createLabelIn(l))(
			AuthedCtx(ctx, newUser(ctx)), rehearsal(true),
		)).Error().To(MatchError(access.ErrDenied))
	})
})

var _ = Describe("RehearseRetrievable", func() {
	createLabelAs := func(
		ctx context.Context,
		tx gorp.Tx,
		_ bind.Retrievable,
		l label.Label,
	) (label.Label, error) {
		err := svc.Label.NewWriter(tx).Create(ctx, &l)
		return l, err
	}

	It("Should return the error that the write fails with", func(ctx SpecContext) {
		u := newUser(ctx)
		l := label.Label{Key: uuid.New(), Name: "denied", Color: labelColor}
		rehearse := bind.RehearseRetrievable(binder, createLabelAs)
		rehearsed := rehearse(AuthedCtx(ctx, u), l)
		Expect(rehearsed).To(MatchError(access.ErrDenied))
		Expect(bind.WriteRetrievable(binder, createLabelAs)(AuthedCtx(ctx, u), l)).
			Error().To(MatchError(rehearsed.Error()))
	})

	It("Should roll back a write that passes its checks", func(ctx SpecContext) {
		u := newUser(ctx)
		grant(ctx, u, access.ActionCreate, resource.ID{Type: resource.TypeLabel})
		l := label.Label{Key: uuid.New(), Name: "rehearsed", Color: labelColor}
		Expect(bind.RehearseRetrievable(binder, createLabelAs)(AuthedCtx(ctx, u), l)).
			To(Succeed())
		Expect(svc.Label.NewRetrieve().
			Where(label.MatchKeys(l.Key)).
			Exists(ctx, db)).To(BeFalse())
	})
})

var _ = Describe("RehearseRights", func() {
	createLabelAs := func(
		ctx context.Context,
		tx gorp.Tx,
		rights rbac.Rights,
		l label.Label,
	) (label.Label, error) {
		GinkgoHelper()
		Expect(rights.Allows(access.ActionCreate, l.ResourceID())).To(
			Equal(l.Name == "allowed"),
		)
		return l, svc.Label.NewWriter(tx).Create(ctx, &l)
	}

	It("Should return the error that the write fails with, or roll back", func(
		ctx SpecContext,
	) {
		u := newUser(ctx)
		rehearse := bind.RehearseRights(binder, createLabelAs)
		Expect(rehearse(AuthedCtx(ctx, u), label.Label{
			Key: uuid.New(), Name: "denied", Color: labelColor,
		})).To(MatchError(access.ErrDenied))
		grant(ctx, u, access.ActionCreate, resource.ID{Type: resource.TypeLabel})
		l := label.Label{Key: uuid.New(), Name: "allowed", Color: labelColor}
		Expect(rehearse(AuthedCtx(ctx, u), l)).To(Succeed())
		Expect(labelExists(ctx, l.Key)).To(BeFalse())
	})
})

var _ = Describe("DryRun", func() {
	It("Should return what a write returns, store nothing, and need no right", func(
		ctx SpecContext,
	) {
		l := MustSucceed(bind.DryRun(binder, func(
			ctx context.Context,
			tx gorp.Tx,
			_ rbac.Rights,
			l label.Label,
		) (label.Label, error) {
			err := svc.Label.NewWriter(tx).Create(ctx, &l)
			return l, err
		})(AuthedCtx(ctx, newUser(ctx)), label.Label{Name: "dry", Color: labelColor}))
		Expect(l.Key).ToNot(BeZero())
		Expect(labelExists(ctx, l.Key)).To(BeFalse())
	})

	It("Should return the error of the write", func(ctx SpecContext) {
		failed := errors.New("failed")
		Expect(bind.DryRun(binder, func(
			context.Context, gorp.Tx, rbac.Rights, label.Label,
		) (label.Label, error) {
			return label.Label{Name: "partial"}, failed
		})(AuthedCtx(ctx, newUser(ctx)), label.Label{})).Error().To(MatchError(failed))
	})
})

var _ = Describe("Redact", func() {
	var (
		subject = user.ResourceID(uuid.New())
		shown   = label.ResourceID(uuid.New())
		hidden  = label.ResourceID(uuid.New())
	)
	visible := func(id resource.ID) bool { return id == shown }

	It("Should return an error that is not a denial", func() {
		err := errors.New("failed")
		Expect(bind.Redact(err, visible)).To(BeIdenticalTo(err))
	})

	It("Should return a denial when nothing is hidden", func() {
		err := access.Denied(subject, access.ActionUpdate, hidden)
		Expect(bind.Redact(err, nil)).To(Equal(err))
	})

	It("Should return a denial on a record that visible shows", func() {
		err := access.Denied(subject, access.ActionUpdate, shown)
		Expect(bind.Redact(err, visible)).To(Equal(err))
	})

	It("Should name no record in a denial on a record that visible hides", func() {
		denied := access.Denied(subject, access.ActionUpdate, hidden)
		redacted := bind.Redact(denied, visible)
		Expect(redacted).To(MatchError(fmt.Sprintf(
			"subject %s cannot update a record that it cannot retrieve: %s",
			subject,
			access.ErrDenied,
		)))
		Expect(redacted).To(MatchError(access.ErrDenied))
		_, named := errors.AsType[access.DeniedError](redacted)
		Expect(named).To(BeFalse())
	})
})

var _ = Describe("WriteUnchecked", func() {
	It("Should commit the writes of apply", func(ctx SpecContext) {
		l := MustSucceed(bind.WriteUnchecked(
			db,
			func(ctx context.Context, tx gorp.Tx, l label.Label) (label.Label, error) {
				err := svc.Label.NewWriter(tx).Create(ctx, &l)
				return l, err
			},
		)(ctx, label.Label{Name: uuid.New().String(), Color: labelColor}))
		Expect(labelExists(ctx, l.Key)).To(BeTrue())
	})
	It("Should roll back the writes and return a zero response on an error", func(
		ctx SpecContext,
	) {
		failed := errors.New("failed")
		var created label.Label
		// Error also asserts that the response is zero.
		Expect(bind.WriteUnchecked(
			db,
			func(ctx context.Context, tx gorp.Tx, l label.Label) (label.Label, error) {
				if err := svc.Label.NewWriter(tx).Create(ctx, &l); err != nil {
					return l, err
				}
				created = l
				return l, failed
			},
		)(ctx, label.Label{Name: uuid.New().String(), Color: labelColor})).Error().To(MatchError(failed))
		Expect(created.Key).ToNot(BeZero())
		Expect(labelExists(ctx, created.Key)).To(BeFalse())
	})
})

var _ = Describe("WriteUncheckedPrepared", func() {
	It("Should commit what apply writes with the result of prepare", func(
		ctx SpecContext,
	) {
		l := MustSucceed(bind.WriteUncheckedPrepared(
			db,
			func(_ context.Context, name string) (label.Label, error) {
				return label.Label{Name: name, Color: labelColor}, nil
			},
			func(
				ctx context.Context, tx gorp.Tx, _ string, l label.Label,
			) (label.Label, error) {
				err := svc.Label.NewWriter(tx).Create(ctx, &l)
				return l, err
			},
		)(ctx, uuid.New().String()))
		Expect(labelExists(ctx, l.Key)).To(BeTrue())
	})
	It("Should return the error of prepare without running apply", func(
		ctx SpecContext,
	) {
		failed := errors.New("failed")
		applied := false
		Expect(bind.WriteUncheckedPrepared(
			db,
			func(context.Context, string) (string, error) { return "", failed },
			func(context.Context, gorp.Tx, string, string) (string, error) {
				applied = true
				return "response", nil
			},
		)(ctx, "request")).Error().To(MatchError(failed))
		Expect(applied).To(BeFalse())
	})
})

// insertRangeLabel returns the action that adds the label to a range.
func insertRangeLabel(l label.Key) ranger.Action {
	return ranger.NewInsertAction(ranger.InsertPayload{
		Path:  []string{"labels"},
		Value: l.String(),
	})
}

// removeRangeLabel returns the action that removes the label from a range.
func removeRangeLabel(l label.Key) ranger.Action {
	return ranger.NewRemoveAction(ranger.RemovePayload{
		Path: []string{"labels"},
		Key:  l.String(),
	})
}
