// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const notFilename = "filename: must be a filename, not a path"

var _ = Describe("Writer", func() {
	var e *env
	BeforeEach(func(ctx SpecContext) { e = newEnv(ctx) })

	fileSecret := func(filename string) secret.Secret {
		return secret.Secret{Variant: secret.FileSecret{
			Base:     secret.Base{Name: "A"},
			Filename: filename,
			Rack:     coreRack,
		}}
	}

	reveal := func(ctx SpecContext, key secret.Key) string {
		GinkgoHelper()
		return string(MustSucceed(e.svc.Reveal(ctx, e.db, key))[key])
	}

	Describe("Create", func() {
		It("Should refuse a key that exists", func(ctx SpecContext) {
			s := e.createStored(ctx, "Password", "hunter2")
			again := secret.Secret{Variant: secret.StoredSecret{
				Base: secret.Base{Key: s.Base().Key, Name: "Other"},
			}}
			Expect(e.write(ctx, func(w secret.Writer) error {
				return w.Create(ctx, &again, []byte("other"))
			})).To(MatchError(validate.ErrValidation))
			Expect(e.retrieve(ctx, s.Base().Key).Base().Name).To(Equal("Password"))
			Expect(reveal(ctx, s.Base().Key)).To(Equal("hunter2"))
		})
		It("Should give a secret without a key a new one", func(ctx SpecContext) {
			s := secret.Secret{Variant: secret.StoredSecret{
				Base: secret.Base{Name: "Token"},
			}}
			Expect(e.write(ctx, func(w secret.Writer) error {
				return w.Create(ctx, &s, []byte("abc"))
			})).To(Succeed())
			Expect(reveal(ctx, s.Base().Key)).To(Equal("abc"))
		})
		It(
			"Should give a stored secret a key and encrypt its value",
			func(ctx SpecContext) {
				s := e.createStored(ctx, "Password", "hunter2")
				Expect(s.Base().Key).ToNot(Equal(uuid.Nil()))
				Expect(s.Base().Updated).To(Equal(e.now))
				Expect(reveal(ctx, s.Base().Key)).To(Equal("hunter2"))
			},
		)
		It("Should keep a key the caller gives", func(ctx SpecContext) {
			key := uuid.New()
			s := secret.Secret{Variant: secret.StoredSecret{
				Base: secret.Base{Key: key, Name: "Password"},
			}}
			Expect(e.write(ctx, func(w secret.Writer) error {
				return w.Create(ctx, &s, []byte("a"))
			})).To(Succeed())
			Expect(e.retrieve(ctx, key).Base().Name).To(Equal("Password"))
		})
		It(
			"Should save the filename and rack of a file secret",
			func(ctx SpecContext) {
				s := e.createFile(ctx, "Client key", "key.pem", otherRack)
				file, ok := e.retrieve(ctx, s.Base().Key).Variant.(secret.FileSecret)
				Expect(ok).To(BeTrue())
				Expect(file.Filename).To(Equal("key.pem"))
				Expect(file.Rack).To(Equal(otherRack))
			},
		)
		It("Should refuse a file secret on a rack that does not exist", func(
			ctx SpecContext,
		) {
			s := secret.Secret{Variant: secret.FileSecret{
				Base:     secret.Base{Name: "Client key"},
				Filename: "key.pem",
				Rack:     9,
			}}
			Expect(e.write(ctx, func(w secret.Writer) error {
				return w.Create(ctx, &s, nil)
			})).To(MatchError(ContainSubstring("rack: rack 9 does not exist")))
		})
		DescribeTable("Should reject an invalid secret",
			func(ctx SpecContext, s secret.Secret, value, msg string) {
				Expect(e.write(ctx, func(w secret.Writer) error {
					return w.Create(ctx, &s, []byte(value))
				})).
					To(MatchError(ContainSubstring(msg)))
			},
			Entry(
				"a stored secret with no value",
				secret.Secret{
					Variant: secret.StoredSecret{Base: secret.Base{Name: "A"}},
				},
				"",
				"value: required",
			),
			Entry(
				"a file secret with no filename",
				fileSecret(""),
				"",
				"filename: required",
			),
			Entry(
				"a file secret with no rack",
				secret.Secret{Variant: secret.FileSecret{
					Base:     secret.Base{Name: "A"},
					Filename: "a",
				}},
				"",
				"rack: must be non-zero",
			),
			Entry(
				"a file secret with an absolute path",
				fileSecret("/etc/synnax/secrets.key"),
				"",
				"filename: must be a filename, not a path",
			),
			Entry(
				"a file secret with a relative path",
				fileSecret("../secrets.key"),
				"",
				"filename: must be a filename, not a path",
			),
			Entry(
				"a file secret with a Windows path",
				fileSecret(`C:\synnax\secrets.key`),
				"",
				"filename: must be a filename, not a path",
			),
			Entry(
				"a file secret with a Windows drive",
				fileSecret("C:secrets.key"),
				"",
				"filename: must be a filename, not a path",
			),
			Entry(
				"a file secret that names the parent folder",
				fileSecret(".."),
				"",
				"filename: must be a filename, not a path",
			),
			Entry(
				"a file secret with a value",
				fileSecret("a"),
				"v",
				"value: must be empty for a file secret",
			),
			Entry(
				"a secret with no name",
				secret.Secret{Variant: secret.StoredSecret{}},
				"v",
				"name: required",
			),
			Entry("a secret with no source", secret.Secret{}, "v", "source: required"),
		)
	})

	Describe("Rename", func() {
		It("Should rename the secret and keep its value", func(ctx SpecContext) {
			s := e.createStored(ctx, "Before", "hunter2")
			Expect(e.write(ctx, func(w secret.Writer) error {
				return w.Rename(ctx, s.Base().Key, "After")
			})).To(Succeed())
			Expect(e.retrieve(ctx, s.Base().Key).Base().Name).To(Equal("After"))
			Expect(reveal(ctx, s.Base().Key)).To(Equal("hunter2"))
		})
		It(
			"Should keep the name that the secret holds when it renames to a free name",
			func(ctx SpecContext) {
				s := e.createStored(ctx, "Key", "hunter2")
				Expect(e.write(ctx, func(w secret.Writer) error {
					return w.WithRenameIfTaken(true).Rename(ctx, s.Base().Key, "Key")
				})).To(Succeed())
				Expect(e.retrieve(ctx, s.Base().Key).Base().Name).To(Equal("Key"))
			},
		)
		It(
			"Should number a name that another secret holds when it renames to a free name",
			func(ctx SpecContext) {
				e.createStored(ctx, "Key", "a")
				s := e.createStored(ctx, "Other", "b")
				Expect(e.write(ctx, func(w secret.Writer) error {
					return w.WithRenameIfTaken(true).Rename(ctx, s.Base().Key, "Key")
				})).To(Succeed())
				Expect(e.retrieve(ctx, s.Base().Key).Base().Name).To(Equal("Key (1)"))
			},
		)
		It("Should reject an empty name", func(ctx SpecContext) {
			s := e.createStored(ctx, "Before", "hunter2")
			Expect(e.write(ctx, func(w secret.Writer) error {
				return w.Rename(ctx, s.Base().Key, "")
			})).
				To(MatchError(ContainSubstring("name: required")))
		})
		It("Should return not found for a missing secret", func(ctx SpecContext) {
			Expect(e.write(ctx, func(w secret.Writer) error {
				return w.Rename(ctx, uuid.New(), "A")
			})).
				To(MatchError(query.ErrNotFound))
		})
	})

	DescribeTable("ValidateFilename",
		func(name string, matcher types.GomegaMatcher) {
			v := validate.New()
			secret.ValidateFilename(v, "filename", name)
			Expect(v.Error()).To(matcher)
		},
		Entry("a filename", "key.pem", Succeed()),
		Entry("an empty name", "", MatchError("filename: required")),
		Entry("the folder itself", ".", MatchError(notFilename)),
		Entry("the parent folder", "..", MatchError(notFilename)),
		Entry("a forward slash", "a/key.pem", MatchError(notFilename)),
		Entry("a backslash", `a\key.pem`, MatchError(notFilename)),
		Entry("a Windows drive", "C:key.pem", MatchError(notFilename)),
	)

	Describe("Delete", func() {
		It("Should delete the secret", func(ctx SpecContext) {
			s := e.createStored(ctx, "Password", "hunter2")
			Expect(e.write(ctx, func(w secret.Writer) error {
				return w.Delete(ctx, s.Base().Key)
			})).To(Succeed())
			Expect(e.svc.NewRetrieve().
				Where(secret.MatchKeys(s.Base().Key)).
				Exec(ctx, e.db)).To(MatchError(query.ErrNotFound))
		})
		It("Should succeed for a missing secret", func(ctx SpecContext) {
			Expect(e.write(ctx, func(w secret.Writer) error {
				return w.Delete(ctx, uuid.New())
			})).To(Succeed())
		})
		It("Should delete the file secrets of a rack that is deleted", func(
			ctx SpecContext,
		) {
			kept := e.createFile(ctx, "Core key", "core.key", coreRack)
			gone := e.createFile(ctx, "Other key", "other.key", otherRack)
			Expect(e.racks.NewDelete().
				Where(gorp.MatchKeys[rack.Key, *rack.Rack](otherRack)).
				Exec(ctx, e.db)).To(Succeed())
			Expect(e.svc.NewRetrieve().
				Where(secret.MatchKeys(gone.Base().Key)).
				Exec(ctx, e.db)).To(MatchError(query.ErrNotFound))
			Expect(e.retrieve(ctx, kept.Base().Key).Base().Name).To(Equal("Core key"))
		})
	})
})
