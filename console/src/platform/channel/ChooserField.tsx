// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { type Channel, Project } from "@synnaxlabs/pluto";
import type { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Chooser, useChoices } from "@/platform/channel/Chooser";
import { CSS } from "@/platform/css";

/** Props for {@link ChooserField}. */
export interface ChooserFieldProps {
  path: deep.Target<channel.Key[]>;
  /** The channels to choose from. In a document, only those that it can refer to. */
  query: Channel.ListQuery;
}

/** Binds a {@link Chooser} to a form field. It fills the box that holds it. */
export const ChooserField = ({ path, query }: ChooserFieldProps): ReactElement => {
  const where = Project.useDocumentWhere(query.where);
  const choices = useChoices({ ...query, ...(where != null && { where }) });
  return (
    <Form.Field<channel.Key[]>
      path={path}
      showLabel={false}
      padHelpText={false}
      className={CSS.BE("channel-chooser", "field")}
    >
      {(p) => <Chooser {...p} choices={choices} />}
    </Form.Field>
  );
};
