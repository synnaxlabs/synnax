// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5

import (
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
)

var _ imex.BodyExporter = File{}

// FileUnit is the unit that the numbers of an Arc are in for one channel, as the file
// of the Arc carries it. The key of a unit means nothing on another Core.
type FileUnit struct {
	// Channel is the channel.
	Channel channel.Key `json:"channel"`
	// Unit is the text of the unit. Empty text means that the numbers are from before
	// the channel had a unit.
	Unit string `json:"unit"`
}

// FileUnits are the units in the file of an Arc.
type FileUnits struct {
	// Units holds at most one unit for each channel, or nil for none.
	Units []FileUnit `json:"units,omitzero"`
}

// File is an Arc with the units that its file names.
type File struct {
	Arc
	FileUnits
}

// fileBody is the body of v4 with the units of the Arc.
type fileBody struct {
	v4.FileBody
	FileUnits
}

// ExportBody implements imex.BodyExporter with the body of v4 and the units of f. The
// channel lists are compile records that hold the keys of this Core, so no file carries
// them.
func (f File) ExportBody() any {
	b := f.Base()
	base := v4.Base{Key: b.Key, Name: b.Name, Source: b.Source, Directory: b.Folder}
	old := v4.Arc{Variant: v4.AutomationArc{Base: base}}
	if _, ok := f.Variant.(ModuleArc); ok {
		old.Variant = v4.ModuleArc{Base: base}
	}
	return fileBody{FileBody: old.FileBody(), FileUnits: f.FileUnits}
}
