// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep, id } from "@synnaxlabs/x";

import { Device } from "@/feature/labjack/device";
import {
  convertPortTypeToReadChannelType,
  convertPortTypeToWriteChannelType,
  convertReadChannelTypeToPortType,
} from "@/feature/labjack/task/convertChannelTypeToPortType";
import {
  createReadChannel,
  createWriteChannel,
  READ_CHANNEL_SCHEMAS,
  type ReadChannel,
  type WriteChannel,
} from "@/feature/labjack/task/types";
import { Task } from "@/platform/task";

/** Returns a check that the type of a channel fits the port. */
export const fitsPort =
  (port: Device.AIPort | Device.DIPort) =>
  ({ type }: ReadChannel): boolean =>
    convertReadChannelTypeToPortType(type) === port.type;

/**
 * Creates a channel on the port. It copies the template when the template's type fits
 * the port, which keeps a thermocouple a thermocouple on an AI port.
 */
export const createReadChannelOn = (
  port: Device.AIPort | Device.DIPort,
  template?: ReadChannel,
): ReadChannel => {
  const type =
    template != null && convertReadChannelTypeToPortType(template.type) === port.type
      ? template.type
      : convertPortTypeToReadChannelType(port.type);
  const zero = createReadChannel(type);
  const next: ReadChannel = {
    ...(template == null
      ? zero
      : Task.unbindRead(
          deep.overrideValidItems(zero, template, READ_CHANNEL_SCHEMAS[type]),
        )),
    key: id.create(),
    name: "",
    port: port.key,
  };
  // A differential copy reads against the pair of its own port.
  if ("negChan" in next && next.negChan != null)
    next.negChan = Device.negativeChannelOf(port.key) ?? undefined;
  return next;
};

/** Creates a channel on the port, of the type the port takes. */
export const createWriteChannelOn = (
  port: Device.AOPort | Device.DOPort,
): WriteChannel => ({
  ...createWriteChannel(convertPortTypeToWriteChannelType(port.type)),
  key: id.create(),
  port: port.key,
});
