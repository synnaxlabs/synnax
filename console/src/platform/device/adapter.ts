// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, task } from "@synnaxlabs/client";
import type { Flux } from "@synnaxlabs/pluto";

import type { Found } from "@/platform/device/integration";

/** The fields of a found device that the configure form and menu items read. */
export interface Configurable {
  key: string;
  name: string;
  /** The prefix of the device's channel names. Absent until the user sets it. */
  identifier?: string;
  /**
   * Where the device sits, such as an NI-DAQmx alias. Empty when it has no location.
   */
  location: string;
  /** Whether the user has named the device and set its identifier. */
  configured: boolean;
  /** @returns the identifiers that the form suggests for the device under a name. */
  suggestIdentifiers: (name: string) => string[];
}

/** A save of the name and identifier of a found device. */
export interface SaveParams {
  key: string;
  name: string;
  identifier: string;
}

/** A change of the identifier of a configured device. */
export interface ChangeIdentifierParams {
  key: string;
  identifier: string;
}

/** A replace of the hardware of a device. */
export interface ReplaceParams {
  /** The device that stays, with its name, tasks, and channels. */
  key: string;
  /** The device whose hardware the first one takes. The replace deletes it. */
  replacement: string;
  /** The port of each channel that does not fit the model of the replacement. */
  ports?: task.NewPort[];
}

export interface ReplaceResult extends ReplaceParams {
  /** Whether tasks have to start again to use the new hardware. */
  restart: boolean;
}

/** Binds the configure form and menu items to the table that stores a device. */
export interface Adapter {
  /** The make that analytics records when the user configures a device. */
  make: string;
  resourceID: (key: string) => resource.ID;
  /** Suspends until the device loads. */
  use: (key: string) => Configurable;
  /** Saves the name and identifier and marks the device configured. */
  useSave: Flux.UseUpdate<SaveParams>;
  /** Writes the identifier and keeps the other stored fields. */
  useChangeIdentifier: Flux.UseUpdate<ChangeIdentifierParams>;
  /** Lists the devices of the table, or returns undefined until they load. */
  useFound: () => Found[] | undefined;
  /** Gives a device the hardware of another one, then deletes the other one. */
  useReplace: Flux.UseUpdate<ReplaceParams, ReplaceResult>;
  /** What a replace does first, such as stop the tasks of a bus. */
  replaceNote?: string;
}
