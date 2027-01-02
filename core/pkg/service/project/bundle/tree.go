// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/zip"
)

// readTree reads the tree of one project in files with picks, with no read of the DB.
func (s *Service) readTree(
	ctx context.Context,
	files zip.Files,
	picks []impact.CopyPick,
) (Bundle, error) {
	texts := make(map[string]string, len(files))
	for path, content := range files {
		texts[path] = string(content)
	}
	tree, err := s.copier.ReadProject(ctx, texts, picks)
	if err != nil {
		return Bundle{}, err
	}
	return Bundle{tree: &tree}, nil
}

// importTree makes a new project from the tree of b. It stores the statuses that
// copyStatuses returns for it, and one that lists each link by channel key.
func (s *Service) importTree(
	ctx context.Context,
	tx gorp.Tx,
	b Bundle,
) (project.Project, error) {
	made, err := s.copier.CreateProject(ctx, tx, *b.tree, b.copyOptions())
	if err != nil {
		return project.Project{}, err
	}
	if err = b.checkToken(made.Lines); err != nil {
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
	if err = session.ReportKeyLinks(
		ctx,
		tx,
		imex.ImportOptions{Allows: b.allows},
		s.cfg.Status,
		s.cfg.Resource,
		s.cfg.Instrumentation,
		made.Project.ResourceID(),
		made.KeyLinks,
	); err != nil {
		return project.Project{}, err
	}
	return made.Project, nil
}

// copyStatuses returns the statuses that tell what differs in made from its files: each
// Arc to deploy, each empty link, each device left out, each task with auto start in
// its file, each global item that this Core has with other contents, and each retention
// rule left out.
func copyStatuses(made session.Copy) []status.Status[any] {
	var out []status.Status[any]
	arcs, empty := lo.FilterReject(
		made.Unmatched,
		func(u session.Unmatched, _ int) bool {
			return u.Type == resource.TypeRack
		},
	)
	if len(arcs) > 0 {
		out = append(out, status.Status[any]{
			Name:    made.Project.Name,
			Variant: status.VariantWarning,
			Message: "Imported Arcs that are not deployed",
			Description: listed(
				"The Arcs below are deployed on the Core that they come from. Deploy "+
					"each one that this Core must run.",
				arcs,
				func(u session.Unmatched) string { return "- `" + u.File + "`" },
			),
		})
	}
	if len(empty) > 0 {
		out = append(out, status.Status[any]{
			Name:    made.Project.Name,
			Variant: status.VariantError,
			Message: "Imported with empty links",
			Description: listed(
				"This Core has no match for the records below, so the links to them are "+
					"empty. Set each one before you use it.",
				empty,
				unmatchedLine,
			),
		})
	}
	if devices := lo.Filter(made.Lines, func(l impact.UnitLine, _ int) bool {
		return *l.Choice == impact.UnitChoiceKeep
	}); len(devices) > 0 {
		out = append(out, devicesStatus(made.Project.Name, devices))
	}
	if len(made.Starting) > 0 {
		out = append(out, startingStatus(made))
	}
	if len(made.Kept) > 0 {
		out = append(out, status.Status[any]{
			Name:    made.Project.Name,
			Variant: status.VariantWarning,
			Message: "Imported with the global items of this Core",
			Description: listed(
				"This Core has the global items below with other contents than the "+
					"files. The project uses those of this Core.",
				made.Kept,
				keptLine,
			),
		})
	}
	if len(made.LeftOut) > 0 {
		out = append(out, leftOutStatus(made))
	}
	return out
}

// listed returns intro with the line of each of items below it.
func listed[T any](intro string, items []T, line func(T) string) string {
	lines := make([]string, 0, len(items)+1)
	lines = append(lines, intro)
	for _, item := range items {
		lines = append(lines, line(item))
	}
	return strings.Join(lines, "\n")
}

// devicesStatus returns the status that lists left, the lines of the devices that the
// copy to the project with name left out.
func devicesStatus(name string, left []impact.UnitLine) status.Status[any] {
	return status.Status[any]{
		Name:    name,
		Variant: status.VariantWarning,
		Message: "Imported without some devices",
		Description: listed(
			"The import left out the devices below. Set up each one that a task needs on "+
				"this Core.",
			left,
			func(l impact.UnitLine) string { return "- `" + l.Path + "`" },
		),
	}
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
	var parts []string
	if len(on) > 0 {
		parts = append(parts, listed(
			"The tasks below start each time the Driver starts. Turn auto start off on "+
				"each one that must not.",
			on,
			func(s session.Starting) string { return "- `" + s.File + "`" },
		))
	} else {
		st.Message = "Turned off auto start on imported tasks"
	}
	if len(off) > 0 {
		parts = append(parts, listed(
			"Auto start is off on the tasks below, because another task of this Core "+
				"starts on the same device. Turn it on for only one of the two.",
			off,
			offLine,
		))
	}
	st.Description = strings.Join(parts, "\n\n")
	return st
}

// leftOutStatus returns the status that lists each retention rule that the copy left
// out.
func leftOutStatus(made session.Copy) status.Status[any] {
	return status.Status[any]{
		Name:    made.Project.Name,
		Variant: status.VariantWarning,
		Message: "Imported without some retention rules",
		Description: listed(
			"The import left out the retention rules below, so this Core can keep the "+
				"data of the project for a different time than the files say.",
			made.LeftOut,
			leftOutLine,
		),
	}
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

func leftOutLine(l session.LeftOut) string {
	at := "`" + l.File + "`"
	if len(l.Path) > 0 {
		at += " at `" + strings.Join(l.Path, ".") + "`"
	}
	return fmt.Sprintf("- %s: %s", at, l.Reason)
}

func unmatchedLine(u session.Unmatched) string {
	return fmt.Sprintf(
		"- %s `%s`, in `%s` at `%s`",
		resource.Noun(u.Type), u.Name, u.File, strings.Join(u.Path, "."),
	)
}
