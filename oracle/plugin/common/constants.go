// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package common

import (
	"cmp"
	"slices"
	"text/template"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/resolution"
)

// GenerateConstants returns a file named filename in each lang output path that holds
// a constant of req, sorted by path. The file is tmpl executed with the data that
// data returns for the path and its constants.
func GenerateConstants(
	req *plugin.Request,
	lang, filename string,
	tmpl *template.Template,
	data func(path string, constants []resolution.Constant) any,
) (*plugin.Response, error) {
	resp := &plugin.Response{}
	byPath := lo.GroupBy(
		req.Resolutions.Constants,
		func(k resolution.Constant) string { return k.OutputPath(lang) },
	)
	delete(byPath, "")
	for path, constants := range byPath {
		content, err := plugin.Render(tmpl, data(path, constants))
		if err != nil {
			return nil, err
		}
		resp.Files = append(resp.Files, plugin.File{
			Path:    path + "/" + filename,
			Content: content,
		})
	}
	slices.SortFunc(resp.Files, func(a, b plugin.File) int {
		return cmp.Compare(a.Path, b.Path)
	})
	return resp, nil
}
