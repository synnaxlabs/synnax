// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex

import (
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
)

// NewExportedFiles returns the text of each of files, and the links that they leave
// out.
func NewExportedFiles(files []session.TreeFile) (ExportedFiles, error) {
	res := ExportedFiles{Files: make(map[string]string, len(files))}
	for _, f := range files {
		text, err := f.Content()
		if err != nil {
			return ExportedFiles{}, err
		}
		res.Files[f.Path] = text
		for _, link := range f.Unnamed {
			res.Unnamed = append(res.Unnamed, UnnamedLink{
				Path:   f.Path,
				Record: link.Record,
				Field:  strings.Join(link.Path, "."),
				Target: link.Target,
				Name:   lo.EmptyableToPtr(link.Name),
			})
		}
	}
	return res, nil
}
