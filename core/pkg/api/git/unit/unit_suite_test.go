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
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiunit "github.com/synnaxlabs/synnax/pkg/api/git/unit"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIGitUnit(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Git Unit Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db  *gorp.DB
	svc *service.Layer
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpenContext(layer.Open(ctx, node))
})

// openUnits opens a unit service that the spec can run.
func openUnits() *unit.Service {
	GinkgoHelper()
	return MustOpen(unit.OpenService(unit.ServiceConfig{
		DB:       db,
		Git:      svc.Git,
		Remote:   svc.GitRemote,
		Commit:   svc.Commit,
		Project:  svc.Project,
		Resource: svc.Resource,
		Applier:  svc.Applier,
		User:     svc.User,
	}))
}

// newService returns the API service for units.
func newService(units *unit.Service) *apiunit.Service {
	GinkgoHelper()
	return MustSucceed(apiunit.NewService(apiunit.ServiceConfig{
		DB: db, Unit: units, Remote: svc.GitRemote, Commit: svc.Commit,
	}))
}

// createRemote stores a remote on a host that refuses each connection, until the spec
// ends.
func createRemote(ctx context.Context) remote.Remote {
	GinkgoHelper()
	return createRemoteOn(ctx, "127.0.0.1:9")
}

// createRemoteOn stores a remote on host until the spec ends.
func createRemoteOn(ctx context.Context, host string) remote.Remote {
	GinkgoHelper()
	token := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: uuid.New().String()},
	}}
	r := remote.Remote{URL: "https://" + host + "/fridge/rig.git", Branch: "main"}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := svc.Secret.NewWriter(tx).
			Create(ctx, &token, []byte("token")); err != nil {
			return err
		}
		r.Auth.Variant = remote.TokenAuth{
			ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			Username:    "rig",
			Token:       token.Base().Key,
		}
		return svc.GitRemote.NewWriter(tx).Create(ctx, &r)
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.GitRemote.NewWriter(tx).Delete(ctx, r.Key)
		})).To(Succeed())
	})
	return r
}

// fetch adds files to the branch of r as a first fetch from the host does. The branch
// also holds what the specs before committed.
func fetch(ctx context.Context, r remote.Remote, files map[string]string) git.Hash {
	GinkgoHelper()
	var head git.Hash
	Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
		w := svc.Git.NewWriter(tx)
		if head, err = w.Commit(ctx, r.Branch, git.Change{
			Author:  git.Author{Name: "Ana Ruiz"},
			Message: "Add the stands",
			Files:   files,
		}); err != nil {
			return err
		}
		return w.Follow(ctx, r.Branch, "", head)
	})).To(Succeed())
	return head
}

// createProject creates a project with a name of its own.
func createProject(ctx context.Context) project.Project {
	GinkgoHelper()
	p := project.Project{Name: uuid.New().String()}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Project.NewWriter(tx).Create(ctx, &p)
	})).To(Succeed())
	return p
}
