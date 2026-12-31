// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/sift/range/UploadModal.css";

import { channel, type ranger, type sift } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { type CrudeTimeRange, deep } from "@synnaxlabs/x";
import { useState } from "react";
import * as z from "zod";

import { Asset } from "@/feature/sift/asset";
import { Channels } from "@/feature/sift/channels";
import { Environment } from "@/feature/sift/environment";
import { type Rejection, useQueueUpload } from "@/feature/sift/range/useQueueUpload";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Task } from "@/platform/task";

// The environment select sets rack, which the upload does not read.
const formSchema = z.object({
  rack: z.number(),
  config: z.object({
    device: Task.deviceKeyZ,
    asset: z.string().min(1, "Asset is required"),
    channels: channel.keyZ.array().min(1, "Select at least one channel"),
  }),
});

const path = deep.path<z.infer<typeof formSchema>>();

export interface UploadModalParams {
  /** The name the modal and its statuses show. */
  name: string;
  /** The key of the range to upload, or a plain time range. */
  source: ranger.Key | CrudeTimeRange;
}

interface UploadButtonProps extends UploadModalParams {
  onUploaded: () => void;
  onRejection: (rejection: Rejection | null) => void;
}

const UploadButton = ({ name, source, onUploaded, onRejection }: UploadButtonProps) => {
  const { queue, pending } = useQueueUpload();
  const { get, validate } = Form.useContext();
  const handleClick = async (): Promise<void> => {
    if (!validate()) return;
    onRejection(null);
    const config = get(path.config).value;
    await queue({ ...config, name, source, onQueued: onUploaded, onRejection });
  };
  return (
    <Button.Button
      variant="filled"
      onClick={() => void handleClick()}
      status={pending ? "loading" : undefined}
      command={Shortcut.SUBMIT_COMMAND}
      shortcut
    >
      Upload
    </Button.Button>
  );
};

interface UploadFormProps extends Modals.ContentProps<UploadModalParams, void> {
  device: sift.environment.Key;
}

const UploadForm = ({ name, source, close, device }: UploadFormProps) => {
  const form = Form.use<typeof formSchema>({
    schema: formSchema,
    values: { rack: 0, config: { device, asset: "", channels: [] } },
  });
  const [rejection, setRejection] = useState<Rejection | null>(null);
  return (
    <Form.Form<typeof formSchema> {...form}>
      <Modal.Frame className={CSS.B("sift-upload")}>
        <Modal.Header icon={<Icon.Logo.Sift />}>
          {typeof source === "string" ? RANGE_HEADER : SPAN_HEADER}
        </Modal.Header>
        <Modals.Cards>
          <Channels.Field path={path.config.channels} />
          <Flex.Box y gap="huge" className={CSS.BE("sift-upload", "destination")}>
            <Flex.Box y gap="tiny">
              <Text.Text level="h3" weight={450}>
                Upload {name} to Sift
              </Text.Text>
              {typeof source !== "string" && (
                <Telem.Text.TimeRange>{source}</Telem.Text.TimeRange>
              )}
            </Flex.Box>
            <Flex.Box y gap="large">
              <Asset.Destination
                path={path.config.asset}
                environmentPath={path.config.device}
              />
            </Flex.Box>
          </Flex.Box>
        </Modals.Cards>
        <Modal.Footer>
          {rejection != null && (
            <Nav.Bar.Start>
              <Status.Summary
                variant="error"
                message={rejection.description ?? rejection.message}
              />
            </Nav.Bar.Start>
          )}
          <Nav.Bar.End x align="center">
            <UploadButton
              name={name}
              source={source}
              onUploaded={close}
              onRejection={setRejection}
            />
          </Nav.Bar.End>
        </Modal.Footer>
      </Modal.Frame>
    </Form.Form>
  );
};

// Two at most: the modal picks the environment only when it is the only one.
const ENVIRONMENTS_QUERY = { limit: 2 } as const;

const Upload = (props: Modals.ContentProps<UploadModalParams, void>) => {
  const { variant, data } = Environment.useRetrieveMultiple(ENVIRONMENTS_QUERY);
  if (variant === "loading") return null;
  const device = data?.length === 1 ? data[0].key : "";
  return <UploadForm {...props} device={device} />;
};

const RANGE_HEADER = ["Range", "Upload to Sift"];
const SPAN_HEADER = ["Time range", "Upload to Sift"];

export const useUploadModal = Modals.create<UploadModalParams>(Upload);
