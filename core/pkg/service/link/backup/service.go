// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package backup keeps the newest backups of linked Cores on this Core, as the links
// say. The backups outlive the link.
package backup

import (
	"context"
	"io"
	"reflect"
	"strings"
	"sync"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/config"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ResourceKey is the key of the built-in resource that access control checks for the
// backups that this Core keeps of linked Cores. It is not the key for the backups of
// this Core itself: a right to back up this Core opens no backup of another.
const ResourceKey = "link_backup"

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// DB is the database that holds the links.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Storage holds the files of the backups in its storage directory.
	//
	// [REQUIRED]
	Storage *storage.Layer
	// Link reads the links, and logs in to the Cores that they lead to.
	//
	// [REQUIRED]
	Link *link.Service
	// Core holds the name of this Core, which the status of each link says.
	//
	// [REQUIRED]
	Core *core.Service
	// Status stores how the backups of each link go.
	//
	// [REQUIRED]
	Status *status.Service
	// Clock tells the time, and ends each wait.
	//
	// [OPTIONAL] - Defaults to the clock of this computer.
	Clock xtime.Clock
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Storage = override.Nil(c.Storage, other.Storage)
	c.Link = override.Nil(c.Link, other.Link)
	c.Core = override.Nil(c.Core, other.Core)
	c.Status = override.Nil(c.Status, other.Status)
	c.Clock = override.Nil(c.Clock, other.Clock)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("storage", c.Storage)
	v.NotNil("link", c.Link)
	v.NotNil("core", c.Core)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service holds the backups of linked Cores, and makes them while it runs. It is safe
// for concurrent use.
type Service struct {
	cfg   ServiceConfig
	files xfs.FS
	mu    sync.Mutex
	// downloading holds the cluster key of each Core that a keeper downloads from. Two
	// links can lead to one Core.
	downloading set.Set[uuid.UUID]
}

// OpenService opens a Service.
func OpenService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{Clock: xtime.Real}, cfgs...)
	if err != nil {
		return nil, err
	}
	s := &Service{
		cfg:         cfg,
		downloading: make(set.Set[uuid.UUID]),
	}
	if s.files, err = cfg.Storage.Folder(dirname); err != nil {
		return nil, err
	}
	return s, nil
}

// Run keeps the backups of each linked Core whose link says so, until ctx ends. At most
// one Run can go on at a time.
func (s *Service) Run(ctx context.Context) error {
	if err := s.removePartials(); err != nil {
		s.cfg.L.Error("failed to delete partial backups", zap.Error(err))
	}
	retries, err := s.newWaits(linkInterval, lookInterval)
	if err != nil {
		return err
	}
	changed := make(chan struct{}, 1)
	defer s.cfg.DB.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
		for range s.cfg.Link.Changes(c) {
			wake(changed)
			return
		}
	})()
	keepers := make(map[link.Key]*running)
	defer func() {
		for _, r := range keepers {
			s.stop(r)
		}
	}()
	for {
		if err = s.follow(ctx, keepers); err == nil {
			retries.Reset()
			select {
			case <-ctx.Done():
				return nil
			case <-changed:
			}
			continue
		}
		if ctx.Err() == nil {
			s.cfg.L.Error("failed to follow the links with backups", zap.Error(err))
		}
		if !retries.WaitOr(ctx, changed) {
			return nil
		}
	}
}

// running is a keeper that runs.
type running struct {
	io.Closer
	wake chan struct{}
	// link is the link that the keeper looked at last, or looks at next.
	link link.Link
}

// wake makes the reader of c go on, once for many calls.
func wake(c chan<- struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// stop ends r, and its download.
func (s *Service) stop(r *running) {
	if err := r.Close(); err != nil {
		s.cfg.L.Error("failed to keep the backups of a linked Core", zap.Error(err))
	}
}

// follow makes keepers hold one keeper for each link with backups, and makes each whose
// link changed look at it again. It deletes the status of every other link, also one
// that an earlier Run left.
func (s *Service) follow(ctx context.Context, keepers map[link.Key]*running) error {
	links, err := s.links(ctx)
	if err != nil {
		return err
	}
	keep := make(set.Set[link.Key], len(links))
	for _, l := range links {
		keep.Add(l.Key)
	}
	for key, r := range keepers {
		if !keep.Contains(key) {
			s.stop(r)
			delete(keepers, key)
		}
	}
	for _, l := range links {
		if r, ok := keepers[l.Key]; ok {
			// A wake also ends the long waits after a failure.
			if !reflect.DeepEqual(r.link, l) {
				r.link = l
				wake(r.wake)
			}
			continue
		}
		if keepers[l.Key], err = s.start(ctx, l); err != nil {
			delete(keepers, l.Key)
			return err
		}
	}
	return s.deleteStatuses(ctx, keep)
}

func (s *Service) start(ctx context.Context, l link.Link) (*running, error) {
	k, err := newKeeper(s, l.Key)
	if err != nil {
		return nil, err
	}
	sCtx, cancel := signal.WithCancel(
		ctx, signal.WithInstrumentation(s.cfg.Instrumentation),
	)
	sCtx.Go(k.run, signal.WithRetryOnPanic())
	return &running{
		Closer: signal.NewHardShutdown(sCtx, cancel), wake: k.wake, link: l,
	}, nil
}

// links returns the links with backups.
func (s *Service) links(ctx context.Context) ([]link.Link, error) {
	var links []link.Link
	err := s.cfg.Link.NewRetrieve().
		Where(link.Match(func(_ gorp.Context, _ link.Retrieve, l *link.Link) (bool, error) {
			return l.Backups != nil, nil
		})).
		Entries(&links).
		Exec(ctx, s.cfg.DB)
	return links, err
}

// deleteStatuses deletes the status of each link that keep does not hold.
func (s *Service) deleteStatuses(
	ctx context.Context,
	keep set.Set[link.Key],
) error {
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var stored []status.Status[StatusDetails]
		if err := s.cfg.Status.NewRetrieve[StatusDetails]().
			WherePrefix(statusPrefix).
			Entries(&stored).
			Exec(ctx, tx); err != nil {
			return err
		}
		w := s.cfg.Status.NewWriter(tx)
		for _, st := range stored {
			key, err := uuid.Parse(strings.TrimPrefix(st.Key, statusPrefix))
			if err == nil && keep.Contains(key) {
				continue
			}
			if err = w.Delete(ctx, st.Key); err != nil {
				return err
			}
		}
		return nil
	})
}
