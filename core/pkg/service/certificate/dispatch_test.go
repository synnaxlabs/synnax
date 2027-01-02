// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate_test

import (
	"context"
	"crypto/ecdsa"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

func set(path string, value any) certificate.Action {
	return certificate.NewSetAction(
		certificate.SetPayload{Path: []string{path}, Value: value},
	)
}

var _ = Describe("Dispatch", func() {
	type frame = actions.Scoped[certificate.Key, certificate.Action]
	var (
		e *env
		c certificate.Certificate
	)
	write := func(ctx context.Context, fn func(certificate.Writer) error) error {
		return e.write(ctx, func(w certificate.Writer) error {
			return fn(w.WithDispatchKey("dk"))
		})
	}
	apply := func(ctx context.Context, acts ...certificate.Action) error {
		return write(ctx, func(w certificate.Writer) error {
			_, err := w.Apply(ctx, c.Base().Key, acts...)
			return err
		})
	}
	record := func() *Recorder[certificate.Key, certificate.Action] {
		rec := &Recorder[certificate.Key, certificate.Action]{}
		DeferCleanup(e.svc.Actions().OnChange(rec.Record))
		return rec
	}
	BeforeEach(func(ctx SpecContext) {
		e = newEnv(ctx, telem.Hour)
		key := newKey()
		c = e.create(
			ctx,
			stored("Before", newCertificate(key, "a", time.Hour)),
			encodeKey(key),
		)
	})

	It("Should store the edited name and rename the status", func(ctx SpecContext) {
		Expect(apply(ctx, set("name", "After"))).To(Succeed())
		got := e.retrieve(ctx, c.Base().Key)
		Expect(got.Base().Name).To(Equal("After"))
		Expect(storedOf(got).Pem).
			To(Equal(storedOf(c).Pem))
		Expect(e.expiry(ctx, c.Base().Key).Name).To(Equal("After"))
	})

	Describe("PEM replace", func() {
		replace := func(pem string) certificate.Action {
			return certificate.NewReplacePemAction(
				certificate.ReplacePemPayload{Pem: pem},
			)
		}
		var key *ecdsa.PrivateKey
		BeforeEach(func(ctx SpecContext) {
			key = newKey()
			c = e.create(
				ctx,
				stored("Replaced", newCertificate(key, "a", time.Hour)),
				encodeKey(key),
			)
		})

		It("Should store the PEM and the details of its leaf", func(ctx SpecContext) {
			pem := newCertificate(key, "b", 2*time.Hour)
			Expect(apply(ctx, replace(pem))).To(Succeed())
			got := storedOf(e.retrieve(ctx, c.Base().Key))
			Expect(got.Pem).To(Equal(pem))
			Expect(got.Details.Subject).To(ContainSubstring("b"))
			Expect(got.PrivateKey).To(Equal(storedOf(c).PrivateKey))
		})

		It("Should broadcast a PEM change with the PEM", func(ctx SpecContext) {
			rec := record()
			pem := newCertificate(key, "b", 2*time.Hour)
			var added []certificate.Action
			Expect(write(ctx, func(w certificate.Writer) error {
				var err error
				added, err = w.Apply(ctx, c.Base().Key, replace(pem))
				return err
			})).To(Succeed())
			got := storedOf(e.retrieve(ctx, c.Base().Key))
			changed := []certificate.Action{certificate.NewPemChangedAction(
				certificate.PemChangedPayload{Pem: got.Pem, Details: got.Details},
			)}
			frames := rec.Snapshot()
			Expect(frames).To(HaveLen(1))
			Expect(frames[0].Actions).To(Equal(changed))
			Expect(added).To(Equal(changed))
		})

		DescribeTable(
			"Should refuse a replace",
			func(ctx SpecContext, act func() certificate.Action, matcher string) {
				Expect(apply(ctx, act())).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(matcher)),
				))
				Expect(e.retrieve(ctx, c.Base().Key)).To(Equal(c))
			},
			Entry(
				"whose leaf does not match the private key",
				func() certificate.Action {
					return replace(newCertificate(newKey(), "b", time.Hour))
				},
				"pem: must match the saved private key",
			),
			Entry("that a client sends as a PEM change", func() certificate.Action {
				return certificate.NewPemChangedAction(certificate.PemChangedPayload{})
			}, "a PEM change"),
			Entry("with an empty PEM", func() certificate.Action {
				return replace("")
			}, "must be PEM text that starts with -----BEGIN CERTIFICATE-----"),
			Entry("whose first certificate is cut", func() certificate.Action {
				return replace(
					newCertificate(key, "b", time.Hour)[:200] + "\n" +
						newCertificate(key, "c", time.Hour),
				)
			}, "pem: is damaged or incomplete. Copy the whole certificate again."),
			Entry("with a PEM that holds a private key", func() certificate.Action {
				return replace(string(encodeKey(newKey())))
			}, "contains a private key. Remove it, and keep only certificates."),
		)

		It(
			"Should replace the leaf of a certificate with no private key",
			func(ctx SpecContext) {
				trusted := newCertificate(newKey(), "a", time.Hour)
				c = e.create(ctx, stored("Trusted", trusted), nil)
				pem := newCertificate(newKey(), "b", time.Hour)
				Expect(apply(ctx, replace(pem))).To(Succeed())
				Expect(storedOf(e.retrieve(ctx, c.Base().Key)).Pem).To(Equal(pem))
			},
		)

		It("Should refuse a replace on a file certificate", func(ctx SpecContext) {
			c = e.create(ctx, file("Plant", coreRack), nil)
			Expect(apply(ctx, replace(newCertificate(newKey(), "b", time.Hour)))).
				To(MatchError(ContainSubstring("must be stored to replace the PEM")))
			Expect(e.retrieve(ctx, c.Base().Key)).To(Equal(c))
		})
	})

	DescribeTable(
		"Should refuse an edit",
		func(
			ctx SpecContext,
			act certificate.Action,
			matcher string,
		) {
			err := apply(ctx, act)
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(err).To(MatchError(ContainSubstring(matcher)))
			Expect(e.retrieve(ctx, c.Base().Key)).To(Equal(c))
		},
		Entry(
			"of the chain",
			set("pem", "x"),
			`[pem]: the path names no editable field`,
		),
		Entry(
			"of the private key",
			set("private_key", nil),
			`[private_key]: the path names no editable field`,
		),
		Entry(
			"of the source",
			set("source", "file"),
			`[source]: the path names no editable field`,
		),
		Entry(
			"that creates the certificate",
			certificate.NewCreateAction(certificate.CreatePayload{}),
			"a certificate create",
		),
	)

	It("Should refuse an empty name", func(ctx SpecContext) {
		Expect(apply(ctx, set("name", ""))).
			To(MatchError(ContainSubstring("name: required")))
		Expect(e.retrieve(ctx, c.Base().Key)).To(Equal(c))
	})

	It("Should broadcast a create with the certificate", func(ctx SpecContext) {
		rec := record()
		created := certificate.Certificate{Variant: certificate.FileCertificate{
			Base: certificate.Base{Name: "Created"},
			Path: "/etc/plant.pem",
			Rack: coreRack,
		}}
		Expect(write(ctx, func(w certificate.Writer) error {
			return w.Create(ctx, &created, nil)
		})).To(Succeed())
		frames := rec.Snapshot()
		Expect(frames).To(HaveLen(1))
		Expect(frames[0].DispatchKey).To(Equal("dk"))
		Expect(frames[0].Actions).To(Equal([]certificate.Action{
			certificate.NewCreateAction(
				certificate.CreatePayload{Certificate: created},
			),
		}))
	})

	It(
		"Should broadcast an applied batch with its dispatch key",
		func(ctx SpecContext) {
			rec := record()
			Expect(apply(ctx, set("name", "After"))).To(Succeed())
			frames := rec.Snapshot()
			Expect(frames).To(Equal([]frame{{
				Key:         c.Base().Key,
				DispatchKey: "dk",
				Seq:         frames[0].Seq,
				ID:          frames[0].ID,
				Actions:     []certificate.Action{set("name", "After")},
			}, {
				Key:     c.Base().Key,
				Seq:     frames[1].Seq,
				ID:      frames[1].ID,
				Actions: []certificate.Action{set("handle", "after")},
			}}))
		},
	)

	It("Should broadcast the set that a rename applies", func(ctx SpecContext) {
		rec := record()
		Expect(e.write(ctx, func(w certificate.Writer) error {
			return w.Rename(ctx, c.Base().Key, "After")
		})).To(Succeed())
		frames := rec.Snapshot()
		Expect(frames).To(HaveLen(2))
		Expect(frames[0].Actions).To(Equal([]certificate.Action{set("name", "After")}))
		Expect(
			frames[1].Actions,
		).To(Equal([]certificate.Action{set("handle", "after")}))
	})
})
