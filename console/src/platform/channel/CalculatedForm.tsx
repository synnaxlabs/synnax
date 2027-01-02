// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Form } from "@synnaxlabs/lyra/form";
import { Channel, Project } from "@synnaxlabs/pluto";
import { type PropsWithChildren, type ReactElement, useState } from "react";

interface ContextValue {
  resource?: resource.ID;
  /**
   * The paths of the channels that the expression reads as typed, or null before the
   * first answer of the language server.
   */
  reads: string[] | null;
  setReads: (reads: string[]) => void;
}

const [Context, useCalculatedFormContext] = context.create<ContextValue>({
  displayName: "Channel.CalculatedFormContext",
  providerName: "Channel.CalculatedForm",
});

export { useCalculatedFormContext };

export interface CalculatedFormProps extends PropsWithChildren<
  Form.ContextValue<typeof Channel.calculatedFormSchema>
> {
  /**
   * The record that gives the expression its project: the channel of a stored
   * calculation, or the folder or project that a new channel goes into.
   */
  resource?: resource.ID;
}

/**
 * Publishes the form of Channel.useCalculatedForm to the fields of a calculation. The
 * primary input offers the channels that the expression editor in the same form reads.
 */
export const CalculatedForm = ({
  resource,
  children,
  ...form
}: CalculatedFormProps): ReactElement => {
  const [reads, setReads] = useState<string[] | null>(null);
  const project =
    Form.useFieldValue(Channel.calculatedFormPath.project, {
      optional: true,
      ctx: form,
    }) ?? undefined;
  return (
    <Context value={{ resource, reads, setReads }}>
      <Project.DocumentProvider value={project}>
        <Form.Form<typeof Channel.calculatedFormSchema> {...form}>{children}</Form.Form>
      </Project.DocumentProvider>
    </Context>
  );
};
