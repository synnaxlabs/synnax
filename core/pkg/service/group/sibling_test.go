// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// member stands in for a record of the channel scope, which takes a handle in a group.
type member struct {
	Key    string    `json:"key"    msgpack:"key"`
	Group  group.Key `json:"group"  msgpack:"group"`
	Handle string    `json:"handle" msgpack:"handle"`
}

func (m member) GorpKey() string { return m.Key }

func (m member) EncodeOrc(w *orc.Writer) error {
	w.String(m.Key)
	w.Write(m.Group[:])
	w.String(m.Handle)
	return nil
}

func (m *member) DecodeOrc(r *orc.Reader) error {
	var err error
	if m.Key, err = r.String(); err != nil {
		return err
	}
	if _, err = r.Read(m.Group[:]); err != nil {
		return err
	}
	m.Handle, err = r.String()
	return err
}

var _ = Describe("NewMemberIndex", func() {
	var (
		db      *gorp.DB
		svc     *group.Service
		members *gorp.Table[string, *member]
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(group.OpenService(
			ctx,
			group.ServiceConfig{DB: db},
		))
		members = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *member]{
			DB:   db,
			Name: "member",
			Indexes: []gorp.Index[string, *member]{group.NewMemberIndex(
				resource.TypeChannel,
				func(m *member) group.Sibling {
					return group.Sibling{Parent: m.Group, Name: m.Handle}
				},
			)},
		}))
	})
	folder := func(ctx context.Context, name string, parent *group.Key) group.Group {
		GinkgoHelper()
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(group.ResourceID(*parent))
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	create := func(ctx context.Context, m member) error {
		return members.NewCreate().Entry(&m).Exec(ctx, db)
	}

	It("Should refuse a member whose handle a folder of its scope holds in its group",
		func(ctx SpecContext) {
			stand := folder(ctx, "stand", nil)
			Expect(create(ctx, member{Key: "1", Handle: "stand"})).
				To(MatchError(query.ErrUniqueViolation))
			Expect(create(ctx, member{Key: "2", Group: stand.Key, Handle: "pt"})).
				To(Succeed())
		})

	It("Should take a member whose handle a folder holds in another group", func(
		ctx SpecContext,
	) {
		plant := folder(ctx, "plant", nil)
		folder(ctx, "stand", &plant.Key)
		Expect(create(ctx, member{Key: "1", Handle: "stand"})).To(Succeed())
	})

	It("Should take a member whose handle is only the name of a folder", func(
		ctx SpecContext,
	) {
		stand := folder(ctx, "stand-3", nil)
		Expect(create(ctx, member{Key: "1", Handle: "stand-3"})).To(Succeed())
		Expect(create(ctx, member{Key: "2", Handle: stand.Handle})).
			To(MatchError(query.ErrUniqueViolation))
	})

	It(
		"Should refuse a second member of one handle in one group",
		func(ctx SpecContext) {
			Expect(create(ctx, member{Key: "1", Group: uuid.Nil(), Handle: "pt"})).
				To(Succeed())
			Expect(create(ctx, member{Key: "2", Group: uuid.Nil(), Handle: "pt"})).
				To(MatchError(query.ErrUniqueViolation))
		},
	)

	It("Should name the handle space of its scope and the sibling in a clash",
		func(ctx SpecContext) {
			stand := folder(ctx, "stand", nil)
			Expect(create(ctx, member{Key: "1", Group: stand.Key, Handle: "pt"})).
				To(Succeed())
			err := create(ctx, member{Key: "2", Group: stand.Key, Handle: "pt"})
			clash := MustBeOK(errors.AsType[gorp.UniqueError](err))
			Expect(clash.Space).To(Equal("handle.group.channel"))
			Expect(clash.Value).To(Equal(group.Sibling{Parent: stand.Key, Name: "pt"}))
		})
})
