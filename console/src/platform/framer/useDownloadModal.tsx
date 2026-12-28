// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/framer/DownloadModal.css";

import { channel, DisconnectedError } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { type Channel as PChannel, Synnax } from "@synnaxlabs/pluto";
import {
  type CrudeTimeRange,
  DataType,
  deep,
  type StringTimeRange,
  stringTimeRangeZ,
  TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";
import { useState } from "react";
import * as z from "zod";

import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Runtime } from "@/platform/runtime";

const path = deep.path<z.infer<typeof formSchema>>();

const formatZ = z.enum(["csv", "tdms"]);
type Format = z.infer<typeof formatZ>;

const FORMAT_NAMES: Record<Format, string> = { csv: "CSV", tdms: "TDMS" };

const BROWSER_WARNING =
  "Large downloads are faster when the Console runs in Google Chrome or Microsoft Edge.";
// Browsers offer the streaming save picker only in a secure context.
const HTTPS_WARNING =
  "Large downloads are faster when the Console is served over HTTPS and runs in Google Chrome or Microsoft Edge.";

export interface DownloadModalParams {
  /**
   * The time ranges to read, in any order. The modal can edit one range, and lists
   * several with no edit.
   */
  timeRanges: CrudeTimeRange[];
  channels: channel.Key[];
  name: string;
  icon?: Icon.ReactElement;
}

// Each channel with data that a file can hold: a stored channel or the output of a
// calculation, but no video.
const CHANNEL_QUERY: PChannel.ListQuery = {
  where: {
    not: { dataType: { eq: DataType.VIDEO } },
    or: [{ virtual: false }, { calculated: true }],
  },
};
// A range that has not started or still runs has no time set at that end, so the
// modal shows now there.
const shownRange = ({ start, end }: TimeRange): TimeRange => {
  const now = TimeStamp.now();
  const from = start.afterEq(TimeStamp.MAX) ? now : start;
  const to = end.afterEq(TimeStamp.MAX) ? TimeStamp.max(from, now) : end;
  return new TimeRange(from, to);
};

interface TimeRangeFieldsProps {
  index: number;
  preview: boolean;
  labelShown: boolean;
}

const TimeRangeFields = ({ index, preview, labelShown }: TimeRangeFieldsProps) => {
  const rangePath = path.timeRanges[index];
  const range = Form.useFieldValue(rangePath);
  return (
    <>
      <Form.DateTimeField
        path={rangePath.start}
        padHelpText={false}
        label="From"
        showLabel={labelShown}
        inputProps={{
          level: "h4",
          variant: "text",
          bound: "start",
          anchors: { end: range.end },
          preview,
        }}
      />
      <Icon.Arrow.Right className={CSS.BE("download", "arrow")} color={9} />
      <Form.DateTimeField
        padHelpText={false}
        path={rangePath.end}
        label="To"
        showLabel={labelShown}
        inputProps={{
          level: "h4",
          variant: "text",
          bound: "end",
          anchors: { start: range.start },
          preview,
        }}
      />
    </>
  );
};

const Download = ({
  timeRanges,
  channels,
  name,
  icon,
  close,
}: Modals.ContentProps<DownloadModalParams, void>) => {
  const choices = Channel.useChoices(CHANNEL_QUERY);
  // The list reads in the order of the rows in the file.
  const [{ given, shown }] = useState(() => {
    const sorted = timeRanges.map((tr) => new TimeRange(tr)).sort(TimeRange.sort);
    return { given: sorted, shown: sorted.map(shownRange) };
  });
  // An open end left as shown stays open.
  const toRead = (ranges: StringTimeRange[]): TimeRange[] =>
    ranges.map(
      ({ start, end }, i) =>
        new TimeRange(
          BigInt(start),
          end === shown[i].string.end ? given[i].end : BigInt(end),
        ),
    );
  const form = Form.use<typeof formSchema>({
    schema: formSchema,
    values: {
      channels,
      timeRanges: shown.map((tr) => tr.string),
      downsampleFactor: 1,
      format: "csv",
      name,
    },
  });
  const footer = (
    <Nav.Bar.End x align="center">
      <DownloadButton handleFinish={close} toRead={toRead} />
    </Nav.Bar.End>
  );
  return (
    <Form.Form<typeof formSchema> {...form}>
      <Modal.Frame className={CSS.B("download")}>
        <Modal.Header icon={icon}>Data.Download</Modal.Header>
        <Modal.Body gap="huge" className={CSS.BE("download", "body")}>
          <div className={CSS.BE("download", "channels")}>
            {choices != null && (
              <Form.Field path={path.channels} showLabel={false} padHelpText={false}>
                {({ value, onChange }) => (
                  <Channel.Chooser
                    value={value}
                    onChange={onChange}
                    choices={choices}
                  />
                )}
              </Form.Field>
            )}
          </div>
          <Flex.Box y gap="huge" className={CSS.BE("download", "fields")}>
            <Text.Text level="h3" weight={450}>
              Download data for {name}
            </Text.Text>
            <div className={CSS.BE("download", "spans")}>
              {shown.map((_, i) => (
                <TimeRangeFields
                  key={i}
                  index={i}
                  preview={shown.length > 1}
                  labelShown={i === 0}
                />
              ))}
            </div>
            <Flex.Box x gap="huge">
              <Form.Field path={path.format} label="Format" padHelpText={false}>
                {({ value, onChange }) => (
                  <Select.Buttons<Format> value={value} onChange={onChange}>
                    <Select.Item<Format> itemKey="csv">CSV</Select.Item>
                    <Select.Item<Format> itemKey="tdms">TDMS</Select.Item>
                  </Select.Buttons>
                )}
              </Form.Field>
              <DownsampleFactorField
                path={path.downsampleFactor}
                label="Downsample factor"
                padHelpText={false}
              />
            </Flex.Box>
            {!Runtime.canStreamDownload() && (
              <Text.Text status="warning" weight={450}>
                {window.isSecureContext ? BROWSER_WARNING : HTTPS_WARNING}
              </Text.Text>
            )}
          </Flex.Box>
        </Modal.Body>
        <Modal.Footer>{footer}</Modal.Footer>
      </Modal.Frame>
    </Form.Form>
  );
};

export const useDownloadModal = Modals.create<DownloadModalParams>(Download);

const DownsampleFactorField = Form.buildNumericField({
  inputProps: { className: CSS.BE("download", "downsample-factor") },
});

interface DownloadButtonProps {
  handleFinish: () => void;
  /** @returns the ranges to read for the ranges in the form. */
  toRead: (ranges: StringTimeRange[]) => TimeRange[];
}

const DownloadButton = ({ handleFinish, toRead }: DownloadButtonProps) => {
  const handleError = Status.useErrorHandler();
  const client = Synnax.use();
  const download = Runtime.useDownload();
  const { get } = Form.useContext();
  const handleClick = () => {
    const timeRanges = toRead(get(path.timeRanges).value);
    const channels = get(path.channels).value;
    const downsampleFactor = get(path.downsampleFactor).value;
    const format = get(path.format).value;
    const name = get(path.name).value;
    handleError(
      async () => {
        if (client == null) throw new DisconnectedError();
        const opts = {
          reduction: { variant: "stride" as const, factor: downsampleFactor },
        };
        const stream =
          format === "tdms"
            ? await client.readTDMS(timeRanges, channels, opts)
            : await client.readCSV(timeRanges, channels, opts);
        await download({
          stream,
          name,
          extension: format,
          onDownloadStart: handleFinish,
        });
      },
      { message: `Failed to download ${FORMAT_NAMES[format]} data`, name },
    );
  };
  const channelKeys = Form.useFieldValue(path.channels);
  const isDisabled = channelKeys.length === 0;
  return (
    <Button.Button
      variant="filled"
      disabled={isDisabled}
      onClick={handleClick}
      command={Shortcut.SUBMIT_COMMAND}
      shortcut
    >
      <Icon.DownloadData />
      Download
    </Button.Button>
  );
};

const formSchema = z.object({
  name: z.string(),
  channels: channel.keyZ.array(),
  timeRanges: stringTimeRangeZ
    .refine(({ start, end }) => BigInt(end) >= BigInt(start), {
      error: "End time must be after start time",
      path: ["end"],
    })
    .array(),
  downsampleFactor: z.int().min(1).default(1),
  format: formatZ,
});
