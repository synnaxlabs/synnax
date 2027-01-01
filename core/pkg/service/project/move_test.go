// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package project_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/encoding/orc"
	. "github.com/synnaxlabs/x/testutil"
)

// moveEntry is a record that belongs to a project, as a schematic does.
type moveEntry struct {
	Key     uuid.UUID
	Project *project.Key
}

func (e *moveEntry) GorpKey() uuid.UUID { return e.Key }

func (e *moveEntry) EncodeOrc(w *orc.Writer) error {
	w.Write(e.Key[:])
	w.Bool(e.Project != nil)
	if e.Project != nil {
		w.Write(e.Project[:])
	}
	return nil
}

func (e *moveEntry) DecodeOrc(r *orc.Reader) error {
	if _, err := r.Read(e.Key[:]); err != nil {
		return err
	}
	has, err := r.Bool()
	if err != nil || !has {
		return err
	}
	e.Project = new(project.Key)
	_, err = r.Read(e.Project[:])
	return err
}

var _ = Describe("Move", func() {
	var (
		table *gorp.Table[uuid.UUID, *moveEntry]
		p     project.Key
		other project.Key
	)

	BeforeEach(func(ctx SpecContext) {
		table = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *moveEntry]{
			DB: db,
		}))
		DeferCleanup(table.Close)
		p = uuid.New()
		other = uuid.New()
	})

	create := func(ctx SpecContext, proj *project.Key) *moveEntry {
		GinkgoHelper()
		e := &moveEntry{Key: uuid.New(), Project: proj}
		Expect(table.NewCreate().Entry(e).Exec(ctx, db)).To(Succeed())
		return e
	}

	move := func(ctx SpecContext, keys ...uuid.UUID) ([]uuid.UUID, error) {
		var moved []uuid.UUID
		err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			moved, err = project.Move(
				ctx, tx, table, p, keys,
				func(e *moveEntry) **project.Key { return &e.Project },
			)
			return err
		})
		return moved, err
	}

	retrieve := func(ctx SpecContext, k uuid.UUID) *moveEntry {
		GinkgoHelper()
		var e *moveEntry
		Expect(table.NewRetrieve().
			Where(gorp.MatchKeys[uuid.UUID, *moveEntry](k)).
			Entry(&e).
			Exec(ctx, db)).To(Succeed())
		return e
	}

	It(
		"Should move a record with no project and return its key",
		func(ctx SpecContext) {
			e := create(ctx, nil)
			Expect(move(ctx, e.Key)).To(Equal([]uuid.UUID{e.Key}))
			Expect(retrieve(ctx, e.Key).Project).To(Equal(&p))
		},
	)

	It("Should move a record in another project and return its key", func(
		ctx SpecContext,
	) {
		e := create(ctx, &other)
		Expect(move(ctx, e.Key)).To(Equal([]uuid.UUID{e.Key}))
		Expect(retrieve(ctx, e.Key).Project).To(Equal(&p))
	})

	It("Should not return a record that is already in the project", func(
		ctx SpecContext,
	) {
		in := create(ctx, &p)
		out := create(ctx, &other)
		Expect(move(ctx, in.Key, out.Key)).To(Equal([]uuid.UUID{out.Key}))
		Expect(retrieve(ctx, in.Key).Project).To(Equal(&p))
	})

	It("Should skip a key that does not exist", func(ctx SpecContext) {
		e := create(ctx, nil)
		Expect(move(ctx, uuid.New(), e.Key)).To(Equal([]uuid.UUID{e.Key}))
	})

	It("Should move nothing for no keys", func(ctx SpecContext) {
		e := create(ctx, &other)
		Expect(move(ctx)).To(BeEmpty())
		Expect(retrieve(ctx, e.Key).Project).To(Equal(&other))
	})
})
