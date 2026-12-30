// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, scale } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import { Channel } from "@synnaxlabs/pluto";
import { type deep, primitive } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { ChannelNameField } from "@/platform/task/ChannelNameField";
import { useReadFailure } from "@/platform/task/channelReads";
import {
  numberedHelpText,
  useChannelSlot,
  useHeldChannels,
  usePlannedChannelName,
} from "@/platform/task/channelSlots";
import { useKey } from "@/platform/task/useKey";

/** The key of a channel that the next deploy creates. */
const NEW: channel.Key = 0;

/** Where a task keeps a channel and what follows it. */
export interface ChannelPaths {
  /** Holds the key of the channel, or 0 before deploying creates it. */
  path: deep.Target<channel.Key>;
  /**
   * Holds the name that deploying gives a new channel. Without it, the Core names a new
   * channel.
   */
  namePath?: deep.Target<string | undefined>;
  /** Where an input saves its raw readings, which belong to the channel. */
  rawPath?: deep.Target<scale.RawReadings | undefined>;
}

export interface ChannelSelectProps
  extends
    ChannelPaths,
    Pick<
      Channel.SelectSingleProps,
      "dialogProps" | "triggerProps" | "preview" | "full" | "initialVisible"
    > {
  /** Stores a pick, for a form that does not keep the bare key at path. */
  onPick?: (channel: channel.Key) => void;
  /** Offers a channel that another entry of the task holds, since they can share it. */
  shared?: boolean;
}

/**
 * Selects the channel of an input or an output of a task: one that deploying creates,
 * or one that exists, has a data type that fits, and has no other source.
 */
export const ChannelSelect = ({
  path,
  namePath,
  rawPath,
  onPick,
  shared = false,
  ...rest
}: ChannelSelectProps): ReactElement => {
  const { batch, get, set } = Form.useContext();
  const value = Form.useFieldValue(path, { optional: true }) ?? NEW;
  const taskKey = useKey();
  const slot = useChannelSlot(path);
  const held = useHeldChannels();
  const handleChange = (next: channel.Key | null): void => {
    if (next == null || next === value) return;
    if (onPick != null) {
      onPick(next);
      return;
    }
    // One edit, so an undo brings back the channel with its raw readings.
    batch(() => {
      set(path, next);
      if (
        namePath != null &&
        primitive.isNonZero(get(namePath, { optional: true })?.value)
      )
        set(namePath, "");
      if (rawPath != null && get(rawPath, { optional: true })?.value != null)
        set(rawPath, { channel: NEW });
    });
  };
  const isOpen = ({ key, uses = [] }: channel.Channel): boolean =>
    key === value ||
    ((shared || !held.has(key)) &&
      !uses.some(
        ({ id, direction }) =>
          direction === "write" && id.type === "task" && id.key !== taskKey,
      ));
  return (
    <Channel.SelectSingle
      {...rest}
      value={value}
      onChange={handleChange}
      allowNone={false}
      // The item of a new channel brings its own icon.
      {...(value === NEW && { icon: undefined })}
      query={
        slot == null
          ? null
          : {
              where: {
                dataType: { in: slot.accepts },
                virtual: false,
                calculated: false,
              },
              includeUses: true,
              order: { field: "name", descending: false },
            }
      }
      filter={isOpen}
      footer={
        <Select.Item<channel.Key>
          itemKey={NEW}
          textValue="Create channel"
          label={
            <>
              <Icon.Add />
              New channel
            </>
          }
        >
          <Icon.Add />
          Create channel
        </Select.Item>
      }
    />
  );
};

export interface ChannelFieldProps
  extends ChannelPaths, Pick<ChannelSelectProps, "shared"> {
  /** Deploying the task does not create the channel, because it is disabled. */
  skipped?: boolean;
}

/**
 * The channel of an input or an output, with the name of a new one below it. Without a
 * namePath, the name shows below every channel, and renames one that exists.
 */
export const ChannelField = ({
  skipped,
  namePath,
  ...rest
}: ChannelFieldProps): ReactElement => {
  const value = Form.useFieldValue(rest.path);
  const paths = { ...rest, namePath };
  // Without a namePath, the name field below shows the failure.
  const failure = useReadFailure(namePath == null ? 0 : value);
  return (
    <>
      <Form.Field
        path={paths.path}
        label="Channel"
        padHelpText={false}
        {...(failure != null && { status: "error", helpText: failure })}
      >
        {({ preview }) => <ChannelSelect {...paths} preview={preview} full="x" />}
      </Form.Field>
      {namePath == null ? (
        <ChannelNameField
          label="Name"
          channel={value}
          path={rest.path}
          skipped={skipped}
        />
      ) : (
        value === NEW && <NameField path={rest.path} namePath={namePath} />
      )}
    </>
  );
};

interface NameFieldProps extends Pick<ChannelFieldProps, "path"> {
  namePath: deep.Target<string | undefined>;
}

const NameField = ({ path, namePath }: NameFieldProps) => {
  const name = Form.useFieldValue(namePath, { optional: true }) ?? "";
  const planned = usePlannedChannelName(path);
  const helpText = numberedHelpText(name, planned);
  return (
    <Form.TextField
      path={namePath}
      label="Name"
      padHelpText={false}
      {...(helpText != null && { helpText })}
      inputProps={{
        // The task has a Name field too.
        "aria-label": "Channel name",
        placeholder: planned ?? "Channel name",
      }}
    />
  );
};
