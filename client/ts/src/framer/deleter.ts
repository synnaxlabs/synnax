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

import { channel } from "@/channel";
import {
  type DeletePreview,
  deletePreviewZ,
  type DeleteRequest,
  deleteRequestZ,
  previewDeleteRequestZ,
} from "@/framer/types.gen";

const resZ = z.object({});

/** @returns the keys and the names of params, as the Core takes them in a request. */
export const splitLookups = (
  params: channel.Params,
): { keys: channel.Key[]; names: channel.Name[] } => {
  const lookups = channel.lookups(params);
  return {
    keys: lookups.filter((l): l is channel.Key => typeof l === "number"),
    names: lookups.filter((l): l is channel.Name => typeof l === "string"),
  };
};

/** Options for a delete of samples, and for the preview of one. */
export interface DeleteOptions {
  /**
   * Keeps the samples inside every range that exists when the delete starts, also a
   * range that the user cannot see. Defaults to false.
   */
  keepRanges?: boolean;
}

const createRequest = (
  channels: channel.Params,
  timeRange: CrudeTimeRange,
): DeleteRequest => ({
  ...splitLookups(channels),
  bounds: new TimeRange(timeRange),
});

/** Deletes a time range of telemetry from a Core. Reach it through `client.delete`. */
export class Deleter {
  private readonly client: UnaryClient;

  constructor(client: UnaryClient) {
    this.client = client;
  }

  async delete(
    channels: channel.Params,
    timeRange: CrudeTimeRange,
    { keepRanges = false }: DeleteOptions = {},
  ): Promise<void> {
    // An older Core ignores a field that it does not know, and would delete the samples
    // in the ranges. It answers an unknown route with an error.
    await this.client.send(
      keepRanges ? "/frame/delete/outside-ranges" : "/frame/delete",
      createRequest(channels, timeRange),
      deleteRequestZ,
      resZ,
    );
  }

  async preview(
    channels: channel.Params,
    timeRange: CrudeTimeRange,
    { keepRanges = false }: DeleteOptions = {},
  ): Promise<DeletePreview> {
    return await this.client.send(
      "/frame/delete/preview",
      { ...createRequest(channels, timeRange), keepRanges },
      previewDeleteRequestZ,
      deletePreviewZ,
    );
  }
}
