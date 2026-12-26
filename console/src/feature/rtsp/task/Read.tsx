// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/rtsp/task/Read.css";

import { channel, DataType, rtsp } from "@synnaxlabs/client";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { deep, errors, id } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Camera } from "@/feature/rtsp/camera";
import {
  deployReadConfigZ,
  READ_SCHEMAS,
  READ_TYPE,
  type ReadSchemas,
} from "@/feature/rtsp/task/types";
import { CSS } from "@/platform/css";
import { Device } from "@/platform/device";
import { Task } from "@/platform/task";

const path = deep.path<Task.Values<ReadSchemas>>();

/** @returns the channel that the camera binds the stream at the path to, if any. */
const boundChannel = (
  { reads }: rtsp.camera.Camera,
  streamPath: string,
): channel.Key | undefined => reads.find((r) => r.path === streamPath)?.channel;

const newChannelName = (camera: rtsp.camera.Camera): string =>
  `${channel.escapeInvalidName(camera.name)}_video`;

interface ContentProps {
  device: rtsp.camera.Camera;
}

const Content = ({ device: camera }: ContentProps): ReactElement => {
  const bound = boundChannel(camera, PForm.useFieldValue(path.config.path));
  const name = newChannelName(camera);
  // A deploy adds a read and takes a name, so the name is planned again after it.
  const [planned] = Task.useChannelPlans([{ name, reads: camera.reads }], (planner) => [
    planner.claim(name),
  ]);
  const savingDisabled = PForm.useFieldValue(path.config.dataSavingDisabled);
  return (
    <PForm.Sections className={CSS.B("rtsp-read")}>
      <PForm.Section title="Stream">
        <PForm.TextField
          path={path.config.path}
          label="Path"
          required
          helpText="The manual of the camera lists the path of each stream. Use an H.264 stream with a keyframe every 2 s or less."
        />
        <Input.Item
          label="Channel"
          padHelpText={false}
          helpText={
            savingDisabled
              ? undefined
              : "Saving 10 Mbit/s of video fills about 108 GB a day."
          }
        >
          <Task.ChannelName channel={bound ?? 0} defaultName={planned ?? name} />
        </Input.Item>
      </PForm.Section>
    </PForm.Sections>
  );
};

const Form = Device.wrapTaskForm({
  use: Camera.useConfigured,
  resourceID: rtsp.camera.resourceID,
  useConfigure: Camera.useConnectModal,
  useNoneSelected: Camera.useNoneSelected,
  Content,
});

const onConfigure: Task.OnConfigure<ReadSchemas["config"]> = async (client, config) => {
  if (config.device == null) throw new Error("Select a camera for the task");
  const camera = await client.rtsp.cameras.retrieve({ key: config.device });
  if (boundChannel(camera, config.path) != null) return [config, camera.rack];
  const name = await Task.planChannels(client, (planner) =>
    planner.claim(newChannelName(camera)),
  );
  const created = await client.channels.create({ name, dataType: DataType.VIDEO });
  try {
    await client.rtsp.cameras.dispatch(
      camera.key,
      rtsp.camera.insert({
        path: ["reads"],
        value: { key: id.create(), path: config.path, channel: created.key },
      }),
    );
  } catch (e) {
    // Left in place, the new channel would take its name from a retry. If the binding
    // landed before the error reached us, the Core refuses to delete the channel.
    await client.channels.delete(created.key).catch(console.error);
    throw errors.fromUnknown(e);
  }
  return [config, camera.rack];
};

export const Read = Task.wrapForm({
  type: READ_TYPE,
  Properties: Camera.Select,
  Form,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  onConfigure,
  useRedeployTooltip: Task.useDeviceRedeployTooltip,
});
