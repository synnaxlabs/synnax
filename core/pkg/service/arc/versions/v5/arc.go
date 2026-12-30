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
	"github.com/synnaxlabs/x/telem"
)

var _ imex.BodyExporter = Arc{}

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
	// Units holds at most one unit for each channel.
	Units []FileUnit `json:"units"`
}

// unitsBody is the body of v4 with the units of the Arc.
type unitsBody struct {
	v4.FileBody
	FileUnits
}

// ExportBody implements imex.BodyExporter with the body of v4, and each channel whose
// unit the Arc is older than. The channel lists are compile records that hold the keys
// of this Core, so no file carries them.
func (a Arc) ExportBody() any {
	b := a.Base()
	base := v4.Base{Key: b.Key, Name: b.Name, Source: b.Source, Directory: b.Directory}
	old := v4.Arc{Variant: v4.AutomationArc{Base: base}}
	if _, ok := a.Variant.(ModuleArc); ok {
		old.Variant = v4.ModuleArc{Base: base}
	}
	body := unitsBody{FileBody: old.FileBody()}
	for _, u := range b.Units {
		if u.Unit == channel.UnitKey(telem.UnknownUnit) {
			body.Units = append(body.Units, FileUnit{Channel: u.Channel})
		}
	}
	if len(body.Units) == 0 {
		return body.FileBody
	}
	return body
}
