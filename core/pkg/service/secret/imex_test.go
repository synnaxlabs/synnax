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
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/secret/versions"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	var e *env
	BeforeEach(func(ctx SpecContext) { e = newEnv(ctx) })
	read := func(text string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(text), &env)).To(Succeed())
		return env
	}
	importOne := func(
		ctx SpecContext,
		env imex.Envelope,
		opts imex.ImportOptions,
	) (id resource.ID, err error) {
		write, err := e.svc.Decode(ctx, env)
		if err != nil {
			return resource.ID{}, err
		}
		opts.Tree = true
		err = e.db.WithTx(ctx, func(tx gorp.Tx) error {
			id, err = write(ctx, tx, opts)
			return err
		})
		return id, err
	}
	const (
		stored = `{"version":1,"type":"secret","name":"Password","source":"stored"}`
		file   = `{"version":1,"type":"secret","name":"Client key","source":"file",` +
			`"filename":"key.pem"}`
	)

	It("Should report the form of its files", func() {
		Expect(e.svc.Type()).To(Equal(resource.TypeSecret))
		Expect(e.svc.Match(map[string]any{"name": "Main"})).To(BeFalse())
		Expect(e.svc.RequiresLinks()).To(BeFalse())
		Expect(e.svc.Format("")).To(SatisfyAll(
			HaveField("Type", resource.TypeSecret),
			HaveField("Version", versions.Latest),
			HaveField("Updates", true),
		))
	})

	It("Should refuse a file that is not in a tree", func(ctx SpecContext) {
		id := e.createStored(ctx, "Password", "hunter2").ResourceID()
		write := MustSucceed(e.svc.Decode(ctx, read(stored)))
		tx := DeferClose(e.db.OpenTx())
		Expect(write(ctx, tx, imex.ImportOptions{Record: &id})).Error().
			To(MatchError(ContainSubstring("cannot be imported by itself")))
	})

	Describe("Export", func() {
		It("Should hold the name and the source of a stored secret, and no value", func(
			ctx SpecContext,
		) {
			s := e.createStored(ctx, "Password", "hunter2")
			env := MustSucceed(e.svc.Export(ctx, e.db, s.ResourceID()))
			text := string(MustSucceed(json.Marshal(env)))
			Expect(text).ToNot(ContainSubstring("hunter2"))
			Expect(text).To(MatchJSON(`{"version":1,"type":"secret",` +
				`"name":"Password","source":"stored"}`))
		})

		It("Should hold the filename of a file secret, and no rack", func(
			ctx SpecContext,
		) {
			s := e.createFile(ctx, "Client key", "key.pem", otherRack)
			env := MustSucceed(e.svc.Export(ctx, e.db, s.ResourceID()))
			Expect(string(MustSucceed(json.Marshal(env)))).To(MatchJSON(
				`{"version":1,"type":"secret","name":"Client key","source":"file",` +
					`"filename":"key.pem"}`,
			))
		})
	})

	Describe("Import of a new record", func() {
		It("Should refuse a stored secret and name it", func(ctx SpecContext) {
			Expect(importOne(ctx, read(stored), imex.ImportOptions{})).Error().To(
				SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(`no secret is named "Password"`)),
				),
			)
		})

		It("Should make a file secret on the rack of the options", func(
			ctx SpecContext,
		) {
			id := MustSucceed(importOne(ctx, read(file), imex.ImportOptions{
				Rack: otherRack.ResourceID(),
			}))
			got := e.retrieve(ctx, MustSucceed(uuid.Parse(id.Key)))
			Expect(got.Variant).To(Equal(secret.FileSecret{
				Key: got.Base().Key, Handle: "client_key", Name: "Client key",
				Updated:  e.now,
				Filename: "key.pem",
				Rack:     otherRack,
			}))
		})

		It("Should ask for a rack that the options do not name", func(
			ctx SpecContext,
		) {
			Expect(importOne(ctx, read(file), imex.ImportOptions{})).Error().To(
				SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("rack: pick the rack")),
				),
			)
		})
	})

	Describe("Import over a record", func() {
		It("Should keep the value and the time of a stored secret", func(
			ctx SpecContext,
		) {
			s := e.createStored(ctx, "Token", "hunter2")
			before := e.now
			e.now += telem.TimeStamp(telem.Second)
			id := s.ResourceID()
			Expect(importOne(ctx, read(stored), imex.ImportOptions{Record: &id})).
				To(Equal(id))
			got := e.retrieve(ctx, s.Base().Key)
			Expect(got.Base().Name).To(Equal("Password"))
			Expect(got.Base().Updated).To(Equal(before))
			Expect(e.svc.Reveal(ctx, e.db, s.Base().Key)).To(Equal(
				map[secret.Key][]byte{s.Base().Key: []byte("hunter2")},
			))
		})

		DescribeTable("Should keep the rack of a file secret",
			func(ctx SpecContext, filename string, passed telem.TimeSpan) {
				s := e.createFile(ctx, "Client key", filename, otherRack)
				before := e.now
				e.now += telem.TimeStamp(telem.Second)
				id := s.ResourceID()
				Expect(importOne(ctx, read(file), imex.ImportOptions{
					Record: &id, Rack: coreRack.ResourceID(),
				})).To(Equal(id))
				Expect(e.retrieve(ctx, s.Base().Key).Variant).To(Equal(
					secret.FileSecret{
						Key:      s.Base().Key,
						Handle:   "client_key",
						Name:     "Client key",
						Updated:  before + telem.TimeStamp(passed),
						Filename: "key.pem",
						Rack:     otherRack,
					},
				))
			},
			Entry("and its time with the same file", "key.pem", telem.TimeSpan(0)),
			Entry("and set its time with another file", "old.pem", telem.Second),
		)

		DescribeTable("Should refuse another source",
			func(ctx SpecContext, create func(SpecContext) secret.Secret, text string) {
				s := create(ctx)
				id := s.ResourceID()
				Expect(importOne(ctx, read(text), imex.ImportOptions{Record: &id})).
					Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("source: cannot change the source")),
				))
				Expect(e.retrieve(ctx, s.Base().Key)).To(Equal(s))
			},
			Entry("of a file secret", func(ctx SpecContext) secret.Secret {
				return e.createFile(ctx, "Password", "key.pem", otherRack)
			}, stored),
			Entry("of a stored secret", func(ctx SpecContext) secret.Secret {
				s := e.createStored(ctx, "Client key", "hunter2")
				return e.retrieve(ctx, s.Base().Key)
			}, file),
		)

		It("Should refuse a filename that is a path", func(ctx SpecContext) {
			s := e.createFile(ctx, "Client key", "key.pem", otherRack)
			id := s.ResourceID()
			env := read(`{"version":1,"type":"secret","name":"Client key",
				"source":"file","filename":"../key.pem"}`)
			Expect(importOne(ctx, env, imex.ImportOptions{Record: &id})).Error().
				To(MatchError(ContainSubstring(notFilename)))
		})

		It("Should return not found for a record that does not exist", func(
			ctx SpecContext,
		) {
			id := secret.ResourceID(uuid.New())
			Expect(importOne(ctx, read(stored), imex.ImportOptions{Record: &id})).
				Error().To(MatchError(query.ErrNotFound))
		})
	})

	DescribeTable("Should refuse a file",
		func(ctx SpecContext, text, message string) {
			Expect(e.svc.Decode(ctx, read(text))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("with no source",
			`{"version":1,"type":"secret","name":"Password"}`, "source"),
		Entry("of a newer version",
			`{"version":99,"type":"secret","name":"Password","source":"stored"}`,
			"and the file has version 99"),
	)

	Describe("RackOf", func() {
		It("Should return the rack of the options", func() {
			Expect(secret.RackOf(imex.ImportOptions{Rack: otherRack.ResourceID()})).
				To(Equal(otherRack))
		})

		It("Should refuse options with no rack", func() {
			Expect(secret.RackOf(imex.ImportOptions{})).Error().
				To(MatchError(validate.ErrValidation))
		})

		It("Should refuse a record that is no rack", func() {
			Expect(secret.RackOf(imex.ImportOptions{
				Rack: secret.ResourceID(uuid.New()),
			})).Error().To(MatchError(ContainSubstring("rack")))
		})
	})
})
