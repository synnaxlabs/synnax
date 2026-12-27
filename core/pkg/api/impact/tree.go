// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"

	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/zip"
)

var _ bind.Named = TreeExportRequest{}

// Named implements bind.Named.
func (r TreeExportRequest) Named() []resource.ID {
	ids := make([]resource.ID, len(r.Projects))
	for i, key := range r.Projects {
		ids[i] = project.ResourceID(key)
	}
	return ids
}

// TreeSchema returns the JSON Schema of the files that ExportTree writes, as
// session.Schema makes it. It holds no record, so each user can read it.
func (s *Service) TreeSchema(
	context.Context,
	struct{},
) (TreeSchemaResponse, error) {
	schema, err := session.Schema(s.cfg.ImEx)
	if err != nil {
		return TreeSchemaResponse{}, err
	}
	encoded, err := json.Marshal(schema, jsontext.WithIndent("  "))
	return TreeSchemaResponse{Text: string(encoded) + "\n"}, err
}

// TreeExportResponse holds the files of a tree by their paths from its root. The HTTP
// transport encodes it as a zip archive.
type TreeExportResponse = zip.Files

// ExportTree returns the files of the units of req, as session.Applier.Export writes
// them. The subject needs retrieve on every record and folder that the files show.
func (s *Service) ExportTree(
	ctx context.Context,
	snap bind.Snapshot,
	req TreeExportRequest,
) (TreeExportResponse, error) {
	written, records, err := s.cfg.Applier.Export(ctx, snap, session.Units{
		Projects: req.Projects, Global: req.Global,
	}, snap.Allowed)
	if err != nil {
		return nil, err
	}
	if err = snap.Enforce(records...); err != nil {
		return nil, err
	}
	files := make(TreeExportResponse, len(written))
	for _, f := range written {
		if f.Text != nil {
			files[f.Path] = []byte(*f.Text)
			continue
		}
		if files[f.Path], err = imex.JSONCodec.Encode(f.Envelope); err != nil {
			return nil, err
		}
	}
	return files, nil
}
