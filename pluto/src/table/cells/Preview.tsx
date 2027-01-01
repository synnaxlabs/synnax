// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/cells/Preview.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import type { Variant } from "@/table/cells/registry";
import { Command } from "@/vis/command";

const send = (): boolean => false;
const noop = (): void => {};
const OPTIONS = [{ key: "auto", name: "Auto", value: 1 }];
const FIELD = CSS.BE("table", "field");

const CONTENT: Record<Variant, ReactElement> = {
  text: <Text.Text level="h5">Text</Text.Text>,
  readout: (
    <>
      <Text.Text level="h5">24.8</Text.Text>
      <Text.Text level="h5" color={9}>
        °C
      </Text.Text>
    </>
  ),
  button: (
    <Button.Button variant="filled" size="small" full="x" justify="center">
      <Text.Text level="small" color="inherit">
        Button
      </Text.Text>
    </Button.Button>
  ),
  switch: <Input.Switch value onChange={noop} />,
  setpoint: (
    <Command.NumberField
      draft={Command.previewDraft(25)}
      units="°C"
      onSend={send}
      size="small"
      level="h5"
      className={FIELD}
    />
  ),
  select: (
    <Command.SelectField
      draft={Command.previewDraft("auto")}
      options={OPTIONS}
      onSend={send}
      size="small"
      level="h5"
      className={FIELD}
    />
  ),
};

export interface PreviewProps {
  variant: Variant;
}

/** Preview draws what a cell of a variant looks like, with sample content. */
export const Preview = ({ variant }: PreviewProps): ReactElement => (
  <div className={CSS.B("table-cell-preview")} inert>
    {CONTENT[variant]}
  </div>
);
