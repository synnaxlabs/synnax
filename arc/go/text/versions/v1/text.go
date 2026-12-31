// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the version 1 format of Arc source text, which is the current
// format. It stores the text as a replicated document and migrates version 0 text into
// it.
package v1

import "github.com/synnaxlabs/x/crdt"

// SeedReplica is the replica of the characters of a document seeded from raw text, and
// the replica that materializes a document. Each later author of characters, a client
// session or an edit of the Core, uses a replica of its own, above SeedReplica.
const SeedReplica uint32 = 1

// Materialize returns a copy of t with Raw set to the current string value of its
// replicated document. Raw is derived from Doc and not persisted, so callers that need
// the source text (compilation, client responses) materialize it on demand.
func (t Text) Materialize() Text {
	doc := crdt.New(SeedReplica)
	doc.Load(t.Doc.Inserts, t.Doc.Deletes)
	t.Raw = doc.String()
	return t
}

// Create builds a Document from raw source text, attributing every character to the
// seed replica. It initializes the replicated document for an arc created or imported
// with plain text.
func Create(raw string) Document {
	doc := crdt.New(SeedReplica)
	doc.Insert(0, raw)
	inserts, deletes := doc.Snapshot()
	return Document{Inserts: inserts, Deletes: deletes}
}
