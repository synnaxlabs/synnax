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

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/report"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/zip"
)

// readTree reads the tree of one project in files, with no read of the DB.
func (s *Service) readTree(ctx context.Context, files zip.Files) (Bundle, error) {
	texts := make(map[string]string, len(files))
	for path, content := range files {
		texts[path] = string(content)
	}
	tree, err := s.copier.ReadProject(ctx, texts)
	if err != nil {
		return Bundle{}, err
	}
	return Bundle{tree: &tree}, nil
}

// importTree makes a new project from the tree of b. It stores the statuses that
// copyStatuses returns for it.
func (s *Service) importTree(
	ctx context.Context,
	tx gorp.Tx,
	b Bundle,
) (project.Project, error) {
	made, err := s.copier.CreateProject(ctx, tx, *b.tree, session.CopyOptions{
		RenameIfTaken: b.RenameIfTaken,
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

// copyStatuses returns the statuses that tell what differs in made from its files: each
// Arc to deploy, each empty link, each task with auto start in its file, and each
// global item that this Core has with other contents.
func copyStatuses(made session.Copy) []status.Status[any] {
	var out []status.Status[any]
	arcs, empty := lo.FilterReject(
		made.Unmatched,
		func(u session.Unmatched, _ int) bool {
			return u.Type == resource.TypeRack
		},
	)
	if len(arcs) > 0 {
		lines := make([]string, 0, len(arcs)+1)
		lines = append(
			lines,
			"The Arcs below are deployed on the Core that they come from. Deploy each "+
				"one that this Core must run.",
		)
		for _, a := range arcs {
			lines = append(lines, "- `"+a.File+"`")
		}
		out = append(out, status.Status[any]{
			Name:        made.Project.Name,
			Variant:     status.VariantWarning,
			Message:     "Imported Arcs that are not deployed",
			Description: strings.Join(lines, "\n"),
		})
	}
	if len(empty) > 0 {
		lines := make([]string, 0, len(empty)+1)
		lines = append(
			lines,
			"This Core has no match for the records below, so the links to them are "+
				"empty. Set each one before you use it.",
		)
		for _, u := range empty {
			lines = append(lines, unmatchedLine(u))
		}
		out = append(out, status.Status[any]{
			Name:        made.Project.Name,
			Variant:     status.VariantError,
			Message:     "Imported with empty links",
			Description: strings.Join(lines, "\n"),
		})
	}
	if len(made.Starting) > 0 {
		out = append(out, startingStatus(made))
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

// startingStatus returns the status that lists each new task whose file has auto start
// on, and whether the task keeps it.
func startingStatus(made session.Copy) status.Status[any] {
	off, on := lo.FilterReject(
		made.Starting, func(s session.Starting, _ int) bool { return s.Off },
	)
	st := status.Status[any]{
		Name:    made.Project.Name,
		Variant: status.VariantWarning,
		Message: "Imported tasks that start with the Driver",
	}
	lines := make([]string, 0, len(made.Starting)+3)
	if len(on) > 0 {
		lines = append(
			lines,
			"The tasks below start each time the Driver starts. Turn auto start off on "+
				"each one that must not.",
		)
		for _, s := range on {
			lines = append(lines, "- `"+s.File+"`")
		}
	} else {
		st.Message = "Turned off auto start on imported tasks"
	}
	if len(off) > 0 {
		if len(on) > 0 {
			lines = append(lines, "")
		}
		lines = append(
			lines,
			"Auto start is off on the tasks below, because another task of this Core "+
				"starts on the same device. Turn it on for only one of the two.",
		)
		for _, s := range off {
			lines = append(lines, offLine(s))
		}
	}
	st.Description = strings.Join(lines, "\n")
	return st
}

func offLine(s session.Starting) string {
	return fmt.Sprintf(
		"- `%s`, on %s `%s`",
		s.File, resource.Noun(s.Device.ID.Type), s.Device.Name,
	)
}

func keptLine(k session.Kept) string {
	return fmt.Sprintf("- %s `%s`, in `%s`", resource.Noun(k.Type), k.Name, k.File)
}

func unmatchedLine(u session.Unmatched) string {
	return fmt.Sprintf(
		"- %s `%s`, in `%s` at `%s`",
		resource.Noun(u.Type), u.Name, u.File, strings.Join(u.Path, "."),
	)
}
