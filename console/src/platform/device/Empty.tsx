// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { device } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Access } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { FC, ReactElement } from "react";

import { SCOPE_RESOURCE_ID } from "@/platform/device/scope";
import type { SelectConnect, SelectSource } from "@/platform/device/Select";
import {
  type RetrieveSelected,
  useHandleChange,
} from "@/platform/device/useHandleChange";
import { Empty } from "@/platform/empty";
import { Task } from "@/platform/task";

const path = deep.path<{ config: { device: device.Key } }>();

/** What a task form offers while it has no device. */
export interface NoneSelectedParams {
  /** The message when the source has no device. */
  emptyContent: string;
  connect: SelectConnect;
  /** Reads the devices that the task can use. */
  source: NoneSelectedSource;
}

/** The devices of a task form with no device. */
export interface NoneSelectedSource extends Pick<SelectSource, "retrieve"> {
  /**
   * Renders its children with whether at least one device exists. It mounts only while
   * the task has no device.
   */
  Any: FC<AnyProps>;
}

export interface AnyProps {
  children: (any: boolean) => ReactElement;
}

export interface NoneSelectedProps extends NoneSelectedParams {
  onConfigure: (key: device.Key) => void;
}

interface BodyProps extends Omit<NoneSelectedProps, "source"> {
  any: boolean;
  retrieve: RetrieveSelected;
}

const Body = ({
  emptyContent,
  connect,
  onConfigure,
  any,
  retrieve,
}: BodyProps): ReactElement => {
  const ctx = Form.useContext();
  const isPreview = Task.useIsPreview(ctx);
  const canConnect = Access.useCreateGranted(connect.resource ?? SCOPE_RESOURCE_ID);
  const handleChange = useHandleChange(onConfigure, path.config.device, retrieve);
  if (any)
    return (
      <Empty.Action
        message="No device selected"
        action={isPreview ? "" : "Select device"}
        onClick={() => ctx.focus(path.config.device)}
      />
    );
  const handleConnect = async () => {
    const key = await connect.open();
    if (key == null) return;
    ctx.set(path.config.device, key);
    handleChange(key, ctx);
  };
  return (
    <Empty.Action
      message={emptyContent}
      action={canConnect && !isPreview ? `Connect ${connect.title}` : ""}
      onClick={() => void handleConnect()}
    />
  );
};

/**
 * The body of a task form that has no device. With no device, it offers to connect one
 * and selects it. Otherwise, it opens the device select at
 * `config.device`. A read-only form offers neither.
 */
export const NoneSelected = ({ source, ...rest }: NoneSelectedProps): ReactElement => (
  <source.Any>
    {(any) => <Body {...rest} any={any} retrieve={source.retrieve} />}
  </source.Any>
);

export interface UnconfiguredProps {
  device: Pick<device.Device, "key" | "name">;
  canConfigure: boolean;
  onConfigure: (key: device.Key) => void;
}

export const Unconfigured = ({
  device: { key, name },
  canConfigure,
  onConfigure,
}: UnconfiguredProps): ReactElement => (
  <Empty.Action
    message={`${name} is not configured`}
    action={canConfigure ? `Configure ${name}` : ""}
    onClick={() => onConfigure(key)}
  />
);
