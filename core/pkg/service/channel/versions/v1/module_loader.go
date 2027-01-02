// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"context"

	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
)

// ModuleSource returns the text of the module at an import path, or an error when the
// path holds none.
type ModuleSource = func(ctx context.Context, path string) (string, error)

// newStoredModules returns a function that makes a resolver of the modules of source
// for
// one text. Each module has the text that rewrite gives, since the analysis refuses the
// stored text of a module that rewrite changes.
func newStoredModules(
	renames *Renames,
	ambient []*symbol.Symbol,
	source ModuleSource,
	rewrite func(ctx context.Context, src Source) (string, error),
) func() symbol.ModuleResolver {
	rewritten := make(map[string]string)
	load := func(ctx context.Context, path string) (text.Module, error) {
		if _, ok := rewritten[path]; !ok {
			raw, err := source(ctx, path)
			if err != nil {
				return text.Module{}, err
			}
			// A cycle of imports reads the stored text, and does not compile.
			rewritten[path] = raw
			if raw, err = rewrite(
				ctx,
				Source{Text: raw, Form: FormModule},
			); err != nil {
				return text.Module{}, err
			}
			rewritten[path] = raw
		}
		return text.Module{
			Text:     text.Text{Raw: rewritten[path]},
			Channels: names{renames: renames},
		}, nil
	}
	return func() symbol.ModuleResolver {
		return text.NewLoader(text.LoaderConfig{
			Source:  load,
			Ambient: func() []*symbol.Symbol { return ambient },
		})
	}
}
