// Copyright 2026 Synnax Labs, Inc.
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

// moduleRewrite rewrites src, and reads each module that it imports from modules, the
// rewritten texts by import path.
type moduleRewrite = func(
	ctx context.Context,
	src Source,
	modules map[string]string,
) (Result, error)

// newModuleLoader returns a loader of the modules of source, each with the text that
// rewrite gives, since the analysis refuses the stored text of a module that rewrite
// changes. It adds each text to modules.
func newModuleLoader(
	source ModuleSource,
	modules map[string]string,
	renames *Renames,
	ambient []*symbol.Symbol,
	rewrite moduleRewrite,
) *text.Loader {
	return text.NewLoader(text.LoaderConfig{
		Source: func(ctx context.Context, path string) (text.Module, error) {
			if _, ok := modules[path]; !ok {
				raw, err := source(ctx, path)
				if err != nil {
					return text.Module{}, err
				}
				// A cycle of imports reads the stored text, and does not compile.
				modules[path] = raw
				res, err := rewrite(ctx, Source{Text: raw, Form: FormModule}, modules)
				if err != nil {
					return text.Module{}, err
				}
				modules[path] = res.Text
			}
			return text.Module{
				Text:     text.Text{Raw: modules[path]},
				Channels: names{renames: renames},
			}, nil
		},
		Ambient: func() []*symbol.Symbol { return ambient },
	})
}
