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
func (s Secret) ExportBody() any {
	type source struct {
		Source Source `json:"source"`
	}
	switch v := s.Variant.(type) {
	case StoredSecret:
		return struct {
			source
			StoredSecret
		}{Source: s.Source(), StoredSecret: v}
	case FileSecret:
		return struct {
			source
			FileSecret
		}{Source: s.Source(), FileSecret: v}
	}
	return nil
}
