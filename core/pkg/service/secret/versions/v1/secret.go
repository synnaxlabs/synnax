// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

// ExportBody implements imex.BodyExporter. The fields of a union are in its variant, so
// the body is the variant with its source.
func (u Secret) ExportBody() any {
	type source struct {
		Source Source `json:"source"`
	}
	switch v := u.Variant.(type) {
	case StoredSecret:
		return struct {
			source
			StoredSecret
		}{source: source{Source: u.Source()}, StoredSecret: v}
	case FileSecret:
		return struct {
			source
			FileSecret
		}{source: source{Source: u.Source()}, FileSecret: v}
	}
	return nil
}
