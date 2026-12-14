// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { Menu } from "@/menu";
import { Select } from "@/select";

export interface LabelsProps {
  /** The keys of the options, which the options show as their text. */
  data: string[];
  value?: string[];
  onChange?: (keys: string[], extra: { clicked: string | null }) => void;
  onSearch?: (term: string) => void;
  /** Whether the menu search lists the options of the submenu. */
  filtered?: boolean;
  footer?: ReactElement;
  /** Shows before the text of each option. */
  icon?: ReactElement;
}

/** Labels is a submenu that selects many labels from a searchable list. */
export const Labels = ({
  data,
  value = [],
  onChange = () => {},
  onSearch = () => {},
  filtered,
  footer,
  icon,
}: LabelsProps): ReactElement => (
  <Menu.Sub itemKey="labels" textValue="Labels">
    <Menu.SubTrigger>Labels</Menu.SubTrigger>
    <Select.Frame<string, undefined>
      multiple
      data={data}
      value={value}
      onChange={onChange}
    >
      <Select.Dialog surface="menu" filtered={filtered} aria-label="Labels">
        <Select.Body<string> resourceName="label" onSearch={onSearch} footer={footer}>
          {({ key, ...p }) => (
            <Select.Item<string> key={key} {...p}>
              {icon}
              {key}
            </Select.Item>
          )}
        </Select.Body>
      </Select.Dialog>
    </Select.Frame>
  </Menu.Sub>
);
