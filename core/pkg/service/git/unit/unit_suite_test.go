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
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func TestUnit(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Git Unit Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// env is a unit service that runs, and the services that it reads.
type env struct {
	db       *gorp.DB
	git      *git.Service
	remote   *remote.Service
	commit   *commit.Service
	projects *project.Service
	users    *user.Service
	secrets  *secret.Service
	certs    *certificate.Service
}

// openEnv opens the services that a unit service reads on a new database.
func openEnv(ctx context.Context) *env {
	GinkgoHelper()
	e := &env{db: DeferClose(gorp.Wrap(memkv.New()))}
	StartRun(e.db.Run)
	statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: e.db}))
	e.secrets = secrettestutil.OpenService(ctx, e.db)
	e.certs = MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
		DB:      e.db,
		Secret:  e.secrets,
		Status:  statuses,
		Rack:    secrettestutil.CoreRack,
		HostKey: 1,
	}))
	e.projects = MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: e.db}))
	e.users = MustOpen(user.OpenService(ctx, user.ServiceConfig{DB: e.db}))
	e.commit = MustOpen(commit.OpenService(ctx, commit.ServiceConfig{DB: e.db}))
	e.git = MustOpen(git.OpenService(ctx, git.ServiceConfig{DB: e.db}))
	e.remote = MustOpen(remote.OpenService(ctx, remote.ServiceConfig{
		DB:          e.db,
		Git:         e.git,
		Status:      statuses,
		Secret:      e.secrets,
		Certificate: e.certs,
		Rack:        secrettestutil.CoreRack,
	}))
	return e
}

// secret stores value in a new secret and returns its key.
func (e *env) secret(ctx context.Context, value string) secret.Key {
	GinkgoHelper()
	s := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: uuid.New().String()},
	}}
	e.write(ctx, func(tx gorp.Tx) error {
		return e.secrets.NewWriter(tx).Create(ctx, &s, []byte(value))
	})
	return s.Base().Key
}

func (e *env) config() unit.ServiceConfig {
	return unit.ServiceConfig{
		DB:      e.db,
		Git:     e.git,
		Remote:  e.remote,
		Commit:  e.commit,
		Project: e.projects,
		User:    e.users,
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
		return e.remote.NewWriter(tx).Create(ctx, &r)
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
		w := e.git.NewWriter(tx)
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
		return e.projects.NewWriter(tx).Create(ctx, &p)
	})
	return &p.Key
}

// apply stores hash as the commit that the unit p last applied from the folder at.
func (e *env) apply(ctx context.Context, p *project.Key, hash git.Hash, at string) {
	GinkgoHelper()
	e.write(ctx, func(tx gorp.Tx) error {
		return e.commit.NewWriter(tx).Set(ctx, &commit.Commit{
			Project: p, Hash: hash, Path: at,
		})
	})
}
