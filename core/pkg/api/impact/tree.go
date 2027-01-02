// Copyright 2027 Synnax Labs, Inc.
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
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/imex"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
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

// TreeSchema returns the JSON Schema of the files that ExportTree writes and of the
// files of devices, as session.Schema makes it. It holds no record, so each user can
// read it.
func (s *Service) TreeSchema(
	context.Context,
	struct{},
) (TreeSchemaResponse, error) {
	schema, err := session.Schema(s.cfg.ImEx)
	if err != nil {
		return TreeSchemaResponse{}, err
	}
	encoded, err := json.Marshal(schema, jsontext.WithIndent("  "))
	if err != nil {
		return TreeSchemaResponse{}, err
	}
	return TreeSchemaResponse{Text: string(encoded) + "\n"}, nil
}

// ExportTree returns the files of the units of req, as session.Applier.Export writes
// them. The subject needs retrieve on every record and folder that the files show or
// link to, and on every other record that the read of one needs, such as a channel of a
// calculation. A denial on a linked record or on such an other record names only the
// file.
func (s *Service) ExportTree(
	ctx context.Context,
	snap bind.Snapshot,
	req TreeExportRequest,
) (imex.ExportedFiles, error) {
	written, err := s.cfg.Applier.Export(ctx, snap, session.Units{
		Projects: req.Projects, Global: req.Global,
	}, snap.Allowed)
	if err != nil {
		return imex.ExportedFiles{}, err
	}
	var records []resource.ID
	for _, f := range written {
		records = append(append(records, f.Records...), f.Folders...)
	}
	err = s.cfg.Resource.Refuse(ctx, snap, snap.Allowed, lo.Uniq(records))
	denied, refused := errors.AsType[resource.DeniedError](err)
	if refused && denied.Refused == denied.ID {
		return imex.ExportedFiles{}, access.Denied(
			auth.GetSubject(ctx), access.ActionRetrieve, denied.ID,
		)
	}
	if err != nil && !refused {
		return imex.ExportedFiles{}, err
	}
	// An error that names a file comes after the check that the subject can see it.
	f, hidden := lo.Find(written, func(f session.TreeFile) bool {
		return f.HiddenLink || refused && slices.Contains(f.Records, denied.ID)
	})
	if refused || hidden {
		return imex.ExportedFiles{}, errors.Wrapf(
			access.ErrDenied,
			"%s needs a record that %s cannot retrieve", f.Path, auth.GetSubject(ctx),
		)
	}
	return imex.NewExportedFiles(written)
}
