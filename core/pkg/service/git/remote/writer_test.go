// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remote_test

import (
	"context"
	"net/url"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	address = &url.URL{
		Scheme: "https",
		Host:   "git.example.com",
		Path:   testutil.Path,
	}
	systemRoots = tls.TLS{
		ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
	}
)

func set(field string, value any) remote.Action {
	return remote.NewSetAction(remote.SetPayload{Path: []string{field}, Value: value})
}

var _ = Describe("Writer", func() {
	var e *env
	BeforeEach(func(ctx SpecContext) { e = openEnv(ctx) })

	newToken := func(ctx context.Context) remote.Remote {
		GinkgoHelper()
		return newRemote(address, remote.TokenAuth{
			TLS:      systemRoots,
			Username: "rig",
			Token:    e.secret(ctx, "token"),
		})
	}
	retrieve := func(ctx context.Context) (remote.Remote, error) {
		var r remote.Remote
		err := e.svc.NewRetrieve().Entry(&r).Exec(ctx, e.db)
		return r, err
	}
	// follow makes the Core hold a commit as if a fetch had brought it, and returns its
	// hash.
	follow := func(ctx context.Context) git.Hash {
		GinkgoHelper()
		var hash git.Hash
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			w := e.git.NewWriter(tx)
			var err error
			if hash, err = w.Commit(ctx, "main", git.Change{
				Author:  git.Author{Name: "Ana Ruiz"},
				Message: "Add the pump",
				Files:   map[string]string{"channels.json": "{}"},
			}); err != nil {
				return err
			}
			return w.Follow(ctx, "main", "", hash)
		})).To(Succeed())
		Expect(e.git.NewReader(e.db).RemoteHead(ctx, "main")).To(Equal(hash))
		return hash
	}

	// newOtherRack stores a rack that is not the rack of the Core, and returns its key.
	newOtherRack := func(ctx context.Context) rack.Key {
		GinkgoHelper()
		racks := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[rack.Key, *rack.Rack]{
			DB:   e.db,
			Name: "rack",
		}))
		other := rack.Rack{Key: secrettestutil.CoreRack + 1, Name: "Stand 3"}
		Expect(racks.NewCreate().Entry(&other).Exec(ctx, e.db)).To(Succeed())
		return other.Key
	}

	Describe("Create", func() {
		It("Should store the remote under a new key", func(ctx SpecContext) {
			r := e.create(ctx, newToken(ctx))
			Expect(r.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx)).To(Equal(r))
		})

		It("Should keep a key that the caller gives", func(ctx SpecContext) {
			r := newToken(ctx)
			r.Key = uuid.New()
			Expect(e.create(ctx, r).Key).To(Equal(r.Key))
		})

		It("Should refuse a second remote", func(ctx SpecContext) {
			first := e.create(ctx, newToken(ctx))
			second := newToken(ctx)
			Expect(e.write(ctx, func(w remote.Writer) error {
				return w.Create(ctx, &second)
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the Core has a Git remote already")),
			))
			Expect(retrieve(ctx)).To(Equal(first))
		})

		DescribeTable("Should refuse a field that cannot work",
			func(
				ctx SpecContext,
				field, message string,
				change func(ctx context.Context, r *remote.Remote),
			) {
				r := newToken(ctx)
				change(ctx, &r)
				Expect(e.write(ctx, func(w remote.Writer) error {
					return w.Create(ctx, &r)
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(field+": ")),
					MatchError(ContainSubstring(message)),
					Not(MatchError(ContainSubstring("correct-horse"))),
				))
				Expect(retrieve(ctx)).Error().To(MatchError(query.ErrNotFound))
			},
			Entry("a password in the address", "url", "in a secret",
				func(_ context.Context, r *remote.Remote) {
					r.URL = "https://rig:correct-horse@git.example.com/fridge/rig.git"
				},
			),
			Entry("a token in the address", "url", "in a secret",
				func(_ context.Context, r *remote.Remote) {
					r.URL = "https://correct-horse@git.example.com/fridge/rig.git"
				},
			),
			Entry("a token in the query", "url", "in a secret",
				func(_ context.Context, r *remote.Remote) {
					r.URL = "https://git.example.com/rig.git?token=correct-horse"
				},
			),
			Entry("an address with no encryption", "url", "must be https://",
				func(_ context.Context, r *remote.Remote) {
					r.URL = "http://git.example.com/fridge/rig.git"
				},
			),
			Entry("an address that is none", "url", "must be a valid address",
				func(_ context.Context, r *remote.Remote) {
					r.URL = "https://git.example.com/fridge/%zz.git"
				},
			),
			Entry("an address of SSH with no user", "url", "ssh://git@host",
				func(ctx context.Context, r *remote.Remote) {
					_, public := testutil.NewKeyPair()
					r.URL = "ssh://git.example.com/fridge/rig.git"
					r.Auth.Variant = remote.SSHAuth{
						PrivateKey: e.secret(ctx, "key"),
						HostKey:    public,
					}
				},
			),
			Entry("a token for an address of SSH", "url", "must start with https://",
				func(_ context.Context, r *remote.Remote) {
					r.URL = "ssh://git@git.example.com/fridge/rig.git"
				},
			),
			Entry("a key for an address of HTTPS", "url", "must start with ssh://",
				func(ctx context.Context, r *remote.Remote) {
					_, public := testutil.NewKeyPair()
					r.Auth.Variant = remote.SSHAuth{
						PrivateKey: e.secret(ctx, "key"),
						HostKey:    public,
					}
				},
			),
			Entry("a host key that is none", "auth.host_key", "must be a public key",
				func(ctx context.Context, r *remote.Remote) {
					r.URL = "ssh://git@git.example.com/fridge/rig.git"
					r.Auth.Variant = remote.SSHAuth{
						PrivateKey: e.secret(ctx, "key"),
						HostKey:    "SHA256:fridge",
					}
				},
			),
			Entry("a GitHub App and no repository", "url", "the owner and the name",
				func(ctx context.Context, r *remote.Remote) {
					r.URL = "https://git.example.com/fridge/stands/rig.git"
					r.Auth.Variant = remote.GithubAppAuth{
						TLS:        systemRoots,
						ClientID:   "Iv23fridge",
						PrivateKey: e.secret(ctx, "key"),
					}
				},
			),
			Entry("no branch", "branch", "is not a branch name",
				func(_ context.Context, r *remote.Remote) { r.Branch = "" },
			),
			Entry("a branch that Git refuses", "branch", "is not a branch name",
				func(_ context.Context, r *remote.Remote) { r.Branch = "stand..3" },
			),
			Entry("a folder from the root of the disk", "folder", "must be a path",
				func(_ context.Context, r *remote.Remote) { r.Folder = "/synnax" },
			),
			Entry("a folder outside the repository", "folder", "must be a path",
				func(_ context.Context, r *remote.Remote) { r.Folder = "../synnax" },
			),
			Entry("a folder with a slash at its end", "folder", "must be a path",
				func(_ context.Context, r *remote.Remote) { r.Folder = "synnax/" },
			),
			Entry("a folder of Windows", "folder", "must be a path",
				func(_ context.Context, r *remote.Remote) { r.Folder = `synnax\rig` },
			),
			Entry("a secret that is not there", "token", "does not exist",
				func(_ context.Context, r *remote.Remote) {
					r.Auth.Variant = remote.TokenAuth{
						TLS:      systemRoots,
						Username: "rig",
						Token:    uuid.New(),
					}
				},
			),
			Entry("a secret in a file of another rack", "auth.token",
				"is a file of rack 2, not of rack 1",
				func(ctx context.Context, r *remote.Remote) {
					s := secret.Secret{Variant: secret.FileSecret{
						Base:     secret.Base{Name: "Rig token"},
						Filename: "token",
						Rack:     newOtherRack(ctx),
					}}
					Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
						return e.secrets.NewWriter(tx).Create(ctx, &s, nil)
					})).To(Succeed())
					auth := r.Auth.Variant.(remote.TokenAuth)
					auth.Token = s.Base().Key
					r.Auth.Variant = auth
				},
			),
			Entry("a certificate in a file of another rack",
				"auth.server_trust.certificate", "is a file of rack 2, not of rack 1",
				func(ctx context.Context, r *remote.Remote) {
					c := certificate.Certificate{Variant: certificate.FileCertificate{
						Base: certificate.Base{Name: "Rig authority"},
						Path: "/ca.pem",
						Rack: newOtherRack(ctx),
					}}
					Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
						return e.certs.NewWriter(tx).Create(ctx, &c, nil)
					})).To(Succeed())
					auth := r.Auth.Variant.(remote.TokenAuth)
					auth.ServerTrust = tls.ServerTrust{
						Variant: tls.CertificateAuthorityServerTrust{
							Certificate: c.Base().Key,
						},
					}
					r.Auth.Variant = auth
				},
			),
			Entry("a client certificate with no key", "auth.client_certificate",
				"certificate has no private key",
				func(ctx context.Context, r *remote.Remote) {
					trusted := e.trust(ctx, testutil.NewRepository().ServeHTTPS(nil)).
						ServerTrust.Variant.(tls.CertificateAuthorityServerTrust)
					t := systemRoots
					t.ClientCertificate = &trusted.Certificate
					auth := r.Auth.Variant.(remote.TokenAuth)
					auth.TLS = t
					r.Auth.Variant = auth
				},
			),
		)
	})

	Describe("Apply", func() {
		It("Should change a field", func(ctx SpecContext) {
			r := e.create(ctx, newToken(ctx))
			Expect(e.apply(ctx, r.Key, set("folder", "synnax/rig"))).To(Succeed())
			r.Folder = "synnax/rig"
			Expect(retrieve(ctx)).To(Equal(r))
		})

		It("Should refuse a change that cannot work", func(ctx SpecContext) {
			r := e.create(ctx, newToken(ctx))
			Expect(e.apply(ctx, r.Key, set("branch", "stand..3"))).
				To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx)).To(Equal(r))
		})

		It("Should refuse a create action", func(ctx SpecContext) {
			r := e.create(ctx, newToken(ctx))
			Expect(e.apply(
				ctx,
				r.Key,
				remote.NewCreateAction(remote.CreatePayload{Remote: r}),
			)).To(MatchError(validate.ErrValidation))
		})

		It("Should not find a remote that is not there", func(ctx SpecContext) {
			Expect(e.apply(ctx, uuid.New(), set("branch", "main"))).
				To(MatchError(query.ErrNotFound))
		})

		It("Should forget the branches of another repository", func(ctx SpecContext) {
			r := e.create(ctx, newToken(ctx))
			hash := follow(ctx)
			Expect(e.apply(ctx, r.Key, set("folder", "synnax"))).To(Succeed())
			Expect(e.git.NewReader(e.db).RemoteHead(ctx, "main")).To(Equal(hash))
			Expect(e.apply(ctx, r.Key, set("url", "https://git.example.com/a/b.git"))).
				To(Succeed())
			Expect(e.git.NewReader(e.db).Heads(ctx)).To(BeEmpty())
		})
	})

	Describe("Delete", func() {
		It("Should remove the remote and forget its branches", func(ctx SpecContext) {
			r := e.create(ctx, newToken(ctx))
			follow(ctx)
			for range 2 {
				Expect(e.write(ctx, func(w remote.Writer) error {
					return w.Delete(ctx, r.Key)
				})).To(Succeed())
				Expect(retrieve(ctx)).Error().To(MatchError(query.ErrNotFound))
				Expect(e.git.NewReader(e.db).Heads(ctx)).To(BeEmpty())
			}
			e.create(ctx, newToken(ctx))
		})

		It("Should do nothing for a key that names no remote", func(ctx SpecContext) {
			r := e.create(ctx, newToken(ctx))
			hash := follow(ctx)
			Expect(e.write(ctx, func(w remote.Writer) error {
				return w.Delete(ctx, uuid.New())
			})).To(Succeed())
			Expect(retrieve(ctx)).To(Equal(r))
			Expect(e.git.NewReader(e.db).RemoteHead(ctx, "main")).To(Equal(hash))
		})

		It("Should keep the secret and the certificate of a remote", func(
			ctx SpecContext,
		) {
			r := newToken(ctx)
			s := testutil.NewRepository().ServeHTTPS(nil)
			trust := e.trust(ctx, s)
			auth := r.Auth.Variant.(remote.TokenAuth)
			auth.TLS = trust
			r.Auth.Variant = auth
			e.create(ctx, r)
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.secrets.NewWriter(tx).Delete(ctx, auth.Token)
			})).To(MatchError(ContainSubstring("because git_remote")))
			ca := trust.ServerTrust.Variant.(tls.CertificateAuthorityServerTrust)
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.certs.NewWriter(tx).Delete(ctx, ca.Certificate)
			})).To(MatchError(ContainSubstring("because git_remote")))
		})
	})
})
