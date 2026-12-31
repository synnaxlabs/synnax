// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"context"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/versions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	xconfig "github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration of a Service.
type ServiceConfig struct {
	alamos.Instrumentation
	// DB stores the configuration records.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Group holds the folders that sources name.
	//
	// [REQUIRED]
	Group *group.Service
}

var _ xconfig.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Group = override.Nil(c.Group, other.Group)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("group", c.Group)
	return v.Error()
}

// Service stores the configuration records of the tasks that copy channels.
type Service struct {
	// Config stores link_copy task configuration records.
	Config *config.Service[Config, *Config]
	cfg    ServiceConfig
}

// OpenService opens a Service. The caller must close it.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := xconfig.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg}
	if s.Config, err = config.OpenService(ctx, config.ServiceConfig[Config, *Config]{
		DB:              cfg.DB,
		Instrumentation: cfg.Instrumentation,
		Type:            taskType,
		Ladder:          versions.ConfigLadder,
		References:      configReferences(),
		SetEntryKey:     (*Config).SetKey,
		PatchEntry:      (*Config).Patch,
		HashEntry:       (*Config).HashContent,
		ValidateEntry:   (*Config).Validate,
		ResolveEntry:    s.checkEntry,
		// A task copies the whole Core by default, so it can name a part of any
		// project to leave out or to copy with fewer samples.
		LinksAnyOwner: true,
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// Close closes the Service.
func (s *Service) Close() error { return s.Config.Close() }

// Stores returns the config stores that the Service owns.
func (s *Service) Stores() []config.Store { return []config.Store{s.Config} }

// checkEntry returns a validation error for each source with the item of an earlier
// one, with a folder of another type than channels, or with groups that cannot give two
// extremes, and for each second pair of one project. A folder that does not exist
// passes, since a delete of it leaves its source.
func (s *Service) checkEntry(
	ctx context.Context,
	snap gorp.Snapshot,
	_ string,
	_, c *Config,
) (func(context.Context, gorp.Tx) error, error) {
	v := validate.New()
	checkProjects(v, c.Projects)
	items := make(set.Set[resource.ID], len(c.Sources))
	for i, source := range c.Sources {
		path := []string{"sources", strconv.Itoa(i), "item"}
		id := itemID(source.Item)
		if items.Contains(id) {
			v.Exec(func() error {
				return validate.PathedError(errors.Wrap(
					validate.ErrValidation, "must not be in the list twice",
				), path...)
			})
		}
		items.Add(id)
		// The two extremes take the place of two samples of their group.
		if source.Aggregation == telem.AggregationMinMax && source.Every != 1 &&
			(source.Every < 4 || source.Every%2 != 0) {
			v.Exec(func() error {
				return validate.PathedError(errors.Wrap(
					validate.ErrValidation,
					"must be an even number above 2 for a minimum and maximum",
				), "sources", strconv.Itoa(i), "every")
			})
		}
		if source.Item == nil {
			continue
		}
		folder, ok := source.Item.Variant.(GroupItem)
		if !ok {
			continue
		}
		var g group.Group
		err := s.cfg.Group.NewRetrieve().
			Where(group.MatchKeys(folder.Group)).
			Entry(&g).
			Exec(ctx, snap)
		if errors.Is(err, query.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if g.Scope != resource.TypeChannel {
			v.Exec(func() error {
				return validate.PathedError(errors.Wrap(
					validate.ErrValidation, "must be a folder of channels",
				), path...)
			})
		}
	}
	return nil, v.Error()
}

// checkProjects adds to v an error for each second pair of one project.
func checkProjects(v *validate.Validator, pairs []ProjectPair) {
	projects := make(set.Set[project.Key], len(pairs))
	for i, pair := range pairs {
		here := lo.FromPtr(pair.Project)
		if projects.Contains(here) {
			v.Exec(func() error {
				return validate.PathedError(errors.Wrap(
					validate.ErrValidation, "must not be in the list twice",
				), "projects", strconv.Itoa(i), "project")
			})
		}
		projects.Add(here)
	}
}
