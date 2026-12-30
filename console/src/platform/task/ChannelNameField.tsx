// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, impact } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Access, Channel } from "@synnaxlabs/pluto";
import { type deep, primitive } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { Impact } from "@/platform/impact";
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
  /** Labels the field. Defaults to "Channel". */
  label?: string;
  /**
   * Holds the name deploying the task gives the channel it creates. Without it, the
   * channel takes the default name, which the field shows read only.
   */
  namePath?: deep.Target<string | undefined>;
  /**
   * Holds the name in place of namePath, for a name that no one form path holds. An
   * empty name is the default name.
   */
  name?: string;
  /** Sets the name that name holds. */
  onNameChange?: (name: string) => void;
  /** The name deploying falls back to; shown as the placeholder. */
  defaultName?: string;
  /**
   * The name that deploying gives the channel it creates, from a plan of the task. When
   * it differs from a typed name, the field shows it as help text.
   */
  plannedName?: string;
  /** Deploying the task does not create the channel, because it is disabled. */
  skipped?: boolean;
}

/**
 * A labeled input that names a channel. Until deploying creates the channel, or while
 * the channel is missing, the name lives in the form at namePath, or is the default
 * name without one. After, an edit renames the channel itself.
 */
export const ChannelNameField = ({
  channel: key,
  label = "Channel",
  defaultName = "",
  skipped = false,
  ...rest
}: ChannelNameFieldProps): ReactElement =>
  key === 0 ? (
    <Unbound {...rest} label={label} defaultName={defaultName} skipped={skipped} />
  ) : (
    <Bound
      {...rest}
      label={label}
      channel={key}
      defaultName={defaultName}
      skipped={skipped}
    />
  );

interface StoredProps extends Omit<
  ChannelNameFieldProps,
  "channel" | "label" | "defaultName" | "skipped"
> {
  label: string;
  defaultName: string;
  skipped: boolean;
  startContent?: ReactNode;
  helpText?: string;
}

const Stored = ({
  label,
  namePath,
  name,
  onNameChange,
  defaultName,
  startContent,
  helpText,
}: StoredProps) =>
  onNameChange != null ? (
    <Named
      label={label}
      name={name ?? ""}
      onNameChange={onNameChange}
      defaultName={defaultName}
      startContent={startContent}
      helpText={helpText}
    />
  ) : namePath == null ? (
    <Input.Item label={label} padHelpText={false}>
      <Input.Text
        value={defaultName}
        onChange={NO_CHANGE}
        disabled
        startContent={startContent}
      />
    </Input.Item>
  ) : (
    <Form.TextField
      path={namePath}
      label={label}
      padHelpText={false}
      {...(helpText != null && { helpText })}
      inputProps={{
        placeholder: defaultName === "" ? "Channel name" : defaultName,
        startContent,
      }}
    />
  );

interface NamedProps {
  label: string;
  name: string;
  onNameChange: (name: string) => void;
  defaultName: string;
  startContent?: ReactNode;
  helpText?: string;
}

const Named = ({
  label,
  name,
  onNameChange,
  defaultName,
  startContent,
  helpText,
}: NamedProps) => (
  <Input.Item label={label} padHelpText={false} {...(helpText != null && { helpText })}>
    <Input.Text
      value={name}
      onChange={onNameChange}
      placeholder={defaultName === "" ? "Channel name" : defaultName}
      startContent={startContent}
      disabled={useIsPreview()}
    />
  </Input.Item>
);

const NO_CHANGE = () => {};

const NEW_ICON = (
  <Message variant="info" message={STATE_MESSAGES.new} description={NEW_DESCRIPTION}>
    <StateIcon state="new" />
  </Message>
);

const Unbound = (props: StoredProps) => {
  if (props.onNameChange != null) return <UnboundStored {...props} />;
  if (props.namePath == null)
    return <Stored {...props} startContent={props.skipped ? undefined : NEW_ICON} />;
  return <UnboundAtPath {...props} namePath={props.namePath} />;
};

const UnboundAtPath = (
  props: StoredProps & { namePath: deep.Target<string | undefined> },
) => (
  <UnboundStored
    {...props}
    name={Form.useFieldValue(props.namePath, { optional: true }) ?? undefined}
  />
);

const UnboundStored = (props: StoredProps) => {
  const { name } = props;
  const named = props.defaultName !== "" || primitive.isNonZero(name);
  if (props.skipped || !named) return <Stored {...props} />;
  const { plannedName } = props;
  const numbered =
    primitive.isNonZero(name) && plannedName != null && plannedName !== name;
  return (
    <Stored
      {...props}
      startContent={NEW_ICON}
      {...(numbered && { helpText: `Saves as ${plannedName}` })}
    />
  );
};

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
  const name = result.data ?? "";
  const handleChange = (next: string) => {
    if (next.length > 0 && next !== name)
      void plan({ change: impact.renameChannel(key, next), names: [name] });
  };
  return (
    <Input.Item label={rest.label} padHelpText={false}>
      <Input.Text
        value={name}
        onChange={handleChange}
        onlyChangeOnBlur
        disabled={isPreview || !canRename}
      />
    </Input.Item>
  );
};
