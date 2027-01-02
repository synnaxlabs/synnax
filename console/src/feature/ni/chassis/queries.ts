// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni } from "@synnaxlabs/client";

import { Device } from "@/platform/device";

/** The NI chassis, with their statuses. A delete also deletes the devices they hold. */
export const { useRetrieve, useRename, useDelete } = Device.createQueries<
  ni.chassis.Chassis,
  ni.chassis.RetrieveRequest,
  ni.chassis.Action
>({
  name: "NI chassis",
  pluralName: "NI chassis",
  table: (client) => client.ni.chassis,
  set: ni.chassis.set,
});
