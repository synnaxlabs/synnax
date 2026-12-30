// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, project } from "@synnaxlabs/client";
import { unique } from "@synnaxlabs/x";

/** The project of a view that shows a set of channels. */
export interface InOneProject {
  /** The project that holds the channels, or undefined when they are all global. */
  project?: project.Key;
  /** Why no one view can show the channels, or undefined when one can. */
  refusal?: string;
}

/**
 * Returns the project that a view of the channels goes in. The Core refuses a view that
 * shows channels of a project other than its own.
 */
export const inOneProject = (
  channels: Pick<channel.Payload, "project">[],
): InOneProject => {
  const projects = unique.unique(channels.flatMap(({ project }) => project ?? []));
  if (projects.length > 1)
    return { refusal: "Select channels of one project to show them" };
  return { project: projects[0] };
};
