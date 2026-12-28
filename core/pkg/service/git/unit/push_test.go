// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unit_test

import (
	"context"
	"encoding/pem"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Push", func() {
	const (
		channels = "channels/pumps.json"
		rig      = "projects/rig"
		stand    = "projects/stand"
	)
	var (
		e          *env
		svc        *unit.Service
		repository testutil.Repository
		ana        user.User
	)
	named := func(name string) string { return `{"name": "` + name + `"}` }
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx)
		svc = e.open()
		repository = testutil.NewRepository()
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: e.db}))
		viewer := role.Role{Name: "viewer"}
		e.write(ctx, func(tx gorp.Tx) (err error) {
			if err = roles.NewWriter(tx, false).Create(ctx, &viewer); err != nil {
				return err
			}
			ana, err = e.users.NewWriter(tx).Create(
				ctx, user.User{Name: "Ana Ruiz", Role: viewer.Key},
			)
			return err
		})
	})

	// connect makes the Core follow the branch main of the repository.
	connect := func(ctx context.Context, folder string) {
		GinkgoHelper()
		s := repository.ServeHTTPS(nil)
		trusted := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: "Git host"},
			Pem: string(pem.EncodeToMemory(&pem.Block{
				Type: "CERTIFICATE", Bytes: s.Certificate().Raw,
			})),
		}}
		e.write(ctx, func(tx gorp.Tx) error {
			return e.certs.NewWriter(tx).Create(ctx, &trusted, nil)
		})
		r := remote.Remote{
			URL:    s.Repository().String(),
			Branch: "main",
			Folder: folder,
			Auth: remote.Auth{Variant: remote.TokenAuth{
				TLS: tls.TLS{ServerTrust: tls.ServerTrust{
					Variant: tls.CertificateAuthorityServerTrust{
						Certificate: trusted.Base().Key,
					},
				}},
				Username: testutil.Username,
				Token:    e.secret(ctx, testutil.Password),
			}},
		}
		e.write(ctx, func(tx gorp.Tx) error {
			return e.remote.NewWriter(tx).Create(ctx, &r)
		})
		Expect(svc.Push(ctx, ana.Key)).
			To(Equal(remote.Push{Variant: remote.UpToDatePush{}}))
	}
	create := func(ctx context.Context, name string) *project.Key {
		GinkgoHelper()
		p := project.Project{Name: name}
		e.write(ctx, func(tx gorp.Tx) error {
			return e.projects.NewWriter(tx).Create(ctx, &p)
		})
		return &p.Key
	}
	// change commits files in the Core. Each path in removed goes away.
	change := func(ctx context.Context, changed files, removed ...string) {
		GinkgoHelper()
		e.write(ctx, func(tx gorp.Tx) error {
			_, err := e.git.NewWriter(tx).Commit(ctx, "main", git.Change{
				Author:  git.Author{Name: "Ana Ruiz"},
				Message: "Change the rig",
				Files:   changed,
				Removed: removed,
			})
			return err
		})
	}
	// push pushes and returns the commit that the branch took.
	push := func(ctx context.Context) git.Hash {
		GinkgoHelper()
		p := MustSucceed(svc.Push(ctx, ana.Key))
		to := repository.Git(nil, "rev-parse", "main")
		Expect(p).To(Equal(remote.Push{Variant: remote.PushedPush{Commit: to}}))
		return to
	}
	// stored returns the commit of a unit without its key and its time, or no commit.
	stored := func(ctx context.Context, p *project.Key) []commit.Commit {
		GinkgoHelper()
		var commits []commit.Commit
		Expect(e.commit.NewRetrieve().
			Where(commit.MatchUnit(p)).
			Entries(&commits).
			Exec(ctx, e.db)).To(Or(Succeed(), MatchError(query.ErrNotFound)))
		for i := range commits {
			commits[i].Key, commits[i].Time = commit.Key{}, 0
		}
		return commits
	}
	// at is the commit of a unit after a push of hash by Ana.
	at := func(p *project.Key, hash git.Hash, folder string) []commit.Commit {
		return []commit.Commit{
			{Project: p, Hash: hash, Path: folder, User: &ana.Key},
		}
	}
	// applied is the commit of a unit that e.apply stored.
	applied := func(p *project.Key, hash git.Hash, folder string) []commit.Commit {
		return []commit.Commit{{Project: p, Hash: hash, Path: folder}}
	}

	It("Should store the pushed commit of each unit that it changed", func(
		ctx SpecContext,
	) {
		p, other := create(ctx, "Rig"), create(ctx, "Stand")
		first := repository.Commit(files{
			channels:                "1",
			rig + "/project.json":   named("Rig"),
			stand + "/project.json": named("Stand"),
		})
		e.apply(ctx, nil, first, "")
		e.apply(ctx, p, first, rig)
		e.apply(ctx, other, first, stand)
		connect(ctx, "")
		change(ctx, files{channels: "2", rig + "/a.json": "1"})
		before := telem.Now()
		to := push(ctx)
		Expect(stored(ctx, nil)).To(Equal(at(nil, to, "")))
		Expect(stored(ctx, p)).To(Equal(at(p, to, rig)))
		Expect(stored(ctx, other)).To(Equal(applied(other, first, stand)))
		var c commit.Commit
		Expect(e.commit.NewRetrieve().
			Where(commit.MatchUnit(p)).
			Entry(&c).
			Exec(ctx, e.db)).To(Succeed())
		Expect(c.Time).To(BeNumerically(">=", before))
	})

	It("Should keep the commit of a Global tier that it did not change", func(
		ctx SpecContext,
	) {
		first := repository.Commit(files{channels: "1"})
		e.apply(ctx, nil, first, "")
		connect(ctx, "")
		change(ctx, files{rig + "/project.json": named("Rig")})
		push(ctx)
		Expect(stored(ctx, nil)).To(Equal(applied(nil, first, "")))
	})

	It("Should name the user as the author of a merge", func(ctx SpecContext) {
		repository.Commit(files{channels: "1"})
		connect(ctx, "")
		repository.Commit(files{channels: "2"})
		change(ctx, files{rig + "/project.json": named("Rig")})
		push(ctx)
		Expect(repository.Git(nil, "log", "-1", "--format=%an <%ae>", "main")).
			To(Equal("Ana Ruiz <" + ana.Key.String() + "@synnax.local>"))
	})

	It("Should read the folder of the remote", func(ctx SpecContext) {
		p := create(ctx, "Rig")
		repository.Commit(files{"README.md": "1"})
		connect(ctx, "synnax/config")
		change(ctx, files{
			"synnax/config/" + channels:              "1",
			"synnax/config/" + rig + "/project.json": named("Rig"),
			stand + "/project.json":                  named("Rig"),
		})
		to := push(ctx)
		Expect(stored(ctx, nil)).To(Equal(at(nil, to, "")))
		Expect(stored(ctx, p)).To(Equal(at(p, to, rig)))
	})

	Describe("When the branch held another change", func() {
		It("Should keep the commit of the unit that it changed", func(ctx SpecContext) {
			p, other := create(ctx, "Rig"), create(ctx, "Stand")
			first := repository.Commit(files{
				rig + "/project.json":   named("Rig"),
				stand + "/project.json": named("Stand"),
			})
			e.apply(ctx, p, first, rig)
			e.apply(ctx, other, first, stand)
			connect(ctx, "")
			repository.Commit(files{rig + "/b.json": "1"})
			change(ctx, files{rig + "/a.json": "1", stand + "/a.json": "1"})
			to := push(ctx)
			Expect(stored(ctx, p)).To(Equal(applied(p, first, rig)))
			Expect(stored(ctx, other)).To(Equal(at(other, to, stand)))
		})

		It("Should keep a commit that the Core never fetched", func(ctx SpecContext) {
			p := create(ctx, "Rig")
			repository.Commit(files{rig + "/project.json": named("Rig")})
			unknown := "2175161a62710248f09740f07840553b47c89acf"
			e.apply(ctx, p, unknown, rig)
			connect(ctx, "")
			change(ctx, files{rig + "/a.json": "1"})
			push(ctx)
			Expect(stored(ctx, p)).To(Equal(applied(p, unknown, rig)))
		})

		It("Should keep a commit that went to a new branch", func(ctx SpecContext) {
			first := repository.Commit(files{channels: "1"})
			e.apply(ctx, nil, first, "")
			connect(ctx, "")
			repository.Commit(files{channels: "2"})
			change(ctx, files{channels: "3"})
			Expect(svc.Push(ctx, ana.Key)).To(HaveField(
				"Variant", BeAssignableToTypeOf(remote.ConflictPush{}),
			))
			Expect(stored(ctx, nil)).To(Equal(applied(nil, first, "")))
		})
	})

	Describe("When a unit has no commit", func() {
		It("Should store one when the branch had no files of it", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			// Neither file belongs to the Global tier.
			repository.Commit(files{
				"README.md": "1", stand + "/project.json": named("Stand"),
			})
			connect(ctx, "")
			change(ctx, files{channels: "1", rig + "/project.json": named("Rig")})
			to := push(ctx)
			Expect(stored(ctx, nil)).To(Equal(at(nil, to, "")))
			Expect(stored(ctx, p)).To(Equal(at(p, to, rig)))
		})

		It("Should store one after the first commit of a repository", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			connect(ctx, "")
			change(ctx, files{rig + "/project.json": named("Rig")})
			to := push(ctx)
			Expect(stored(ctx, p)).To(Equal(at(p, to, rig)))
			Expect(stored(ctx, nil)).To(BeEmpty())
		})

		It("Should store none when the branch had files of it", func(ctx SpecContext) {
			p := create(ctx, "Rig")
			repository.Commit(files{
				channels: "1", rig + "/project.json": named("Rig"),
			})
			connect(ctx, "")
			change(ctx, files{channels: "2", rig + "/a.json": "1"})
			push(ctx)
			Expect(stored(ctx, nil)).To(BeEmpty())
			Expect(stored(ctx, p)).To(BeEmpty())
		})

		It("Should store none when the branch had it in another folder", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			repository.Commit(files{"projects/old/project.json": named("Rig")})
			connect(ctx, "")
			change(
				ctx,
				files{rig + "/project.json": named("Rig")},
				"projects/old/project.json",
			)
			push(ctx)
			Expect(stored(ctx, p)).To(BeEmpty())
		})

		It("Should store none when the branch had its folder under another name", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			repository.Commit(files{rig + "/project.json": named("Old rig")})
			connect(ctx, "")
			change(ctx, files{rig + "/project.json": named("Rig")})
			push(ctx)
			Expect(stored(ctx, p)).To(BeEmpty())
		})

		It("Should store none when another project has its folder", func(
			ctx SpecContext,
		) {
			p, other := create(ctx, "Rig"), create(ctx, "Stand")
			first := repository.Commit(files{rig + "/project.json": named("Stand")})
			e.apply(ctx, other, first, rig)
			connect(ctx, "")
			change(ctx, nil, rig+"/project.json")
			push(ctx)
			change(ctx, files{rig + "/project.json": named("Rig")})
			push(ctx)
			Expect(stored(ctx, other)).To(Equal(applied(other, first, rig)))
			Expect(stored(ctx, p)).To(BeEmpty())
		})

		It("Should store none when two folders have its name", func(ctx SpecContext) {
			p := create(ctx, "Rig")
			connect(ctx, "")
			change(ctx, files{
				rig + "/project.json":   named("Rig"),
				stand + "/project.json": named("Rig"),
			})
			push(ctx)
			Expect(stored(ctx, p)).To(BeEmpty())
		})

		It("Should pass over a file that names no project", func(ctx SpecContext) {
			p := create(ctx, "Rig")
			connect(ctx, "")
			change(ctx, files{
				rig + "/project.json":     named("Rig"),
				stand + "/project.json":   "{",
				"projects/c/project.json": "{}",
			})
			to := push(ctx)
			Expect(stored(ctx, p)).To(Equal(at(p, to, rig)))
		})

		It("Should not take the folder of a renamed project", func(ctx SpecContext) {
			renamed := create(ctx, "Fridge A")
			first := repository.Commit(files{
				rig + "/project.json": named("Fridge A"),
			})
			e.apply(ctx, renamed, first, rig)
			e.write(ctx, func(tx gorp.Tx) error {
				return e.projects.NewWriter(tx).Rename(ctx, *renamed, "Fridge B")
			})
			p := create(ctx, "Fridge A")
			connect(ctx, "")
			change(ctx, files{rig + "/a.json": "1"})
			to := push(ctx)
			Expect(stored(ctx, renamed)).To(Equal(at(renamed, to, rig)))
			Expect(stored(ctx, p)).To(BeEmpty())
		})
	})

	Describe("When the folder of a project moved", func() {
		var (
			p     *project.Key
			first git.Hash
		)
		BeforeEach(func(ctx SpecContext) {
			p = create(ctx, "Rig")
			first = repository.Commit(files{rig + "/project.json": named("Rig")})
			e.apply(ctx, p, first, rig)
			connect(ctx, "")
		})

		It("Should store the new folder", func(ctx SpecContext) {
			change(
				ctx,
				files{stand + "/project.json": named("Rig")},
				rig+"/project.json",
			)
			to := push(ctx)
			Expect(stored(ctx, p)).To(Equal(at(p, to, stand)))
		})

		It("Should keep the commit when no folder has its name", func(ctx SpecContext) {
			change(ctx, nil, rig+"/project.json")
			push(ctx)
			Expect(stored(ctx, p)).To(Equal(applied(p, first, rig)))
		})

		It("Should keep the commit when only another folder has its name", func(
			ctx SpecContext,
		) {
			change(ctx, files{
				rig + "/project.json":   named("Other"),
				stand + "/project.json": named("Rig"),
			})
			push(ctx)
			Expect(stored(ctx, p)).To(Equal(applied(p, first, rig)))
		})
	})

	It("Should return an error for a user that does not exist", func(ctx SpecContext) {
		repository.Commit(files{channels: "1"})
		connect(ctx, "")
		Expect(svc.Push(ctx, uuid.New())).Error().To(SatisfyAll(
			MatchError(query.ErrNotFound),
			MatchError(ContainSubstring("Users with keys")),
		))
	})

	It("Should return an error when the Core has no remote", func(ctx SpecContext) {
		Expect(svc.Push(ctx, ana.Key)).Error().To(SatisfyAll(
			MatchError(query.ErrNotFound),
			MatchError(ContainSubstring("the Core has no Git remote")),
		))
	})
})
