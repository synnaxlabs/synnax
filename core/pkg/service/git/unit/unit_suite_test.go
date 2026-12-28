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
	"sort"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestUnit(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Git Unit Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// env is a service layer whose unit service does not run.
type env struct {
	*service.Layer
	db *gorp.DB
}

// openEnv opens a service layer on a new database, with the services that a unit
// service reads.
func openEnv(ctx context.Context) *env {
	GinkgoHelper()
	node := disttestutil.NewNode(ctx)
	l := MustOpenContext(layer.Open(ctx, node))
	return &env{Layer: l, db: node.DB}
}

// secret stores value in a new secret and returns its key.
func (e *env) secret(ctx context.Context, value string) secret.Key {
	GinkgoHelper()
	s := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: uuid.New().String()},
	}}
	e.write(ctx, func(tx gorp.Tx) error {
		return e.Secret.NewWriter(tx).Create(ctx, &s, []byte(value))
	})
	return s.Base().Key
}

func (e *env) config() unit.ServiceConfig {
	return unit.ServiceConfig{
		DB:       e.db,
		Git:      e.Git,
		Remote:   e.GitRemote,
		Commit:   e.Commit,
		Project:  e.Project,
		Resource: e.Resource,
		Applier:  e.Applier,
		User:     e.User,
	}
}

// open opens a unit service and does not run it.
func (e *env) open() *unit.Service {
	GinkgoHelper()
	return MustOpen(unit.OpenService(e.config()))
}

// run opens a unit service and runs it until the spec ends.
func (e *env) run() *unit.Service {
	GinkgoHelper()
	svc := e.open()
	StartRun(svc.Run)
	return svc
}

func (e *env) write(ctx context.Context, f func(gorp.Tx) error) {
	GinkgoHelper()
	Expect(e.db.WithTx(ctx, f)).To(Succeed())
}

// follow stores a remote with folder, and the Core follows its branch main.
func (e *env) follow(ctx context.Context, folder string) remote.Remote {
	GinkgoHelper()
	r := remote.Remote{
		Key:    uuid.New(),
		URL:    "https://127.0.0.1:9/fridge/rig.git",
		Branch: "main",
		Folder: folder,
		Auth: remote.Auth{Variant: remote.TokenAuth{
			TLS: tls.TLS{ServerTrust: tls.ServerTrust{
				Variant: tls.SystemRootsServerTrust{},
			}},
			Username: "rig",
			Token:    e.secret(ctx, "token"),
		}},
	}
	e.write(ctx, func(tx gorp.Tx) error {
		return e.GitRemote.NewWriter(tx).Create(ctx, &r)
	})
	return r
}

// push stores a commit with one file at each path of files, as a fetch does, and moves
// branch from the commit from to it. An empty from is a commit with no parent.
func (e *env) push(
	ctx context.Context,
	branch string,
	from git.Hash,
	files map[string]string,
) git.Hash {
	GinkgoHelper()
	var objects []plumbing.EncodedObject
	tree := newTree(files, &objects)
	return e.pushTree(ctx, branch, from, tree, objects...)
}

// pushTree pushes a commit of tree as push does. It stores only objects with it, so the
// commit lacks its files when they do not hold tree.
func (e *env) pushTree(
	ctx context.Context,
	branch string,
	from git.Hash,
	tree plumbing.Hash,
	objects ...plumbing.EncodedObject,
) git.Hash {
	GinkgoHelper()
	who := object.Signature{Name: "Ana Ruiz", When: time.Unix(1_767_225_600, 0).UTC()}
	c := object.Commit{
		Author: who, Committer: who, Message: "Change the stand", TreeHash: tree,
	}
	if from != "" {
		c.ParentHashes = []plumbing.Hash{plumbing.NewHash(from)}
	}
	var o plumbing.MemoryObject
	Expect(c.Encode(&o)).To(Succeed())
	head := o.Hash().String()
	e.write(ctx, func(tx gorp.Tx) error {
		w := e.Git.NewWriter(tx)
		if err := w.Store(ctx, append(objects, &o)...); err != nil {
			return err
		}
		return w.Follow(ctx, branch, from, head)
	})
	return head
}

// newTree adds the objects of a folder with files to objects and returns its hash.
func newTree(files map[string]string, objects *[]plumbing.EncodedObject) plumbing.Hash {
	GinkgoHelper()
	var tree object.Tree
	folders := make(map[string]map[string]string)
	for p, content := range files {
		name, rest, below := strings.Cut(p, "/")
		if below {
			folders[name] = lo.Assign(folders[name], map[string]string{rest: content})
			continue
		}
		blob := new(plumbing.MemoryObject)
		blob.SetType(plumbing.BlobObject)
		MustSucceed(blob.Write([]byte(content)))
		*objects = append(*objects, blob)
		tree.Entries = append(tree.Entries, object.TreeEntry{
			Name: name, Mode: filemode.Regular, Hash: blob.Hash(),
		})
	}
	for name, below := range folders {
		tree.Entries = append(tree.Entries, object.TreeEntry{
			Name: name, Mode: filemode.Dir, Hash: newTree(below, objects),
		})
	}
	sort.Sort(object.TreeEntrySorter(tree.Entries))
	o := new(plumbing.MemoryObject)
	Expect(tree.Encode(o)).To(Succeed())
	*objects = append(*objects, o)
	return o.Hash()
}

// project stores a new project and returns its key.
func (e *env) project(ctx context.Context) *project.Key {
	GinkgoHelper()
	p := project.Project{Name: uuid.New().String()}
	e.write(ctx, func(tx gorp.Tx) error {
		return e.Project.NewWriter(tx).Create(ctx, &p)
	})
	return &p.Key
}

// apply stores hash as the commit that the unit p last applied from the folder at.
func (e *env) apply(ctx context.Context, p *project.Key, hash git.Hash, at string) {
	GinkgoHelper()
	e.write(ctx, func(tx gorp.Tx) error {
		return e.Commit.NewWriter(tx).Set(ctx, &commit.Commit{
			Project: p, Hash: hash, Path: at,
		})
	})
}

// connect stores a remote for the branch main of r, with folder as the folder of the
// configuration.
func (e *env) connect(ctx context.Context, r testutil.Repository, folder string) {
	GinkgoHelper()
	s := r.ServeHTTPS(nil)
	trusted := certificate.Certificate{Variant: certificate.StoredCertificate{
		Base: certificate.Base{Name: "Git host"},
		Pem: string(pem.EncodeToMemory(&pem.Block{
			Type: "CERTIFICATE", Bytes: s.Certificate().Raw,
		})),
	}}
	e.write(ctx, func(tx gorp.Tx) error {
		return e.Certificate.NewWriter(tx).Create(ctx, &trusted, nil)
	})
	stored := remote.Remote{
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
		return e.GitRemote.NewWriter(tx).Create(ctx, &stored)
	})
}

// user stores a new user with name.
func (e *env) user(ctx context.Context, name string) (u user.User) {
	GinkgoHelper()
	viewer := role.Role{Name: "viewer of " + name}
	e.write(ctx, func(tx gorp.Tx) (err error) {
		if err = e.RBAC.Role.NewWriter(tx, false).Create(ctx, &viewer); err != nil {
			return err
		}
		u, err = e.User.NewWriter(tx).Create(
			ctx, user.User{Name: name, Role: viewer.Key},
		)
		return err
	})
	return u
}
