// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package unit compares each project, and the Global tier, with the Git branch that the
// Core follows. It says how far each one is behind, reads the files that a pull
// applies, lists and commits what the Core changed, and records at which commit each
// one is after
// a push.
package unit

import (
	"context"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

const (
	// SetChannelName is the name of the channel that says that the units changed.
	SetChannelName = "sy_git_unit_set"
	// listKey is the sample of that channel. It holds no unit, so a reader retrieves
	// the list again through its access check.
	listKey = "units"
	// projectsFolder is the folder of the tree that holds the folder of each project.
	// The rest of the tree is the Global tier.
	projectsFolder = "projects"
)

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// DB stores the records of the other services.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Git is the repository of the Core.
	//
	// [REQUIRED]
	Git *git.Service
	// Remote says which branch the Core follows.
	//
	// [REQUIRED]
	Remote *remote.Service
	// Commit holds the commit that each unit last applied or pushed.
	//
	// [REQUIRED]
	Commit *commit.Service
	// Project names the projects, which the repository holds by name.
	//
	// [REQUIRED]
	Project *project.Service
	// Resource checks who can retrieve the records of a file.
	//
	// [REQUIRED]
	Resource *resource.Service
	// Applier writes the files of a unit and compares them with a tree.
	//
	// [REQUIRED]
	Applier *session.Applier
	// User names the author of a commit and of a push.
	//
	// [REQUIRED]
	User *user.Service
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Git = override.Nil(c.Git, other.Git)
	c.Remote = override.Nil(c.Remote, other.Remote)
	c.Commit = override.Nil(c.Commit, other.Commit)
	c.Project = override.Nil(c.Project, other.Project)
	c.Resource = override.Nil(c.Resource, other.Resource)
	c.Applier = override.Nil(c.Applier, other.Applier)
	c.User = override.Nil(c.User, other.User)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("git", c.Git)
	v.NotNil("remote", c.Remote)
	v.NotNil("commit", c.Commit)
	v.NotNil("project", c.Project)
	v.NotNil("resource", c.Resource)
	v.NotNil("applier", c.Applier)
	v.NotNil("user", c.User)
	return v.Error()
}

// Service compares each unit with the branch that the Core follows, and keeps the
// result in memory.
type Service struct {
	cfg     ServiceConfig
	changes observe.Observer[string]
	// stale holds a value when a fact changed that the units come from.
	stale chan struct{}
	// ready closes when Run has compared the units once.
	ready chan struct{}
	stop  []observe.Disconnect
	// mu guards units.
	mu    sync.RWMutex
	units []Unit
}

// OpenService opens a Service. Run compares the units. Close the Service after use.
func OpenService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s := &Service{
		cfg:     cfg,
		changes: observe.New[string](),
		stale:   make(chan struct{}, 1),
		ready:   make(chan struct{}),
	}
	s.watch(cfg.Git.Observe())
	s.watch(cfg.Remote.Observe())
	s.watch(cfg.Commit.Observe())
	return s, nil
}

// watch marks the units as stale on each change of o.
func (s *Service) watch[T any](o observe.Observable[T]) {
	s.stop = append(s.stop, o.OnChange(func(context.Context, T) {
		select {
		case s.stale <- struct{}{}:
		default:
		}
	}))
}

// Run compares the units, and does so again after each change of the branch, of the
// remote, or of the commit of a unit, until ctx ends, then returns nil. Call it once.
func (s *Service) Run(ctx context.Context) error {
	changed := s.update(ctx)
	close(s.ready)
	for {
		if changed {
			s.changes.Notify(ctx, listKey)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.stale:
			changed = s.update(ctx)
		}
	}
}

// Close stops the Service from watching the services that it reads.
func (s *Service) Close() error {
	for _, stop := range s.stop {
		stop()
	}
	return nil
}

// Observe returns an observable that notifies callers when the units changed. The value
// is the same each time and holds no unit.
func (s *Service) Observe() observe.Observable[string] { return s.changes }

// Retrieve returns each unit that has applied a commit, as of the last fetch. It
// returns none when the Core follows no branch, did not fetch it yet, or failed to read
// it, which the log says.
//
// It waits until Run has compared the units once, which can take seconds for a branch
// with a long history. It returns the error of ctx when ctx ends first.
func (s *Service) Retrieve(ctx context.Context) ([]Unit, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.ready:
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.units), nil
}

// update compares the units and reports whether the result changed. A failure leaves no
// units, because an old result could say that a unit is current when it is not.
func (s *Service) update(ctx context.Context) (changed bool) {
	units, err := s.compare(ctx)
	if ctx.Err() != nil {
		return false
	}
	if err != nil {
		s.cfg.L.Error("failed to compare the units with Git", zap.Error(err))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	changed = !slices.EqualFunc(s.units, units, equal)
	s.units = units
	return changed
}

func equal(a, b Unit) bool {
	return a.State == b.State && lo.FromPtr(a.Project) == lo.FromPtr(b.Project)
}

func (s *Service) compare(ctx context.Context) ([]Unit, error) {
	var (
		followed remote.Remote
		head     git.Hash
		commits  []commit.Commit
	)
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		err := s.cfg.Remote.NewRetrieve().Entry(&followed).Exec(ctx, snap)
		if err != nil {
			return err
		}
		head, err = s.cfg.Git.NewReader(snap).RemoteHead(ctx, followed.Branch)
		if err != nil {
			return err
		}
		return s.cfg.Commit.NewRetrieve().Entries(&commits).Exec(ctx, snap)
	}); errors.Is(err, query.ErrNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	folders := make([]git.Folder, len(commits))
	for i, c := range commits {
		folders[i] = folderOf(c.Project == nil, c.Hash, followed.Folder, c.Path)
	}
	// The walk reads objects by hash, and those never change, so it holds no snapshot.
	distances, err := s.cfg.Git.NewReader(s.cfg.DB).Behind(ctx, head, folders...)
	if err != nil {
		return nil, err
	}
	units := make([]Unit, len(commits))
	for i, c := range commits {
		units[i] = Unit{Project: c.Project, State: stateOf(distances[i])}
	}
	return units, nil
}

// folderOf returns the folder of a unit at the commit hash. root is the folder of the
// configuration in the repository, and at the folder of the unit in root.
func folderOf(isGlobal bool, hash git.Hash, root, at string) git.Folder {
	f := git.Folder{Commit: hash, Path: path.Join(root, at), Ignore: isNoRecord}
	if isGlobal {
		f.Ignore = isNotGlobal
	}
	return f
}

// isNoRecord reports whether an apply passes over an entry in the folder of a unit: a
// hidden one, or a file that is not JSON, such as a README.
func isNoRecord(name string, isFolder bool) bool {
	return strings.HasPrefix(name, ".") || !isFolder && path.Ext(name) != ".json"
}

// isNotGlobal is isNoRecord for the Global tier, which holds no project.
func isNotGlobal(name string, isFolder bool) bool {
	return name == projectsFolder || isNoRecord(name, isFolder)
}

func stateOf(d git.Distance) State {
	switch {
	case !d.Held:
		return State{Variant: OffBranchState{}}
	case !d.Exists:
		return State{Variant: MissingState{}}
	case d.Changes > 0:
		return State{Variant: BehindState{Commits: uint32(d.Changes)}}
	default:
		return State{Variant: CurrentState{}}
	}
}
