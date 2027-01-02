// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/logix/controller/Select.css";

import { logix } from "@synnaxlabs/client";
import { Location } from "@synnaxlabs/pluto";

import { NETWORK, useConnectModal } from "@/feature/logix/controller/Connect";
import { formatLocation } from "@/feature/logix/controller/location";
import { use, useMultiple } from "@/feature/logix/controller/queries";
import { Device } from "@/platform/device";

export const SelectList = Device.createTypedList<
  logix.controller.RetrieveRequest,
  logix.controller.Controller,
  logix.controller.RetrieveSingleParams
>({
  source: (client) => client.logix.controllers,
  name: "Allen-Bradley controllers",
  resourceName: NETWORK.title,
  schema: logix.controller.controllerZ,
  block: "logix-controller-select",
  detail: (controller) => (
    <Location.Location value={formatLocation(controller)} format={NETWORK.location} />
  ),
});

/** Selects the controller of a task form, and offers one to a form with none. */
export const { Select, useNoneSelected } = Device.createSelect({
  source: {
    typeName: NETWORK.title,
    List: SelectList,
    resourceID: logix.controller.resourceID,
    // A controller holds its whole connection, so it is always configured.
    retrieve: async (client, key) => {
      const { rack } = await client.logix.controllers.retrieve({ key });
      return { rack, configured: true };
    },
  },
  integration: NETWORK,
  emptyContent: "No Allen-Bradley controllers connected",
  resource: logix.controller.TYPE_RESOURCE_ID,
  useConnectModal,
  useMultiple,
});

/** The controller with the key, which a task form can always render against. */
export const useConfigured = (query: { key: logix.controller.Key }) => ({
  ...use(query),
  configured: true,
});
