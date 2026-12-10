// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text

import "github.com/synnaxlabs/arc/text/versions"

// SeedReplica is the replica of the characters of a document seeded from raw text, and
// the replica that materializes a document. Each later author of characters, a client
// session or an edit of the Core, uses a replica of its own, above SeedReplica.
const SeedReplica = versions.SeedReplica

// Create builds a Document from raw source text, attributing every character to the
// seed replica. It initializes the replicated document for an arc created or imported
// with plain text.
func Create(raw string) Document { return versions.Create(raw) }
