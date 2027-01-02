// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, impact } from "@synnaxlabs/client";
import { Input } from "@synnaxlabs/lyra/input";
import { Access, Channel } from "@synnaxlabs/pluto";
import type { deep } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { Impact } from "@/platform/impact";
import { readFailure } from "@/platform/task/channelReads";
import { usePlannedChannelName } from "@/platform/task/channelSlots";
import {
  isMissing,
  Message,
  MISSING_DESCRIPTIONS,
  NEW_DESCRIPTION,
  STATE_MESSAGES,
  StateIcon,
} from "@/platform/task/ChannelState";
import { useIsPreview } from "@/platform/task/useIsPreview";

export interface ChannelNameFieldProps {
  /** The channel the name belongs to, or 0 before deploying creates it. */
  channel: channel.Key;
  /** Holds the key of the channel. The Core names a new channel by its path. */
  path: deep.Target<channel.Key>;
  /** Labels the field. Defaults to "Channel". */
  label?: string;
  /** Deploying the task does not create the channel, because it is disabled. */
  skipped?: boolean;
}

interface StoredProps extends Omit<ChannelNameFieldProps, "channel" | "label"> {
  label: string;
  startContent?: ReactNode;
}

/** The name that the Core plans for a channel that is new or missing. */
const Stored = ({ label, path, startContent }: StoredProps) => {
  const planned = usePlannedChannelName(path);
  return (
    <Input.Item label={label} padHelpText={false}>
      <Input.Text
        value={planned ?? ""}
        onChange={NO_CHANGE}
        placeholder={planned ?? "Channel name"}
        startContent={startContent}
        disabled
      />
    </Input.Item>
  );
};

const NO_CHANGE = () => {};

const NEW_ICON = (
  <Message variant="info" message={STATE_MESSAGES.new} description={NEW_DESCRIPTION}>
    <StateIcon state="new" />
  </Message>
);

interface BoundProps extends StoredProps {
  channel: channel.Key;
}

const Bound = ({ channel: key, ...rest }: BoundProps) => {
  const result = Channel.useResultName({ key });
  const plan = Impact.useDialog();
  const canRename = Access.useUpdateGranted(channel.TYPE_RESOURCE_ID);
  const isPreview = useIsPreview();
  if (isMissing(result))
    return (
      <Stored
        {...rest}
        startContent={
          <Message
            variant="warning"
            message={STATE_MESSAGES.missing}
            description={MISSING_DESCRIPTIONS[rest.skipped ? "skips" : "creates"]}
          >
            <StateIcon state="missing" />
          </Message>
        }
      />
    );
  const failure = readFailure(result);
  const name = result.data ?? "";
  const handleChange = (next: string) => {
    if (next.length > 0 && next !== name)
      void plan({ change: impact.renameChannel(key, next), names: [name] });
  };
  return (
    <Input.Item
      label={rest.label}
      padHelpText={false}
      {...(failure != null && { status: "error", helpText: failure })}
    >
      <Input.Text
        value={name}
        onChange={handleChange}
        onlyChangeOnBlur
        disabled={isPreview || !canRename}
      />
    </Input.Item>
  );
};

/**
 * A labeled input that names a channel. Until deploying creates the channel, or while
 * the channel is missing, it shows the name that the Core plans. After, an edit renames
 * the channel itself.
 */
export const ChannelNameField = ({
  channel: key,
  label = "Channel",
  ...rest
}: ChannelNameFieldProps): ReactElement =>
  key === 0 ? (
    <Stored
      {...rest}
      label={label}
      startContent={rest.skipped ? undefined : NEW_ICON}
    />
  ) : (
    <Bound {...rest} label={label} channel={key} />
  );
