// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, group } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import type { Channel } from "@synnaxlabs/pluto";
import type { deep } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";

import { keysIn } from "@/platform/channel/choices";
import { type Choices, Chooser, useChoices } from "@/platform/channel/Chooser";
import { CSS } from "@/platform/css";

/** Props for {@link ChooserField}. */
export interface ChooserFieldProps {
  path: deep.Target<channel.Key[]>;
  /** The channels to choose from. */
  query: Channel.ListQuery;
  /** Fills the field with every channel in the folders, at any depth. */
  folders?: readonly group.Key[];
}

const LOADING: Choices = {};

/** Binds a {@link Chooser} to a form field. It fills the box that holds it. */
export const ChooserField = ({
  path,
  query,
  folders,
}: ChooserFieldProps): ReactElement => {
  const choices = useChoices(query);
  const { root } = choices;
  const { set } = Form.useContext();
  const [filled, setFilled] = useState(folders == null);
  useEffect(() => {
    if (filled || folders == null || root == null) return;
    set(path, keysIn(root, folders), { markTouched: false });
    setFilled(true);
  }, [filled, folders, root, set, path]);
  // The chooser opens at the channels that it mounts with, so it waits for the fill.
  const shown = filled || root == null ? choices : LOADING;
  return (
    <Form.Field<channel.Key[]>
      path={path}
      showLabel={false}
      padHelpText={false}
      className={CSS.BE("channel-chooser", "field")}
    >
      {(p) => <Chooser {...p} choices={shown} />}
    </Form.Field>
  );
};
