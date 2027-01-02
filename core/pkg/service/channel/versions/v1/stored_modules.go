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

// storedModules returns a function that gives a new resolver of the modules that source
// reads, which a v0.62 Core stored. It rewrites the text of each module as Casts and
// then Negations do before it reads the members, since the analysis refuses a module
// with a cast or a '-' that they rewrite.
func storedModules(
	renames *Renames,
	ambient []*symbol.Symbol,
	source ModuleSource,
) func() symbol.ModuleResolver {
	var (
		rewritten = map[string]string{}
		modules   func() symbol.ModuleResolver
	)
	load := func(ctx context.Context, path string) (text.Module, error) {
		if _, ok := rewritten[path]; !ok {
			raw, err := source(ctx, path)
			if err != nil {
				return text.Module{}, err
			}
			// A cycle of imports reads the stored text, and does not compile.
			rewritten[path] = raw
			for _, w := range []TextRewriter{
				Casts{Renames: renames, Ambient: ambient, Modules: modules},
				Negations{Renames: renames, Ambient: ambient, Modules: modules},
			} {
				res, err := w.RewriteAll(ctx, []Source{{Text: raw, Form: FormModule}})
				if err != nil {
					return text.Module{}, err
				}
				raw = res[0].Text
			}
			rewritten[path] = raw
		}
		return text.Module{
			Text:     text.Text{Raw: rewritten[path]},
			Channels: names{renames: renames},
		}, nil
	}
	modules = func() symbol.ModuleResolver {
		return text.NewLoader(text.LoaderConfig{
			Source:  load,
			Ambient: func() []*symbol.Symbol { return ambient },
			Config:  Rewriter{}.stored(),
		})
	}
	return modules
}
