// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { enumeration } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import type { ReactElement } from "react";

import { Access } from "@/access";
import { type CreatePromptParams, useCreatePrompt } from "@/enumeration/prompt";
import { SelectSingle } from "@/enumeration/Select";

const NONE = "none";

export interface PickerProps {
  /** The enumeration that the picker names. */
  value?: enumeration.Key;
  onChange: (next?: enumeration.Key) => void;
  /** Returns the name and entries that a new enumeration starts with. */
  draft: () => CreatePromptParams;
  /**
   * The enumeration that applies while the picker names none, such as the one that a
   * symbol names. The picker then shows it, and offers no "No enumeration".
   */
  inherited?: enumeration.Key;
  /** Shows the enumeration without letting the user change it. */
  preview?: boolean;
}

/**
 * Picks an enumeration, or creates one in a modal that starts from the draft, with the
 * search text as its name. A right click on an option edits that enumeration, which
 * changes every use of it. Throws outside a CreatePromptProvider.
 */
export const Picker = ({
  value,
  onChange,
  draft,
  inherited,
  preview,
}: PickerProps): ReactElement => {
  const canCreate = Access.useCreateGranted(enumeration.TYPE_RESOURCE_ID);
  const prompt = useCreatePrompt();
  const handleCreate = (term: string): void => {
    const start = draft();
    void prompt({ ...start, name: term === "" ? start.name : term }).then((created) => {
      if (created != null) onChange(created);
    });
  };
  const footer = (
    <>
      <Menu.Divider />
      {canCreate && (
        <Select.CreateItem<enumeration.Key, enumeration.Enumeration>
          resourceName="enumeration"
          modal
          onCreate={handleCreate}
        />
      )}
      {inherited == null && (
        <Select.Item<enumeration.Key> itemKey={NONE} textValue="No enumeration">
          <Icon.None />
          No enumeration
        </Select.Item>
      )}
    </>
  );
  return (
    <SelectSingle
      value={value ?? inherited}
      onChange={(next: enumeration.Key | undefined) =>
        onChange(next === NONE ? undefined : next)
      }
      allowNone={inherited == null}
      footer={footer}
      preview={preview}
    />
  );
};
