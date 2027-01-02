// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/labjack/device/SelectTyped.css";

import { labjack } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { Project } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { useMultiple } from "@/feature/labjack/device/queries";
import { Device } from "@/platform/device";

const SelectList = Device.createTypedList<
  labjack.device.RetrieveRequest,
  labjack.device.Device,
  labjack.device.RetrieveSingleParams
>({
  source: (client) => client.labjack.devices,
  name: "LabJack devices",
  resourceName: "LabJack device",
  schema: labjack.device.deviceZ,
  block: "labjack-device-select",
  detail: ({ model, connection }) => (
    <Text.Text el="span" level="small" color={9} overflow="fade">
      {`${model.toUpperCase()} · ${connection}`}
    </Text.Text>
  ),
});

/** Lists and reads LabJack devices from the typed device table. */
export const TYPED_SOURCE: Device.SelectSource = {
  List: SelectList,
  resourceID: labjack.device.resourceID,
  retrieve: async (client, key) => {
    const { rack, identifier } = await client.labjack.devices.retrieve({ key });
    return { rack, configured: identifier !== "" };
  },
};

const TypedAny = ({ children }: Device.AnyProps): ReactElement => {
  const isUsable = Project.useDocumentFilter();
  return children(useMultiple({}).some(isUsable));
};

/** Reads the typed LabJack devices for a task form with no device. */
export const TYPED_NONE_SELECTED_SOURCE: Device.NoneSelectedSource = {
  retrieve: TYPED_SOURCE.retrieve,
  Any: TypedAny,
};
