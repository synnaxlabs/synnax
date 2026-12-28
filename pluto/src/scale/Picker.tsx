// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scale } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import type { ReactElement } from "react";

import { Access } from "@/access";
import { SelectSingle } from "@/scale/Select";

const NONE = "none";

export interface PickerProps {
  /** The scale that the picker names. */
  value?: scale.Key;
  onChange: (next?: scale.Key) => void;
  /** Creates a scale with the search text as its name, which can be empty. */
  onCreate: (name: string) => void;
  /** The unit of the input that the scale is for, or empty when nobody knows it. */
  inputUnit?: string;
  /** Shows the scale without letting the user change it. */
  preview?: boolean;
}

/** Picks a scale, or creates one named after the search text. */
export const Picker = ({
  value,
  onChange,
  onCreate,
  inputUnit,
  preview,
}: PickerProps): ReactElement => {
  const canCreate = Access.useCreateGranted(scale.TYPE_RESOURCE_ID);
  const footer = (
    <>
      <Menu.Divider />
      {canCreate && (
        // The fields of the new scale show under the picker, so the options close.
        <Select.CreateItem<scale.Key, scale.Scale>
          resourceName="scale"
          modal
          onCreate={onCreate}
        />
      )}
      <Select.Item<scale.Key> itemKey={NONE} textValue="No scale">
        <Icon.None />
        No scale
      </Select.Item>
    </>
  );
  return (
    <SelectSingle
      value={value}
      onChange={(next: scale.Key | undefined) =>
        onChange(next === NONE ? undefined : next)
      }
      allowNone
      footer={footer}
      inputUnit={inputUnit}
      triggerProps={{ placeholder: "No scale", "aria-label": "Library scale" }}
      preview={preview}
      grow
    />
  );
};
