// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  DisconnectedError,
  PathError,
  type project,
  type Synnax,
} from "@synnaxlabs/client";
import type { UploadBody } from "@synnaxlabs/freighter";
import { Arc } from "@synnaxlabs/pluto";
import { errors } from "@synnaxlabs/x";

import type { Import } from "@/platform/import";
import { Session } from "@/session";

/**
 * Imports a zipped project bundle through the Core. A refused name of an Arc in the
 * bundle throws an error with a text for a toast.
 */
export const importProject = async (
  client: Synnax | null,
  bundle: UploadBody,
  filename: string,
): Promise<project.Project> => {
  if (client == null) throw new DisconnectedError();
  try {
    return await client.projects.import(bundle, { filename, renameIfTaken: true });
  } catch (e) {
    if (PathError.matchExact(e)) throw Arc.toFailure(e);
    throw errors.fromUnknown(e);
  }
};

/**
 * Imports a zipped project bundle through the Core and selects the created project. The
 * Core owns the bundle format — the current manifest layout and legacy LAYOUT.json
 * directories alike — and imports atomically.
 */
export const importBundle: Import.BundleImporter = async (
  name,
  bundle,
  { client, store },
) => {
  const imported = await importProject(client, bundle, name);
  store.dispatch(Session.Project.select(imported.key));
};
