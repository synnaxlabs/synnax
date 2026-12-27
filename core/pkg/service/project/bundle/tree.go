// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bundle

import (
	"context"
	"fmt"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/report"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/zip"
)

// readTree reads the tree of one project in files, with no read of the DB.
func (s *Service) readTree(files zip.Files) (Bundle, error) {
	texts := make(map[string]string, len(files))
	for path, content := range files {
		texts[path] = string(content)
	}
	tree, err := s.copier.ReadProject(texts)
	if err != nil {
		return Bundle{}, err
	}
	return Bundle{tree: &tree}, nil
}

// importTree makes a new project from the tree of b, and stores a status that lists
// each link that it left empty, and one that lists each global item that this Core
// has with other contents.
func (s *Service) importTree(
	ctx context.Context,
	tx gorp.Tx,
	b Bundle,
) (project.Project, error) {
	in, err := s.arcRack(ctx, tx, b)
	if err != nil {
		return project.Project{}, err
	}
	made, err := s.copier.CreateProject(ctx, tx, *b.tree, session.CopyOptions{
		RenameIfTaken: b.RenameIfTaken,
		Rack:          in,
		Retrievable:   b.readable,
		Allows:        b.allows,
	})
	if err != nil {
		return project.Project{}, err
	}
	for _, st := range copyStatuses(made) {
		if err = report.Write(
			ctx,
			tx,
			imex.ImportOptions{Allows: b.allows},
			s.cfg.Status,
			s.cfg.Instrumentation,
			st,
		); err != nil {
			return project.Project{}, err
		}
	}
	return made.Project, nil
}

// arcRack returns the one rack that runs Arc programs and that the importer of b can
// retrieve. It returns the zero ID when there is none or more than one, or when the
// importer cannot put a task on it.
func (s *Service) arcRack(
	ctx context.Context,
	tx gorp.Tx,
	b Bundle,
) (resource.ID, error) {
	var racks []rack.Rack
	if err := s.cfg.Rack.NewRetrieve().
		Where(rack.MatchIntegration(rack.IntegrationArc)).
		Entries(&racks).
		Exec(ctx, tx); err != nil {
		return resource.ID{}, err
	}
	var only resource.ID
	for _, r := range racks {
		if b.readable != nil && !b.readable(r.ResourceID()) {
			continue
		}
		if !only.IsZero() {
			return resource.ID{}, nil
		}
		only = r.ResourceID()
	}
	// A task on a rack needs update on the rack, and a refusal ends the whole import.
	if only.IsZero() || b.allows == nil || !b.allows(access.ActionUpdate, only) {
		return resource.ID{}, nil
	}
	return only, nil
}

// copyStatuses returns the statuses that tell what differs in made from its files.
func copyStatuses(made session.Copy) []status.Status[any] {
	var out []status.Status[any]
	if len(made.Unmatched) > 0 {
		lines := make([]string, 0, len(made.Unmatched)+1)
		lines = append(
			lines,
			"This Core has no match for the records below, so the links to them are "+
				"empty. Set each one before you use it.",
		)
		for _, u := range made.Unmatched {
			lines = append(lines, unmatchedLine(u))
		}
		out = append(out, status.Status[any]{
			Name:        made.Project.Name,
			Variant:     status.VariantError,
			Message:     "Imported with empty links",
			Description: strings.Join(lines, "\n"),
		})
	}
	if len(made.Kept) > 0 {
		lines := make([]string, 0, len(made.Kept)+1)
		lines = append(
			lines,
			"This Core has the global items below with other contents than the files. "+
				"The project uses those of this Core.",
		)
		for _, k := range made.Kept {
			lines = append(lines, keptLine(k))
		}
		out = append(out, status.Status[any]{
			Name:        made.Project.Name,
			Variant:     status.VariantWarning,
			Message:     "Imported with the global items of this Core",
			Description: strings.Join(lines, "\n"),
		})
	}
	return out
}

func keptLine(k session.Kept) string {
	return fmt.Sprintf("- %s `%s`, in `%s`", k.Type, k.Name, k.File)
}

func unmatchedLine(u session.Unmatched) string {
	if u.Type == resource.TypeRack {
		return fmt.Sprintf(
			"- the rack of the Arc in `%s`: this Core has no rack that runs Arc "+
				"programs, or several, or one that the importer cannot change. "+
				"Deploy the Arc to one.",
			u.File,
		)
	}
	return fmt.Sprintf(
		"- %s `%s`, in `%s` at `%s`", u.Type, u.Name, u.File, strings.Join(u.Path, "."),
	)
}
