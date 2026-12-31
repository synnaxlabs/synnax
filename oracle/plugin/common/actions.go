// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package common holds the code that the language plugins share.
package common

import (
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
)

// GenerateActions returns a file named filename in the lang output path of each struct
// or union in req that declares actions, except the types that skip returns true for.
// generate returns the content of the file of each type. GenerateActions returns an
// error when two such types share an output path, as their actions declare the same
// names.
func GenerateActions(
	req *plugin.Request,
	lang, filename string,
	skip func(typ resolution.Type, lang string) bool,
	generate func(
		typ resolution.Type,
		actions []resolution.Action,
		outputPath string,
		req *plugin.Request,
	) ([]byte, error),
) (*plugin.Response, error) {
	resp := &plugin.Response{Files: make([]plugin.File, 0)}
	types := append(req.Resolutions.StructTypes(), req.Resolutions.UnionTypes()...)
	owners := make(map[string]string)
	for _, typ := range types {
		actions := typ.Actions()
		if len(actions) == 0 || skip(typ, lang) {
			continue
		}
		outputPath := output.GetPath(typ, lang)
		if outputPath == "" {
			continue
		}
		if other, ok := owners[outputPath]; ok {
			return nil, errors.Newf(
				"%s: only one type with actions is allowed per output, found %s and %s",
				outputPath,
				other,
				typ.QualifiedName,
			)
		}
		owners[outputPath] = typ.QualifiedName
		content, err := generate(typ, actions, outputPath, req)
		if err != nil {
			return nil, err
		}
		resp.Files = append(resp.Files, plugin.File{
			Path:    outputPath + "/" + filename,
			Content: content,
		})
	}
	return resp, nil
}
