// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { type CrudeTimeRange, TimeRange } from "@synnaxlabs/x";
import * as z from "zod";

import type { channel } from "@/channel";
import {
  type DeletePreview,
  deletePreviewZ,
  deleteRequestZ,
  previewDeleteRequestZ,
} from "@/framer/types.gen";
import type { project } from "@/project";

const resZ = z.object({});

/** The channels of a request, as the Core takes them. */
export interface Channels {
  keys: channel.Key[];
  names: channel.Name[];
  /** The project to read each of names in. */
  project?: project.Key;
}

/** Options for a delete of samples, and for the preview of one. */
export interface DeleteOptions extends channel.ProjectOptions {
  /**
   * Keeps the samples inside every range that exists when the delete starts, also a
   * range that the user cannot see. Defaults to false.
   */
  keepRanges?: boolean;
}

/** Deletes a time range of telemetry from a Core. Reach it through `client.delete`. */
export class Deleter {
  private readonly client: UnaryClient;

  constructor(client: UnaryClient) {
    this.client = client;
  }

  async delete(
    channels: Channels,
    timeRange: CrudeTimeRange,
    keepRanges: boolean,
  ): Promise<void> {
    // An older Core ignores a field that it does not know, and would delete the samples
    // in the ranges. It answers an unknown route with an error.
    await this.client.send(
      keepRanges ? "/frame/delete/outside-ranges" : "/frame/delete",
      { ...channels, bounds: new TimeRange(timeRange) },
      deleteRequestZ,
      resZ,
    );
  }

  async preview(
    channels: Channels,
    timeRange: CrudeTimeRange,
    keepRanges: boolean,
  ): Promise<DeletePreview> {
    return await this.client.send(
      "/frame/delete/preview",
      { ...channels, bounds: new TimeRange(timeRange), keepRanges },
      previewDeleteRequestZ,
      deletePreviewZ,
    );
  }
}
