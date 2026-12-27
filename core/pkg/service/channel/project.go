// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	project "github.com/synnaxlabs/synnax/pkg/service/project/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
)

// CheckProject returns a query.ErrNotFound error when no project with key exists, as a
// subject that allowed accepts sees snap, or as anyone sees it when allowed is nil. A
// project that allowed refuses reads as one that does not exist.
func CheckProject(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed func(resource.ID) bool,
	key project.Key,
) error {
	names, err := projectNames(ctx, snap, allowAll(allowed), key)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return query.Newf(query.ErrNotFound, "project %s not found", key)
	}
	return nil
}

// projectNames returns the name of each project with keys that snap holds and allowed
// accepts.
func projectNames(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed func(resource.ID) bool,
	keys ...project.Key,
) (map[project.Key]string, error) {
	var found []project.Project
	if err := gorp.BindValues(gorp.NewRetrieve[project.Key, *project.Project]().
		Where(gorp.MatchKeys[project.Key, *project.Project](keys...)).
		SkipMissingKeys(), &found).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	names := make(map[project.Key]string, len(found))
	for _, p := range found {
		if allowed(p.ResourceID()) {
			names[p.Key] = p.Name
		}
	}
	return names, nil
}

// projectsOf returns the name of the project of each of paths that sits in one, as
// projectNames does.
func projectsOf(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed func(resource.ID) bool,
	paths []Path,
) (map[project.Key]string, error) {
	keys := make([]project.Key, 0, len(paths))
	for _, p := range paths {
		if p.Project != uuid.Nil() {
			keys = append(keys, p.Project)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	return projectNames(ctx, snap, allowed, lo.Uniq(keys)...)
}

// PlaceTexts returns the text of each of paths, as PathTexts does. The name of its
// project follows a path in one, as in "pressure.pt_01 in project stand_3", or the
// words "in another project" when a subject that allowed accepts cannot see that
// project. A nil allowed accepts every record.
func PlaceTexts(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed func(resource.ID) bool,
	paths []Path,
) ([]string, error) {
	names, err := projectsOf(ctx, snap, allowAll(allowed), paths)
	if err != nil {
		return nil, err
	}
	texts := PathTexts(paths)
	for i, p := range paths {
		if name, ok := names[p.Project]; ok {
			texts[i] += " in project " + name
		} else if p.Project != uuid.Nil() {
			texts[i] += " in another project"
		}
	}
	return texts, nil
}

// multipleFound returns the query.ErrMultipleFound error of path, which found hold in
// one project each. It names each of those projects that a subject that allowed accepts
// can see.
func multipleFound(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed func(resource.ID) bool,
	path string,
	found []Channel,
) error {
	paths, err := Paths(ctx, snap, found)
	if err != nil {
		return err
	}
	names, err := projectsOf(ctx, snap, allowed, paths)
	if err != nil {
		return err
	}
	var places []string
	for _, p := range paths {
		if name, ok := names[p.Project]; ok {
			places = append(places, "one in project "+name)
		}
	}
	slices.Sort(places)
	switch hidden := len(paths) - len(places); hidden {
	case 0:
	case 1:
		places = append(places, "one in another project")
	default:
		places = append(places, fmt.Sprintf("%d in other projects", hidden))
	}
	return query.Newf(
		query.ErrMultipleFound,
		"multiple channels found at %s: %s. Name a project to get one of them.",
		path,
		strings.Join(places, " and "),
	)
}
