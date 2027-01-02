// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/device/Select.css";

import type { resource } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Form } from "@synnaxlabs/lyra/form";
import { Haul } from "@synnaxlabs/lyra/haul";
import type { Icon } from "@synnaxlabs/lyra/icon";
import type { Input } from "@synnaxlabs/lyra/input";
import type { Select as LyraSelect } from "@synnaxlabs/lyra/select";
import { Access } from "@synnaxlabs/pluto";
import { deep, type record } from "@synnaxlabs/x";
import { type ComponentType, type ReactElement, useState } from "react";

import { CSS } from "@/platform/css";
import { SCOPE_RESOURCE_ID } from "@/platform/device/scope";
import {
  type RetrieveSelected,
  useHandleChange,
} from "@/platform/device/useHandleChange";
import { useSelectMenu } from "@/platform/device/useSelectMenu";

const root = deep.path<{ config: { device: string } }>();

export interface SelectConnect {
  /** What the action connects, such as "OPC UA server". */
  title: string;
  /** Opens the connect flow. Resolves with the device to select, or null. */
  open: () => Promise<string | null>;
  /** The type that the connect flow creates. Devices when absent. */
  resource?: resource.ID;
}

interface ConnectButtonProps extends SelectConnect {
  onChange: (key: string) => void;
}

const ConnectButton = ({ title, open, onChange }: ConnectButtonProps): ReactElement => {
  const { close } = Dialog.useContext();
  const handleClick = async () => {
    close();
    const key = await open();
    if (key != null) onChange(key);
  };
  return (
    <Button.CreateListItem size="small" onClick={() => void handleClick()}>
      Connect {title}
    </Button.CreateListItem>
  );
};

/** The props that a select gives the list of devices it selects from. */
export interface SelectListProps extends Pick<
  LyraSelect.SingleProps<string, record.Keyed<string> | undefined>,
  | "value"
  | "onChange"
  | "preview"
  | "visible"
  | "onVisibleChange"
  | "footer"
  | "grow"
  | "emptyContent"
  | "icon"
  | "triggerProps"
  | "menu"
  | "closeOnMenuItem"
> {
  /** What the select calls a device, such as "connection". */
  resourceName?: string;
}

/** Where a select lists and reads its devices. */
export interface SelectSource {
  /** What a device is called in a drag preview, such as "Modbus server". */
  typeName: string;
  /** Lists the devices to select from. */
  List: ComponentType<SelectListProps>;
  /**
   * Returns the ID of a device. Its type gives the select its menu and the devices it
   * takes as a drop.
   */
  resourceID: (key: string) => resource.ID;
  /** Reads the rack and configured state of the selected device. */
  retrieve: RetrieveSelected;
}

export interface SelectProps extends Pick<
  Input.ItemProps,
  "showLabel" | "showHelpText"
> {
  onConfigure: (deviceKey: string) => void;
  emptyContent?: string;
  label?: string;
  /** What the select calls a device, such as "connection". */
  resourceName?: string;
  path?: deep.Target<string | undefined>;
  icon: Icon.ReactElement;
  /** Adds an action below the list that connects a device and selects it. */
  connect?: SelectConnect;
  /** Runs after the task form handles a change of device. */
  onChange?: (key: string, ctx: Form.ContextValue) => void;
  /** Lists and reads the devices to select from. */
  source: SelectSource;
  /** How the trigger looks, such as "shadow" in a table cell. */
  variant?: Input.Variant;
}

export const Select = ({
  onConfigure,
  emptyContent = "No devices connected",
  label = "Device",
  resourceName,
  path = root.config.device,
  icon,
  connect,
  onChange,
  source,
  showLabel,
  showHelpText,
  variant,
}: SelectProps) => {
  const canConnect = Access.useCreateGranted(connect?.resource ?? SCOPE_RESOURCE_ID);
  const handleChange = useHandleChange(onConfigure, path, source.retrieve);
  const menu = useSelectMenu(source.resourceID);
  const [visible, setVisible] = useState(false);
  const facts = [source.typeName];
  const renderHaulPreview = (entry: unknown): ReactElement => (
    <Haul.Preview
      icon={icon}
      name={(entry as record.KeyedNamed<string>).name}
      facts={facts}
    />
  );
  Form.useFocusHandler(path, () => setVisible(true));
  return (
    <Form.Field
      className={CSS.B("device-select")}
      grow
      label={label}
      showLabel={showLabel}
      showHelpText={showHelpText}
      onChange={(key, ctx) => {
        // A cleared device has nothing to configure.
        if (key == null) return;
        handleChange(key, ctx);
        onChange?.(key, ctx);
      }}
      path={path}
    >
      {({ value, onChange, preview }) => {
        const footer = connect != null && canConnect && (
          <ConnectButton {...connect} onChange={onChange} />
        );
        const shared = {
          value,
          onChange,
          preview,
          visible,
          onVisibleChange: setVisible,
          footer,
          grow: true,
          emptyContent,
          resourceName,
          icon,
          triggerProps: {
            variant,
            menu,
            haulType: preview === true ? undefined : source.resourceID("").type,
            renderHaulPreview,
          },
          menu,
          closeOnMenuItem: true,
        };
        return <source.List {...shared} />;
      }}
    </Form.Field>
  );
};
