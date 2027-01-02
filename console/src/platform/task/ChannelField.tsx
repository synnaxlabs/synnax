// Copyright 2027 Synnax Labs, Inc.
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
import { type DataType, type deep, primitive } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { ChannelNameField } from "@/platform/task/ChannelNameField";
import { useChannelSlot, useHeldChannels } from "@/platform/task/channelSlots";
import { NewChannelNameFormField } from "@/platform/task/NewChannelNameField";
import {
  describeOtherWriters,
  hasOtherWriter,
  OtherWriters,
  useOtherWriters,
} from "@/platform/task/OtherWriters";
import { useKey } from "@/platform/task/useKey";

/** The key of a channel that the next deploy creates. */
const NEW: channel.Key = 0;

export interface NewOrExistingChannelSelectProps extends Pick<
  Channel.SelectSingleProps,
  | "dialogProps"
  | "triggerProps"
  | "preview"
  | "full"
  | "initialVisible"
  | "filter"
  | "renderItemEnd"
> {
  /** The key of the channel, or 0 for a new one. */
  value: channel.Key;
  onChange: (channel: channel.Key) => void;
  /** The data types of the channels to list. Lists none while it is absent. */
  accepts?: DataType[];
}

/** Selects a channel that exists, or a new one from the item pinned at the bottom. */
export const NewOrExistingChannelSelect = ({
  value,
  onChange,
  accepts,
  ...rest
}: NewOrExistingChannelSelectProps): ReactElement => (
  <Channel.SelectSingle
    {...rest}
    value={value}
    onChange={(next: channel.Key | null) => {
      if (next != null && next !== value) onChange(next);
    }}
    allowNone={false}
    // The item of a new channel brings its own icon.
    {...(value === NEW && { icon: undefined })}
    query={
      accepts == null
        ? null
        : {
            where: { dataType: { in: accepts }, virtual: false, calculated: false },
            includeUses: true,
            order: { field: "name", descending: false },
          }
    }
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

/** Where a task keeps a channel and what follows it. */
export interface ChannelPaths {
  /** Holds the key of the channel, or 0 before deploying creates it. */
  path: deep.Target<channel.Key>;
  /**
   * Holds the name that deploying gives a new channel, with the folder it goes in.
   * Without it, the Core names a new channel.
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

const renderOtherWriters = (ch: channel.Channel): ReactElement => (
  <OtherWriters channel={ch} />
);

/**
 * Selects the channel of an input or an output of a task: one that deploying creates,
 * or one that exists and has a data type that fits. It names each other task that
 * writes a channel, because a deploy can take the channel from that task.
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
  const handleChange = (next: channel.Key): void => {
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
      // The values of another task are no commands for an output.
      (slot?.command !== true || !hasOtherWriter(uses, taskKey)));
  return (
    <NewOrExistingChannelSelect
      {...rest}
      value={value}
      onChange={handleChange}
      accepts={slot?.accepts}
      filter={isOpen}
      renderItemEnd={renderOtherWriters}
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
  const writers = useOtherWriters(value);
  const paths = { ...rest, namePath };
  return (
    <>
      <Form.Field
        path={paths.path}
        label="Channel"
        padHelpText={false}
        helpText={writers.length === 0 ? undefined : describeOtherWriters(writers)}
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
        value === NEW && (
          <NewChannelNameFormField path={rest.path} namePath={namePath} />
        )
      )}
    </>
  );
};
