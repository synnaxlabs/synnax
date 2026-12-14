// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package enumeration_test

import (
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

type light struct {
	Key     string
	Enum    enumeration.Key
	Entries []string
}

func (l light) GorpKey() string { return l.Key }

func (l light) EncodeOrc(w *orc.Writer) error {
	w.String(l.Key)
	w.Write(l.Enum[:])
	w.Uint32(uint32(len(l.Entries)))
	for _, e := range l.Entries {
		w.String(e)
	}
	return nil
}

func (l *light) DecodeOrc(r *orc.Reader) (err error) {
	if l.Key, err = r.String(); err != nil {
		return err
	}
	if _, err = r.Read(l.Enum[:]); err != nil {
		return err
	}
	n, err := r.Uint32()
	if err != nil {
		return err
	}
	l.Entries = make([]string, n)
	for i := range l.Entries {
		if l.Entries[i], err = r.String(); err != nil {
			return err
		}
	}
	return nil
}

var lightConfig = enumeration.ReferenceConfig[string, *light]{
	Name:    "enum",
	Targets: func(l *light) []enumeration.Key { return []enumeration.Key{l.Enum} },
	Entries: func(l *light, _ enumeration.Key) []enumeration.EntryRef {
		refs := make([]enumeration.EntryRef, len(l.Entries))
		for i, e := range l.Entries {
			path := []string{"entries", strconv.Itoa(i)}
			refs[i] = enumeration.EntryRef{Path: path, Key: e}
		}
		return refs
	},
}

var _ = Describe("EntryKeys", func() {
	It("Should return the key of each entry", func() {
		Expect(enumeration.EntryKeys(enumeration.Enumeration{
			Entries: []enumeration.Entry{{Key: "closed"}, {Key: "open"}},
		})).To(Equal(set.New("closed", "open")))
	})

	It("Should return an empty set for an enumeration with no entries", func() {
		Expect(enumeration.EntryKeys(enumeration.Enumeration{})).To(BeEmpty())
	})
})

var _ = Describe("NewReference", func() {
	var (
		db     *gorp.DB
		svc    *enumeration.Service
		lights *gorp.Table[string, *light]
		valve  enumeration.Enumeration
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}))
		lights = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *light]{
			DB:   db,
			Name: "light",
			References: []gorp.Reference[string, *light]{
				enumeration.NewReference(svc, lightConfig),
			},
		}))
		valve = enumeration.Enumeration{
			Name: "Valve",
			Entries: []enumeration.Entry{
				{Key: "closed", Value: 0, Name: "Closed"},
				{Key: "open", Value: 1, Name: "Open"},
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return createOne(ctx, svc.NewWriter(tx), &valve)
		})).To(Succeed())
	})
	create := func(ctx SpecContext, l light) error {
		return lights.NewCreate().Entry(&l).Exec(ctx, db)
	}

	It("Should allow entries of the enumeration", func(ctx SpecContext) {
		Expect(create(ctx, light{
			Key:     "l1",
			Enum:    valve.Key,
			Entries: []string{"closed", "open"},
		})).To(Succeed())
	})

	It("Should refuse an entry that the enumeration lacks", func(ctx SpecContext) {
		Expect(create(ctx, light{
			Key:     "l1",
			Enum:    valve.Key,
			Entries: []string{"open", "stuck"},
		})).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(
				`entries.1: enumeration "Valve" has no entry "stuck": validation error`,
			),
		))
	})

	It("Should refuse an enumeration that does not exist", func(ctx SpecContext) {
		missing := uuid.New()
		Expect(create(ctx, light{Key: "l1", Enum: missing})).To(MatchError(
			ContainSubstring("enum: enumeration %s does not exist", missing),
		))
	})

	It("Should keep an enumeration from being deleted while an entry uses it", func(
		ctx SpecContext,
	) {
		Expect(create(ctx, light{Key: "l1", Enum: valve.Key})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, valve.Key)
		})).To(MatchError(ContainSubstring("because light l1 references it")))
	})
})
