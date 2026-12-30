// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/rtsp/task/Read.css";

import { channel, rtsp } from "@synnaxlabs/client";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { deep, primitive } from "@synnaxlabs/x";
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

const newChannelName = (camera: rtsp.camera.Camera): string =>
  `${channel.escapeInvalidName(camera.name)}_video`;

const Properties = (): ReactElement => (
  <>
    <Camera.Select />
    <Task.FolderField />
  </>
);

interface ContentProps {
  device: rtsp.camera.Camera;
}

const Content = ({ device: camera }: ContentProps): ReactElement => {
  const isNew = PForm.useFieldValue(path.config.channel) === 0;
  const name = Task.usePlannedChannelName(path.config.channel, newChannelName(camera));
  const savingDisabled = PForm.useFieldValue(path.config.dataSavingDisabled);
  const help = [
    isNew ? `Deploying the task creates ${name}.` : "",
    savingDisabled ? "" : "Saving 10 Mbit/s of video fills about 108 GB a day.",
  ].filter(primitive.isNonZero);
  return (
    <PForm.Sections className={CSS.B("rtsp-read")}>
      <PForm.Section title="Stream">
        <PForm.TextField
          path={path.config.path}
          label="Path"
          required
          helpText="The manual of the camera lists the path of each stream. Use an H.264 stream with a keyframe every 2 s or less."
        />
        <PForm.Field
          path={path.config.channel}
          label="Channel"
          padHelpText={false}
          helpText={help.length === 0 ? undefined : help.join(" ")}
        >
          {({ preview }) => (
            <Task.ChannelSelect path={path.config.channel} preview={preview} full="x" />
          )}
        </PForm.Field>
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

export const Read = Task.wrapForm({
  type: READ_TYPE,
  Properties,
  Form,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  useRedeployTooltip: Task.useDeviceRedeployTooltip,
});
