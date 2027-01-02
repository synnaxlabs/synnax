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
	"cmp"
	"context"
	"slices"

	"github.com/go-json-experiment/json"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/encoding/zip"
)

// Plan returns what Import does with b, as far as a person must know or pick it. It
// writes what Import writes in tx, so it finds each error that only a write finds, and
// the caller must roll tx back. The plan of a bundle that is no tree has no lines.
func (s *Service) Plan(
	ctx context.Context,
	tx gorp.Tx,
	b Bundle,
) (impact.CopyPlan, error) {
	lines := []impact.UnitLine{}
	if b.tree == nil {
		b.Token = ""
		if _, err := s.Import(ctx, tx, b); err != nil {
			return impact.CopyPlan{}, err
		}
	} else {
		made, err := s.copier.Plan(ctx, tx, *b.tree, b.copyOptions())
		if err != nil {
			return impact.CopyPlan{}, err
		}
		lines = append(lines, made.Lines...)
	}
	token, err := b.token(lines)
	if err != nil {
		return impact.CopyPlan{}, err
	}
	return impact.CopyPlan{Lines: lines, Token: token}, nil
}

func (b Bundle) copyOptions() session.CopyOptions {
	return session.CopyOptions{
		RenameIfTaken: b.RenameIfTaken,
		Retrievable:   b.readable,
		Allows:        b.allows,
	}
}

// checkToken returns an impact.PlanChangedError when b has a token that is not the one
// of its plan with lines.
func (b Bundle) checkToken(lines []impact.UnitLine) error {
	if b.Token == "" {
		return nil
	}
	token, err := b.token(lines)
	if err != nil {
		return err
	}
	if token != b.Token {
		return impact.PlanChangedError{}
	}
	return nil
}

// token returns the token of the plan of b with lines: a hash of the files, the picks,
// and what a person sees of the lines. The text of a line that the files hold is not in
// it, since the files are.
func (b Bundle) token(lines []impact.UnitLine) (string, error) {
	lines = append([]impact.UnitLine{}, lines...)
	for i := range lines {
		lines[i].After, lines[i].AfterText = nil, nil
	}
	picks := slices.SortedStableFunc(
		slices.Values(b.picks),
		func(a, b impact.CopyPick) int { return cmp.Compare(a.Path, b.Path) },
	)
	encoded, err := json.Marshal(struct {
		File          string
		RenameIfTaken bool
		Files         zip.Files
		Picks         []impact.CopyPick
		Lines         []impact.UnitLine
	}{
		File:          b.file,
		RenameIfTaken: b.RenameIfTaken,
		Files:         b.files,
		Picks:         picks,
		Lines:         lines,
	}, json.Deterministic(true))
	if err != nil {
		return "", err
	}
	h := content.NewHash()
	h.Bytes(encoded)
	return h.Sum(), nil
}
