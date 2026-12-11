// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type device, type rack, type task } from "@synnaxlabs/client";
import { caseconv, type record } from "@synnaxlabs/x";
import * as z from "zod";

import type { Tree } from "@/platform/tree";
import type { Session } from "@/session";

/** Props of an action beside the status of a scan task that warns or fails. */
export interface ScanActionProps {
  scanner: task.Task;
}

/** Configure-modal params; the key is required since it edits an existing device. */
export interface ConfigureParams {
  deviceKey: device.Key;
}

/** Props of the form that names a device the Driver found and sets it up. */
export interface ConfigureProps extends ConfigureParams {
  close: () => void;
  /** Returns to the view that opened the form. Adds a "Back" action. */
  onBack?: () => void;
  /** Creates a read task for the device. Adds a "Save and create read task" action. */
  onCreateReadTask?: (deviceKey: device.Key) => void;
  /**
   * Creates a write task for the device. Adds a "Save and create write task" action to
   * a device with outputs.
   */
  onCreateWriteTask?: (deviceKey: device.Key) => void;
}

/**
 * Like {@link ConfigureParams}, but the key is optional since connect can also create a
 * new connection.
 */
export interface ConnectParams extends Partial<ConfigureParams> {
  /** The rack a new device starts with in its "Connect from" field. */
  rack?: rack.Key;
}

/** Props of a connect form. The form closes with the key of the device it saved. */
export interface ConnectProps extends Session.Modals.ContentProps<
  ConnectParams,
  device.Key
> {
  /** Returns to the picker that opened the form. Absent when the form opens alone. */
  onBack?: () => void;
}

/** Props of an integration's rack context menu items. */
export interface RackMenuItemsProps {
  rackKey: rack.Key;
}

/** Props of an integration's device context menu items. */
export interface ContextMenuItemsProps extends Tree.ContextMenuProps {
  /** Opens the configure or connect form of a device. */
  onConfigure: (deviceKey: device.Key) => void;
}

const IDENTIFIER_MESSAGE = "Identifier must be between 2-12 characters";

export const nameZ = z.string().min(1, "Name is required");

export const identifierZ = z
  .string()
  .min(2, IDENTIFIER_MESSAGE)
  .max(12, IDENTIFIER_MESSAGE)
  .regex(
    /^[a-zA-Z][a-zA-Z0-9_]*$/,
    "Identifier must start with a letter and contain only letters, numbers, and underscores",
  );

/**
 * @returns the properties of a configured device in the form that the Core stores them
 * in: stored over zero, with identifier set.
 */
export const configuredProperties = (
  stored: record.Unknown,
  zero: record.Unknown,
  { properties: schema }: Pick<device.DeviceSchemas, "properties">,
  identifier: string,
): record.Unknown => ({
  ...caseconv.camelToSnake(zero, { schema }),
  ...stored,
  identifier,
});

/** @returns the prefix that the identifier of a device gives channel names, or null. */
export const channelPrefix = ({
  properties,
}: {
  properties?: { identifier?: unknown };
}): string | null => {
  const identifier = properties?.identifier;
  if (typeof identifier !== "string" || identifier === "") return null;
  return channel.escapeInvalidName(identifier);
};

export const commandStatePairZ = z.object({
  command: channel.keyZ,
  state: channel.keyZ,
});

export type CommandStatePair = z.infer<typeof commandStatePairZ>;
export const ZERO_COMMAND_STATE_PAIR: CommandStatePair = { command: 0, state: 0 };

/**
 * @returns the first idea that gives no taken channel name prefix. A taken idea takes
 * the lowest free number first, such as `iol_2`.
 */
export const firstFreeIdentifier = (
  ideas: string[],
  taken: ReadonlySet<string>,
): string | undefined => {
  for (const idea of ideas)
    for (let n = 1; ; n++) {
      const candidate = n === 1 ? idea : `${idea}_${n}`;
      if (!identifierZ.safeParse(candidate).success) break;
      if (!taken.has(channel.escapeInvalidName(candidate))) return candidate;
    }
  return undefined;
};
