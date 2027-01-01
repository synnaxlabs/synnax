// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/**
 * Starts the MIME type of each part of a document that a person can copy, such as the
 * cells of a table. Chrome drops a custom type without the "web " at its start, with no
 * error.
 */
export const MIME_PREFIX = "web application/synnax-";
