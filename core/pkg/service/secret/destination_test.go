// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

// wire is a record that sends a secret to a host, and may use another wire, its peer.
type wire struct {
	Key    string     `json:"key"`
	Host   string     `json:"host"`
	Name   string     `json:"name"`
	Peer   string     `json:"peer"`
	Secret secret.Key `json:"secret"`
}

func (w *wire) GorpKey() string { return w.Key }

func (w *wire) EncodeOrc(o *orc.Writer) error {
	for _, v := range []string{w.Key, w.Host, w.Name, w.Peer} {
		o.String(v)
	}
	o.Write(w.Secret[:])
	return nil
}

func (w *wire) DecodeOrc(r *orc.Reader) (err error) {
	for _, v := range []*string{&w.Key, &w.Host, &w.Name, &w.Peer} {
		if *v, err = r.String(); err != nil {
			return err
		}
	}
	_, err = r.Read(w.Secret[:])
	return err
}

var _ = Describe("Destination", func() {
	var (
		e     *env
		wires *gorp.Table[string, *wire]
		key   secret.Key
	)
	record := gorp.Target{Table: string(resource.TypeDevice), Key: "a"}
	errKey := errors.New("bad key")
	BeforeEach(func(ctx SpecContext) {
		e = newEnv(ctx)
		key = e.createStored(ctx, "Password", "value").Base().Key
		wires = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *wire]{
			DB:   e.db,
			Name: string(resource.TypeDevice),
			References: []gorp.Reference[string, *wire]{
				gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *wire, secret.Key]{
					Name:     "secret",
					Table:    string(resource.TypeSecret),
					OnDelete: gorp.Restrict,
					Kind:     gorp.Use,
					Targets:  func(w *wire) []secret.Key { return []secret.Key{w.Secret} },
				}),
				gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *wire, string]{
					Name:     "peer",
					Table:    string(resource.TypeDevice),
					OnDelete: gorp.Restrict,
					Kind:     gorp.Use,
					Targets: func(w *wire) []string {
						if w.Peer == "" {
							return nil
						}
						return []string{w.Peer}
					},
				}),
			},
		}))
		Expect(wires.NewCreate().
			Entry(&wire{Key: "a", Host: "plant", Name: "Plant", Secret: key}).
			Exec(ctx, e.db)).To(Succeed())
	})
	destination := func() secret.Destination {
		return secret.NewDestination(
			resource.TypeDevice,
			wires,
			func(id resource.ID) (string, error) {
				if id.Key == "" {
					return "", errKey
				}
				return id.Key, nil
			},
			func(w *wire) { w.Name = "" },
		)
	}
	// redirects sets the record under target to w, and returns what the write
	// redirects.
	redirects := func(
		ctx SpecContext,
		w wire,
		target gorp.Target,
		d secret.Destination,
	) ([]gorp.Target, error) {
		GinkgoHelper()
		f := MustSucceed(secret.Redirects(e.db, d))
		tx := DeferClose(e.db.OpenTx())
		w.Secret = key
		match := gorp.MatchKeys[string, *wire](w.Key)
		if MustSucceed(wires.NewRetrieve().Where(match).Exists(ctx, tx)) {
			Expect(wires.NewUpdate().Where(match).
				ChangeErr(func(gorp.Context, *wire) (*wire, error) { return &w, nil }).
				Exec(ctx, tx)).To(Succeed())
		} else {
			Expect(wires.NewCreate().Entry(&w).Exec(ctx, tx)).To(Succeed())
		}
		return f(ctx, tx, target)
	}

	Describe("NewDestination", func() {
		It("Should redirect a record with a change to any other field", func(
			ctx SpecContext,
		) {
			w := wire{Key: "a", Host: "other", Name: "Plant"}
			Expect(redirects(ctx, w, record, destination())).To(ConsistOf(record))
		})

		It("Should not redirect a record with a change to a stripped field", func(
			ctx SpecContext,
		) {
			w := wire{Key: "a", Host: "plant", Name: "Other"}
			Expect(redirects(ctx, w, record, destination())).To(BeEmpty())
		})

		It("Should redirect a record that is not in the database yet", func(
			ctx SpecContext,
		) {
			b := gorp.Target{Table: record.Table, Key: "b"}
			w := wire{Key: "b", Host: "plant", Name: "Plant"}
			Expect(redirects(ctx, w, b, destination())).To(ConsistOf(b))
		})

		It("Should return the error of a key that does not parse", func(
			ctx SpecContext,
		) {
			Expect(redirects(
				ctx,
				wire{Key: "a", Host: "other"},
				gorp.Target{Table: record.Table},
				destination(),
			)).Error().To(MatchError(errKey))
		})
	})

	Describe("OfUsers", func() {
		It("Should redirect the records that use the changed record", func(
			ctx SpecContext,
		) {
			Expect(wires.NewCreate().
				Entry(&wire{Key: "b", Host: "plant", Peer: "a", Secret: key}).
				Exec(ctx, e.db)).To(Succeed())
			w := wire{Key: "a", Host: "other"}
			Expect(redirects(ctx, w, record, destination().OfUsers())).
				To(ConsistOf(gorp.Target{Table: record.Table, Key: "b"}))
		})
	})

	Describe("NoDestination", func() {
		It("Should redirect nothing", func(ctx SpecContext) {
			w := wire{Key: "a", Host: "other"}
			Expect(redirects(ctx, w, record, secret.NoDestination(record.Table))).
				To(BeEmpty())
		})
	})

	Describe("Redirects", func() {
		It("Should redirect nothing for a table with no destination", func(
			ctx SpecContext,
		) {
			w := wire{Key: "a", Host: "other"}
			Expect(redirects(
				ctx, w, gorp.Target{Table: "label", Key: "a"}, destination(),
			)).To(BeEmpty())
		})

		It("Should refuse a table that uses secrets and declares no destination",
			func() {
				Expect(secret.Redirects(e.db)).Error().To(MatchError(
					ContainSubstring(
						"table device uses secrets and declares no destination",
					),
				))
			},
		)
	})
})
