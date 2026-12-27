// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/framer/DeleteModal.css";

import { channel, DisconnectedError, query } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import type { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel, Synnax } from "@synnaxlabs/pluto";
import {
  DataType,
  deep,
  stringTimeRangeZ,
  type StringTimeStamp,
  TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";
import * as z from "zod";

import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";

const path = deep.path<z.infer<typeof formSchema>>();

const formSchema = z.object({
  channels: channel.keyZ.array().min(1, "Select at least one channel"),
  timeRange: stringTimeRangeZ.refine(({ start, end }) => BigInt(start) < BigInt(end), {
    error: "End time must be after start time",
    path: ["end"],
  }),
});

const ALL_TIME = TimeRange.MAX.string;

const nowString = (): StringTimeStamp => String(TimeStamp.now().valueOf());

const CHANNEL_SELECT_TRIGGER_PROPS: Select.MultipleTriggerProps<channel.Key> = {
  placeholder: "Select channels to delete",
};

const DeleteModal = ({
  close,
}: Modals.ContentProps<Record<never, never>, void>): ReactElement => {
  const [step, setStep] = useState<"form" | "confirm">("form");
  const methods = Form.use({
    schema: formSchema,
    values: { channels: [], timeRange: ALL_TIME },
  });
  return (
    <Form.Form<typeof formSchema> {...methods}>
      <Modal.Frame>
        <Modal.Header icon={<Icon.Channel />}>Data.Delete</Modal.Header>
        {step === "form" ? (
          <FormStep onNext={() => setStep("confirm")} />
        ) : (
          <ConfirmStep onBack={() => setStep("form")} onClose={close} />
        )}
      </Modal.Frame>
    </Form.Form>
  );
};

export const useDeleteDataModal = Modals.create(DeleteModal);

interface FormStepProps {
  onNext: () => void;
}

const FormStep = ({ onNext }: FormStepProps): ReactElement => {
  const { validate, set } = Form.useContext();
  const channelKeys = Form.useFieldValue(path.channels);
  const start = Form.useFieldValue(path.timeRange.start);
  const end = Form.useFieldValue(path.timeRange.end);
  const isFromBeginning = start === ALL_TIME.start;
  const isToEnd = end === ALL_TIME.end;
  const handleNext = () => {
    if (validate()) onNext();
  };
  const footer = (
    <Nav.Bar.End>
      <Button.Button
        variant="filled"
        disabled={channelKeys.length === 0}
        onClick={handleNext}
        command={Shortcut.SUBMIT_COMMAND}
        shortcut
      >
        Next
      </Button.Button>
    </Nav.Bar.End>
  );
  return (
    <>
      <Modal.Body gap="large" justify="start">
        <Text.Text level="h3" weight={450}>
          Delete data
        </Text.Text>
        <Flex.Box y full="x" gap="medium">
          <Form.Field path={path.channels}>{channelSelectRenderProp}</Form.Field>
          <Flex.Box x gap="medium" align="start">
            <Flex.Box
              y
              gap="small"
              className={CSS.BE("delete-modal", "time-range-side")}
            >
              <Flex.Box x align="center" gap="small">
                <Input.Checkbox
                  value={isFromBeginning}
                  onChange={(v) =>
                    set(path.timeRange.start, v ? ALL_TIME.start : nowString())
                  }
                />
                <Text.Text weight={450}>From beginning of time</Text.Text>
              </Flex.Box>
              {!isFromBeginning && (
                <Form.DateTimeField
                  path={path.timeRange.start}
                  padHelpText={false}
                  label="From"
                  inputProps={{
                    level: "h4",
                    variant: "text",
                    bound: "start",
                    anchors: { end },
                  }}
                />
              )}
            </Flex.Box>
            <Icon.Arrow.Right className={CSS.BE("delete-modal", "arrow")} color={9} />
            <Flex.Box
              y
              gap="small"
              className={CSS.BE("delete-modal", "time-range-side")}
            >
              <Flex.Box x align="center" gap="small">
                <Input.Checkbox
                  value={isToEnd}
                  onChange={(v) =>
                    set(path.timeRange.end, v ? ALL_TIME.end : nowString())
                  }
                />
                <Text.Text weight={450}>To end of time</Text.Text>
              </Flex.Box>
              {!isToEnd && (
                <Form.DateTimeField
                  path={path.timeRange.end}
                  padHelpText={false}
                  label="To"
                  inputProps={{
                    level: "h4",
                    variant: "text",
                    bound: "end",
                    anchors: { start },
                  }}
                />
              )}
            </Flex.Box>
          </Flex.Box>
        </Flex.Box>
      </Modal.Body>
      <Modal.Footer>{footer}</Modal.Footer>
    </>
  );
};

const SelectChannels = (p: Channel.SelectMultipleProps) => (
  <Channel.SelectMultiple triggerProps={CHANNEL_SELECT_TRIGGER_PROPS} full="x" {...p} />
);

const channelSelectRenderProp = Component.renderProp(SelectChannels);

const formatTimeRange = (start: StringTimeStamp, end: StringTimeStamp): string => {
  const startStr =
    start === ALL_TIME.start
      ? "beginning of time"
      : new TimeStamp(BigInt(start)).toString("dateTime", "local");
  const endStr =
    end === ALL_TIME.end
      ? "end of time"
      : new TimeStamp(BigInt(end)).toString("dateTime", "local");
  return `${startStr} to ${endStr}`;
};

interface ConfirmStepProps {
  onBack: () => void;
  onClose: () => void;
}

const newChannelStr = (channelKeys: channel.Key[]): string =>
  channelKeys.length === 1 ? "one channel" : `${channelKeys.length} channels`;

const ConfirmStep = ({ onBack, onClose }: ConfirmStepProps): ReactElement => {
  const channelKeys = Form.useFieldValue(path.channels);
  const start = Form.useFieldValue(path.timeRange.start);
  const end = Form.useFieldValue(path.timeRange.end);
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  const handleDelete = () => {
    const tr = new TimeRange(BigInt(start), BigInt(end));
    onClose();
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      await client.delete(channelKeys, tr);
      addStatus({
        variant: "success",
        message: `Deleted data from ${newChannelStr(channelKeys)}`,
      });
    }, "Failed to delete data");
  };

  const { data: channels } = Channel.useResultMultiple(query.keysRequest(channelKeys));
  const canKeepVideo =
    end !== ALL_TIME.end &&
    channels?.some(({ dataType }) => dataType.equals(DataType.VIDEO));
  const channelStr = newChannelStr(channelKeys);
  const footer = (
    <>
      <Nav.Bar.Start>
        <Button.Button variant="outlined" onClick={onBack}>
          Back
        </Button.Button>
      </Nav.Bar.Start>
      <Nav.Bar.End>
        <Button.Button
          variant="filled"
          status="error"
          onClick={handleDelete}
          command={Shortcut.SUBMIT_COMMAND}
          shortcut
        >
          <Icon.Delete />
          Delete
        </Button.Button>
      </Nav.Bar.End>
    </>
  );
  return (
    <>
      <Modal.Body gap="large">
        <Text.Text level="h3" weight={450}>
          Are you sure you want to delete this data?
        </Text.Text>
        <Flex.Box y gap="medium">
          <Text.Text weight={450}>
            This permanently deletes data from {channelStr} for the time range:{" "}
            {formatTimeRange(start, end)}.
          </Text.Text>
          {canKeepVideo && (
            <Text.Text weight={450}>
              Video channels keep the frames that the video after this time range needs
              to play.
            </Text.Text>
          )}
          <Text.Text weight={450} status="error">
            This action cannot be undone.
          </Text.Text>
        </Flex.Box>
      </Modal.Body>
      <Modal.Footer>{footer}</Modal.Footer>
    </>
  );
};
