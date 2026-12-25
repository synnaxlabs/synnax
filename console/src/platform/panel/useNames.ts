// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel, query } from "@synnaxlabs/client";
import { Synnax } from "@synnaxlabs/pluto";

import { Session } from "@/session";

/** The name of a panel that has no better one. */
export const DEFAULT_NAME = "New panel";

export interface Names {
  /**
   * Returns the name of the panel other than key that has name in any case, or
   * undefined when name is free.
   */
  findTaken: (name: string, key?: panel.Key) => string | undefined;
  /**
   * Returns name, or name with the lowest number from 2 that makes it free, such as
   * "New panel 2".
   */
  createFree: (name: string) => string;
}

/**
 * Compares a name with the panels that the strip shows: the shared panels of the
 * selected project and the drafts of the signed-in user. Finds none while the strip
 * has not loaded.
 */
export const useNames = (): Names => {
  const client = Synnax.use();
  const getProject = Session.Project.useGetSelected();
  const findTaken = (name: string, key?: panel.Key): string | undefined => {
    const project = getProject();
    const user = client?.users.current.watch().getCached();
    if (client == null || project == null || !query.isLive(user)) return undefined;
    const lowered = name.toLowerCase();
    // The strip keeps this list live in every window.
    return client.panels
      .watch({ where: panel.visibleTo(project, user.key) })
      .getCached()
      ?.records.find((p) => p.key !== key && p.name.toLowerCase() === lowered)?.name;
  };
  const createFree = (name: string): string => {
    let free = name;
    for (let n = 2; findTaken(free) != null; n++) free = `${name} ${n}`;
    return free;
  };
  return { findTaken, createFree };
};
