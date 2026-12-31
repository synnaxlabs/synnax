// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framework

import (
	"bytes"
	"cmp"
	"slices"
	"text/template"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/resolution"
)

// GenerateConstants returns one file with the given name for each output path that
// holds a constant in the domain, in the order of the paths. Each file is tmpl over
// what data returns for its path.
func GenerateConstants(
	req *plugin.Request,
	domain, filename string,
	tmpl *template.Template,
	data func(path string, constants []resolution.Constant) any,
) (*plugin.Response, error) {
	resp := &plugin.Response{}
	byPath := lo.GroupBy(
		req.Resolutions.Constants,
		func(k resolution.Constant) string { return k.OutputPath(domain) },
	)
	delete(byPath, "")
	for path, constants := range byPath {
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, data(path, constants)); err != nil {
			return nil, err
		}
		resp.Files = append(resp.Files, plugin.File{
			Path:    path + "/" + filename,
			Content: buf.Bytes(),
		})
	}
	slices.SortFunc(resp.Files, func(a, b plugin.File) int {
		return cmp.Compare(a.Path, b.Path)
	})
	return resp, nil
}
