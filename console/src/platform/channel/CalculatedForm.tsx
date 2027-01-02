// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, group, project, type resource } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Form } from "@synnaxlabs/lyra/form";
import { Channel, Group, Project } from "@synnaxlabs/pluto";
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
 * @returns the project that holds the record, or the record if it is a project.
 * Undefined when no project does, and null while that is unknown.
 */
const useProject = (res?: resource.ID): project.Key | undefined | null => {
  const ch = Channel.useResult(
    res?.type === channel.TYPE_RESOURCE_ID.type ? { key: Number(res.key) } : null,
  );
  const folders = Group.useResultAncestors(
    res?.type === group.TYPE_RESOURCE_ID.type ? { keys: [res.key] } : null,
  );
  if (res?.type === project.TYPE_RESOURCE_ID.type) return res.key;
  if (ch.variant === "loading" || folders.variant === "loading") return null;
  const top = folders.data?.find(({ parent }) => parent?.type === "project");
  return ch.data?.project ?? top?.parent?.key;
};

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
  const document = useProject(resource);
  return (
    <Context value={{ resource, reads, setReads }}>
      <Project.DocumentProvider value={document}>
        <Form.Form<typeof Channel.calculatedFormSchema> {...form}>{children}</Form.Form>
      </Project.DocumentProvider>
    </Context>
  );
};
