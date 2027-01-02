// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package configuration_test

import (
	"context"
	"encoding/pem"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/configuration"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const (
	hashA = "3b4fcf4924f0c1d2e3f405162738495a6b7c8d9e"
	hashB = "22a413e3577f0c1d2e3f405162738495a6b7c8d9"
)

func createProject(ctx context.Context, name string) *project.Key {
	GinkgoHelper()
	p := project.Project{Name: name}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return l.Project.NewWriter(tx).Create(ctx, &p)
	})).To(Succeed())
	return &p.Key
}

func createRange(ctx context.Context) ranger.Key {
	GinkgoHelper()
	r := ranger.Range{Name: "Hot fire", TimeRange: telem.NewRangeSeconds(1, 5)}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return l.Ranger.NewWriter(tx).Create(ctx, &r)
	})).To(Succeed())
	return r.Key
}

func setCommit(ctx context.Context, c commit.Commit) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return l.Commit.NewWriter(tx).Set(ctx, &c)
	})).To(Succeed())
}

// follow makes the Core follow the repository on s, which holds the configuration in
// folder.
func follow(ctx context.Context, s testutil.HTTPS, folder string) {
	GinkgoHelper()
	token := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: "Git token"},
	}}
	authority := certificate.Certificate{Variant: certificate.StoredCertificate{
		Base: certificate.Base{Name: "Git host"},
		Pem: string(pem.EncodeToMemory(&pem.Block{
			Type:  "CERTIFICATE",
			Bytes: s.Certificate().Raw,
		})),
	}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return errors.Combine(
			l.Secret.NewWriter(tx).Create(ctx, &token, []byte(testutil.Password)),
			l.Certificate.NewWriter(tx).Create(ctx, &authority, nil),
		)
	})).To(Succeed())
	r := remote.Remote{
		URL:    s.Repository().String(),
		Branch: "main",
		Folder: folder,
		Auth: remote.Auth{Variant: remote.TokenAuth{
			TLS: tls.TLS{ServerTrust: tls.ServerTrust{
				Variant: tls.CertificateAuthorityServerTrust{
					Certificate: authority.Base().Key,
				},
			}},
			Username: testutil.Username,
			Token:    token.Base().Key,
		}},
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return l.GitRemote.NewWriter(tx).Create(ctx, &r)
	})).To(Succeed())
}

// attach prepares and attaches the configuration to the range with key.
func attach(ctx context.Context, key ranger.Key) ([]ranger.AttachWarning, error) {
	p, err := svc.Prepare(ctx)
	if err != nil {
		return nil, err
	}
	return attachPrepared(ctx, key, p)
}

func attachPrepared(
	ctx context.Context,
	key ranger.Key,
	p configuration.Prepared,
) (warnings []ranger.AttachWarning, err error) {
	err = db.WithTx(ctx, func(tx gorp.Tx) (err error) {
		warnings, err = svc.Attach(ctx, tx, key, p)
		return err
	})
	return warnings, err
}

func configurationOf(ctx context.Context, key ranger.Key) *ranger.Configuration {
	GinkgoHelper()
	var r ranger.Range
	Expect(l.Ranger.NewRetrieve().
		Where(ranger.MatchKeys(key)).
		Entry(&r).
		Exec(ctx, db)).To(Succeed())
	return r.Configuration
}

func noCommit(p *project.Key) ranger.AttachWarning {
	return ranger.AttachWarning{Variant: ranger.NoCommitAttachWarning{Project: p}}
}

var _ = Describe("ServiceConfig", func() {
	full := func() configuration.ServiceConfig {
		return configuration.ServiceConfig{
			DB:         db,
			Ranger:     l.Ranger,
			Project:    l.Project,
			Commit:     l.Commit,
			Git:        l.Git,
			Remote:     l.GitRemote,
			Unit:       l.GitUnit,
			Task:       l.Task,
			Status:     l.Status,
			MaxPrepare: time.Minute,
			MaxFetch:   time.Second,
			Clock:      clock,
		}
	}
	Describe("Validate", func() {
		It("Should succeed when every field is set", func() {
			Expect(full().Validate()).To(Succeed())
		})
		DescribeTable(
			"Should refuse a config with no",
			func(drop func(*configuration.ServiceConfig), message string) {
				cfg := full()
				drop(&cfg)
				Expect(cfg.Validate()).To(MatchError(ContainSubstring(message)))
			},
			Entry(
				"db",
				func(c *configuration.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"ranger",
				func(c *configuration.ServiceConfig) { c.Ranger = nil },
				"ranger: must be non-nil",
			),
			Entry(
				"project",
				func(c *configuration.ServiceConfig) { c.Project = nil },
				"project: must be non-nil",
			),
			Entry(
				"commit",
				func(c *configuration.ServiceConfig) { c.Commit = nil },
				"commit: must be non-nil",
			),
			Entry(
				"git",
				func(c *configuration.ServiceConfig) { c.Git = nil },
				"git: must be non-nil",
			),
			Entry(
				"remote",
				func(c *configuration.ServiceConfig) { c.Remote = nil },
				"remote: must be non-nil",
			),
			Entry(
				"unit",
				func(c *configuration.ServiceConfig) { c.Unit = nil },
				"unit: must be non-nil",
			),
			Entry(
				"task",
				func(c *configuration.ServiceConfig) { c.Task = nil },
				"task: must be non-nil",
			),
			Entry(
				"status",
				func(c *configuration.ServiceConfig) { c.Status = nil },
				"status: must be non-nil",
			),
			Entry(
				"time in total",
				func(c *configuration.ServiceConfig) { c.MaxPrepare = 0 },
				"max_prepare: must be positive",
			),
			Entry(
				"time for the Git host",
				func(c *configuration.ServiceConfig) { c.MaxFetch = 0 },
				"max_fetch: must be positive",
			),
			Entry(
				"clock",
				func(c *configuration.ServiceConfig) { c.Clock = nil },
				"clock: must be non-nil",
			),
		)
	})
	Describe("Override", func() {
		It("Should take the fields that the other config sets", func() {
			Expect(configuration.ServiceConfig{}.Override(full())).To(Equal(full()))
		})
		It("Should keep the fields that the other config leaves out", func() {
			Expect(full().Override(configuration.ServiceConfig{})).To(Equal(full()))
		})
	})
})

var _ = Describe("NewService", func() {
	It("Should fail with no services", func() {
		Expect(configuration.NewService()).Error().
			To(MatchError(ContainSubstring("ranger: must be non-nil")))
	})
	It("Should read the system clock by default", func(ctx SpecContext) {
		defaulted := MustSucceed(configuration.NewService(configuration.ServiceConfig{
			DB:      db,
			Ranger:  l.Ranger,
			Project: l.Project,
			Commit:  l.Commit,
			Git:     l.Git,
			Remote:  l.GitRemote,
			Unit:    l.GitUnit,
			Task:    l.Task,
			Status:  l.Status,
		}))
		setCommit(ctx, commit.Commit{Hash: hashA})
		key := createRange(ctx)
		before := telem.NewTimeStamp(time.Now())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := defaulted.Attach(ctx, tx, key, configuration.Prepared{})
			return err
		})).To(Succeed())
		Expect(configurationOf(ctx, key).Time).To(BeNumerically(">=", before))
	})
})

var _ = Describe("Attach", func() {
	It("Should store the commit of each unit, in the order of their folders", func(
		ctx SpecContext,
	) {
		stand3, fridge := createProject(ctx, "Stand 3"), createProject(ctx, "Fridge")
		setCommit(ctx, commit.Commit{
			Project: stand3,
			Hash:    hashB,
			Path:    "projects/stand_3",
		})
		setCommit(ctx, commit.Commit{
			Project: fridge,
			Hash:    hashA,
			Path:    "projects/fridge",
		})
		setCommit(ctx, commit.Commit{Hash: hashA, Path: "global"})
		key := createRange(ctx)
		Expect(attach(ctx, key)).To(BeEmpty())
		Expect(configurationOf(ctx, key)).To(HaveValue(Equal(ranger.Configuration{
			Time: telem.NewTimeStamp(clock.Now()),
			Commits: []ranger.UnitCommit{
				{Hash: hashA, Path: "global"},
				{Project: fridge, Hash: hashA, Path: "projects/fridge"},
				{Project: stand3, Hash: hashB, Path: "projects/stand_3"},
			},
		})))
	})

	It("Should store the Global tier first, whatever its folder", func(
		ctx SpecContext,
	) {
		stand3 := createProject(ctx, "Stand 3")
		setCommit(ctx, commit.Commit{
			Project: stand3,
			Hash:    hashB,
			Path:    "projects/stand_3",
		})
		setCommit(ctx, commit.Commit{Hash: hashA, Path: "site"})
		key := createRange(ctx)
		Expect(attach(ctx, key)).To(BeEmpty())
		Expect(configurationOf(ctx, key).Commits).To(Equal([]ranger.UnitCommit{
			{Hash: hashA, Path: "site"},
			{Project: stand3, Hash: hashB, Path: "projects/stand_3"},
		}))
	})

	It("Should store the folder of each unit from the root of the repository", func(
		ctx SpecContext,
	) {
		follow(ctx, testutil.NewRepository().ServeHTTPS(nil), "synnax/config")
		stand3 := createProject(ctx, "Stand 3")
		setCommit(ctx, commit.Commit{Hash: hashA})
		setCommit(ctx, commit.Commit{
			Project: stand3,
			Hash:    hashB,
			Path:    "projects/stand_3",
		})
		key := createRange(ctx)
		MustSucceed(attach(ctx, key))
		Expect(configurationOf(ctx, key).Commits).To(Equal([]ranger.UnitCommit{
			{Hash: hashA, Path: "synnax/config"},
			{Project: stand3, Hash: hashB, Path: "synnax/config/projects/stand_3"},
		}))
	})

	It("Should warn of each unit that has applied no commit", func(ctx SpecContext) {
		stand3, fridge := createProject(ctx, "Stand 3"), createProject(ctx, "Fridge")
		setCommit(ctx, commit.Commit{Project: stand3, Hash: hashB})
		key := createRange(ctx)
		Expect(attach(ctx, key)).To(ConsistOf(noCommit(nil), noCommit(fridge)))
		Expect(configurationOf(ctx, key).Commits).To(Equal([]ranger.UnitCommit{
			{Project: stand3, Hash: hashB},
		}))
	})

	It("Should refuse when no unit has applied a commit", func(ctx SpecContext) {
		createProject(ctx, "Stand 3")
		key := createRange(ctx)
		Expect(attach(ctx, key)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("nothing on this Core has applied a commit")),
		))
		Expect(configurationOf(ctx, key)).To(BeNil())
	})

	It("Should replace the configuration of an earlier attach", func(ctx SpecContext) {
		stand3 := createProject(ctx, "Stand 3")
		setCommit(ctx, commit.Commit{Hash: hashA})
		setCommit(ctx, commit.Commit{Project: stand3, Hash: hashA})
		key := createRange(ctx)
		Expect(attach(ctx, key)).To(BeEmpty())
		first := configurationOf(ctx, key)
		clock.Advance(time.Hour)
		setCommit(ctx, commit.Commit{Project: stand3, Hash: hashB})
		Expect(configurationOf(ctx, key)).To(Equal(first))
		Expect(attach(ctx, key)).To(BeEmpty())
		Expect(configurationOf(ctx, key)).To(HaveValue(Equal(ranger.Configuration{
			Time: telem.NewTimeStamp(clock.Now()),
			Commits: []ranger.UnitCommit{
				{Hash: hashA},
				{Project: stand3, Hash: hashB},
			},
		})))
	})

	It("Should keep the commit of a project that is deleted later", func(
		ctx SpecContext,
	) {
		stand3 := createProject(ctx, "Stand 3")
		setCommit(ctx, commit.Commit{Project: stand3, Hash: hashB})
		key := createRange(ctx)
		Expect(attach(ctx, key)).To(ConsistOf(noCommit(nil)))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Project.NewWriter(tx).Delete(ctx, *stand3)
		})).To(Succeed())
		Expect(configurationOf(ctx, key).Commits).To(Equal([]ranger.UnitCommit{
			{Project: stand3, Hash: hashB},
		}))
	})

	It("Should return not found for a missing range", func(ctx SpecContext) {
		setCommit(ctx, commit.Commit{Hash: hashA})
		Expect(attach(ctx, uuid.New())).Error().To(MatchError(query.ErrNotFound))
	})
})
