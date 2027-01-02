// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/rtsp/camera/Select.css";

import { rtsp } from "@synnaxlabs/client";
import { Location } from "@synnaxlabs/pluto";

import { NETWORK, useConnectModal } from "@/feature/rtsp/camera/Connect";
import { formatLocation } from "@/feature/rtsp/camera/location";
import { use, useMultiple } from "@/feature/rtsp/camera/queries";
import { Device } from "@/platform/device";

const SelectList = Device.createTypedList<
  rtsp.camera.RetrieveRequest,
  rtsp.camera.Camera,
  rtsp.camera.RetrieveSingleParams
>({
  source: (client) => client.rtsp.cameras,
  name: "RTSP cameras",
  resourceName: NETWORK.title,
  schema: rtsp.camera.cameraZ,
  block: "rtsp-camera-select",
  detail: (camera) => (
    <Location.Location value={formatLocation(camera)} format={NETWORK.location} />
  ),
});

/** Selects the camera of a task form, and offers one to a form with none. */
export const { Select, useNoneSelected } = Device.createSelect({
  source: {
    typeName: NETWORK.title,
    List: SelectList,
    resourceID: rtsp.camera.resourceID,
    // A camera holds its whole connection, so it is always configured.
    retrieve: async (client, key) => {
      const { rack } = await client.rtsp.cameras.retrieve({ key });
      return { rack, configured: true };
    },
  },
  integration: NETWORK,
  emptyContent: "No RTSP cameras connected",
  resource: rtsp.camera.TYPE_RESOURCE_ID,
  useConnectModal,
  useMultiple,
});

/** The camera with the key, which a task form can always render against. */
export const useConfigured = (query: { key: rtsp.camera.Key }) => ({
  ...use(query),
  configured: true,
});
