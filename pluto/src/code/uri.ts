// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource } from "@synnaxlabs/client";

/**
 * @returns the stored record that a document URI names in its first path segment, or
 * null when it names none. The editor writes this form, and so does a language server
 * that points at a record.
 */
export const parseResource = (uri: { path: string }): resource.ID | null => {
  const parsed = resource.stringIDZ.safeParse(uri.path.split("/")[1]);
  return parsed.success ? parsed.data : null;
};
