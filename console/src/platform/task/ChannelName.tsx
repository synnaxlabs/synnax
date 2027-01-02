// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/task/ChannelName.css";

import { type channel, channel as clientChannel, impact } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Channel as PChannel } from "@synnaxlabs/pluto";
import { type deep, type optional, strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { Impact } from "@/platform/impact";
import { usePlannedChannelName } from "@/platform/task/channelSlots";
import {
  type Anchor,
  type Deploy,
  isMissing,
  Message,
  MISSING_DESCRIPTIONS,
  NEW_DESCRIPTION,
  SKIPPED_DESCRIPTION,
  STATE_MESSAGES,
  StateIcon,
} from "@/platform/task/ChannelState";
import { describeOtherWriters, useOtherWriters } from "@/platform/task/OtherWriters";
import { useIsPreview } from "@/platform/task/useIsPreview";

export interface ChannelNameProps extends optional.Optional<
  Omit<Text.MaybeEditableProps, "value" | "onChange">,
  "level"
> {
  channel: channel.Key;
  /** Holds the key of the channel. The Core names a new channel by its path. */
  path: deep.Target<channel.Key>;
  /**
   * Holds the name that the user gives the channel, with its folder, shown until the
   * channel resolves. Without a name in it, the name is the one that the Core plans.
   */
  namePath?: deep.Target<string | undefined>;
  /** Leads the name. A new or missing channel shows its state icon in its place. */
  icon?: ReactElement;
  /** Deploying the task does not create the channel, because it is disabled. */
  skipped?: boolean;
}

const NO_CHANNEL = "No channel";
const NEW_CHANNEL = "New channel";

interface NameProps extends Omit<
  ChannelNameProps,
  "channel" | "path" | "namePath" | "icon" | "skipped"
> {
  name: string;
  /**
   * Takes a rename. Without it, the name is read only. A promise that resolves false
   * shows the old name again.
   */
  onRename?: (name: string) => void | Promise<boolean>;
}

const Name = ({ name, onRename, className, ...rest }: NameProps) => {
  const isPreview = useIsPreview();
  return (
    <Text.MaybeEditable
      className={CSS.cls(className, CSS.BE("task", "channel-name"))}
      level="small"
      value={name}
      onChange={onRename}
      disabled={isPreview}
      allowDoubleClick={false}
      overflow="fade"
      {...rest}
    />
  );
};

interface UnresolvedProps extends Omit<NameProps, "name" | "onRename"> {
  path: deep.Target<channel.Key>;
  namePath?: deep.Target<string | undefined>;
  /** Shows, dim, while the channel has no name. */
  unnamed: string;
}

interface TypedProps extends Omit<NameProps, "name" | "onRename"> {
  namePath: deep.Target<string | undefined>;
  planned?: string;
  unnamed: string;
}

/**
 * The name that the form carries, or else the planned one, then the folder. A rename
 * keeps the folder, unless the new name has its own.
 */
const Typed = ({ namePath, planned, unnamed, ...rest }: TypedProps) => {
  // Use optional values here because for some reason, the namePath is not always
  // populated.
  const field = Form.useField(namePath, { optional: true });
  const { folder, name: typed } = Channel.splitPath(field?.value ?? "");
  const name =
    typed === "" && planned != null ? Channel.splitPath(planned).name : typed;
  const handleRename = (next: string): void =>
    field?.onChange(next.includes(Channel.SEPARATOR) ? next : folder + next);
  return (
    <>
      <Name
        {...rest}
        {...(name === "" && UNNAMED)}
        name={name === "" ? unnamed : name}
        onRename={field == null ? undefined : handleRename}
      />
      {folder !== "" && (
        <Text.Text
          level="small"
          color={9}
          overflow="fade"
          className={CSS.BE("task", "channel-folder")}
        >
          {folder.slice(0, -1)}
        </Text.Text>
      )}
    </>
  );
};

const UNNAMED = { color: 8 } as const;

/** The name of a channel whose record isn't in hand. */
const Unresolved = ({ path, namePath, unnamed, ...rest }: UnresolvedProps) => {
  const planned = usePlannedChannelName(path);
  if (namePath != null)
    return <Typed {...rest} namePath={namePath} planned={planned} unnamed={unnamed} />;
  return <Name {...rest} {...(planned == null && UNNAMED)} name={planned ?? unnamed} />;
};

// A plain function, not a component, so a wrapping tooltip's handlers reach the DOM.
const lead = (icon: ReactElement | undefined, name: Anchor): Anchor =>
  icon == null ? (
    name
  ) : (
    <Flex.Box x align="center" gap="small" className={CSS.BE("task", "channel-lead")}>
      {icon}
      {name}
    </Flex.Box>
  );

interface ResolvedProps extends Omit<ChannelNameProps, "skipped"> {
  deploy: Deploy;
}

const Resolved = ({
  channel,
  path,
  namePath,
  icon,
  deploy,
  ...rest
}: ResolvedProps) => {
  const canRename = Access.useUpdateGranted(clientChannel.TYPE_RESOURCE_ID);
  const plan = Impact.useDialog();
  const writers = useOtherWriters(channel);
  const result = PChannel.useResultName({ key: channel });
  if (result.variant === "success") {
    const names = [result.data];
    const handleRename = canRename
      ? async (name: string) =>
          (await plan({ change: impact.renameChannel(channel, name), names })) != null
      : undefined;
    const name = <Name {...rest} name={result.data} onRename={handleRename} />;
    if (writers.length === 0) return lead(icon, name);
    return (
      <Message
        variant="info"
        message={STATE_MESSAGES.shared}
        description={`${describeOtherWriters(writers)}.`}
      >
        {lead(<StateIcon state="shared" />, name)}
      </Message>
    );
  }
  const unresolved = { ...rest, path, namePath, unnamed: NO_CHANNEL };
  if (isMissing(result))
    return (
      <Message
        variant="warning"
        message={STATE_MESSAGES.missing}
        description={MISSING_DESCRIPTIONS[deploy]}
      >
        {lead(<StateIcon state="missing" />, <Unresolved {...unresolved} color={8} />)}
      </Message>
    );
  if (result.variant !== "error")
    return lead(icon, <Unresolved {...unresolved} status="loading" />);
  return (
    <Message
      variant="error"
      message="Failed to retrieve channel"
      description={result.status.details.error.message}
    >
      {lead(icon, <Unresolved {...unresolved} status="error" />)}
    </Message>
  );
};

interface UnboundProps extends Omit<UnresolvedProps, "unnamed"> {
  icon?: ReactElement;
  skipped: boolean;
}

/** The name of a channel that deploying creates, or skips. */
const Unbound = ({ icon, skipped, ...rest }: UnboundProps) => (
  <Pending icon={icon} skipped={skipped}>
    <Unresolved {...rest} unnamed={NEW_CHANNEL} />
  </Pending>
);

interface NamedProps extends UnboundProps {
  namePath: deep.Target<string | undefined>;
}

const Named = ({ icon, skipped, ...rest }: NamedProps) => {
  const field = Form.useFieldState(rest.namePath, { optional: true });
  Form.useStatusDisplay(rest.namePath);
  if (field?.status.variant !== "error")
    return <Unbound {...rest} icon={icon} skipped={skipped} />;
  return (
    <Message
      variant="error"
      message={strings.startSentence(field.status.message)}
      description="Rename the channel, then deploy the task."
    >
      {lead(icon, <Unresolved {...rest} unnamed={NEW_CHANNEL} status="error" />)}
    </Message>
  );
};

interface PendingProps {
  icon?: ReactElement;
  skipped: boolean;
  children: Anchor;
}

/** Marks the name of a channel that deploying creates, or skips. */
const Pending = ({ icon, skipped, children }: PendingProps) =>
  skipped ? (
    <Message variant="info" message="Skipped channel" description={SKIPPED_DESCRIPTION}>
      {lead(icon, children)}
    </Message>
  ) : (
    <Message variant="info" message={STATE_MESSAGES.new} description={NEW_DESCRIPTION}>
      {lead(<StateIcon state="new" />, children)}
    </Message>
  );

export const ChannelName = ({
  channel,
  namePath,
  skipped = false,
  ...rest
}: ChannelNameProps): ReactElement => {
  if (channel !== 0)
    return (
      <Resolved
        {...rest}
        namePath={namePath}
        channel={channel}
        deploy={skipped ? "skips" : "creates"}
      />
    );
  if (namePath == null) return <Unbound {...rest} skipped={skipped} />;
  return <Named {...rest} namePath={namePath} skipped={skipped} />;
};
