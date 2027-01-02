// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/SelectPrimary.css";

import { channel, group, project, type resource } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel, Group } from "@synnaxlabs/pluto";
import { primitive } from "@synnaxlabs/x";
import { type ReactElement, useEffect } from "react";

import { useCalculatedFormContext } from "@/platform/channel/CalculatedForm";
import { CSS } from "@/platform/css";

const path = Channel.calculatedFormPath;

// Key 0 means no primary input: the samples of all inputs set the output times.
const AUTO_OPTION = (
  <Flex.Box className={CSS.BE("select-primary", "auto")} full="x">
    <Select.Item<channel.Key> itemKey={0} textValue="Auto" label="Auto">
      <Icon.Time />
      <Text.Text>Auto</Text.Text>
      <Select.ItemDescription>
        Follows the rates of the inputs. Best for most needs.
      </Select.ItemDescription>
    </Select.Item>
  </Flex.Box>
);

export const PRIMARY_HELP =
  "Gives a result at each sample of this channel. Auto is right for most calculations.";

const NO_READS = "The expression reads no channels";

// Marks the primary in the form for a save, which is no edit of the user.
const MARK_OPTIONS = { notifyOnChange: false, markTouched: false } as const;

interface UseProjectReturn {
  project?: project.Key;
  /** Whether the project is still unknown. */
  loading: boolean;
}

/** @returns the project that holds the record, or the record if it is a project. */
const useProject = (res?: resource.ID): UseProjectReturn => {
  const ch = Channel.useResult(
    res?.type === channel.TYPE_RESOURCE_ID.type ? { key: Number(res.key) } : null,
  );
  const folders = Group.useResultAncestors(
    res?.type === group.TYPE_RESOURCE_ID.type ? { keys: [res.key] } : null,
  );
  if (res?.type === project.TYPE_RESOURCE_ID.type)
    return { project: res.key, loading: false };
  const top = folders.data?.find(({ parent }) => parent?.type === "project");
  return {
    project: ch.data?.project ?? top?.parent?.key,
    loading: ch.variant === "loading" || folders.variant === "loading",
  };
};

/**
 * @returns the query of the channels that reads names in the project, or null for no
 * channels. The Core reads a bare name as the channel of that name at the top level, as
 * a path. With no project, reads names global channels, and no project can hold a
 * channel at the path of a global one.
 */
const readsQuery = (
  reads: string[],
  project?: project.Key,
): Channel.ListQuery | null =>
  reads.length === 0 ? null : { where: { path: { in: reads } }, project };

export interface SelectPrimaryProps
  extends
    Input.Control<channel.Key>,
    Pick<Channel.SelectSingleProps, "full" | "grow" | "triggerProps"> {}

/**
 * Selects the primary input of the calculation in a CalculatedForm: a channel that its
 * expression reads, or Auto for none. The form keeps a choice that the expression stops
 * reading, as the next edit can read it again. Until then the select shows Auto, and a
 * save drops the choice unless the saved expression reads it.
 */
export const SelectPrimary = ({
  value,
  onChange,
  ...rest
}: SelectPrimaryProps): ReactElement => {
  const { resource, reads } = useCalculatedFormContext("Channel.SelectPrimary");
  const { project, loading } = useProject(resource);
  const storedReads = Form.useFieldValue(path.reads);
  const { touched } = Form.useFieldState(path.expression);
  const selected = Channel.useResult(
    primitive.isZero(value) ? null : { key: value, includePath: true },
  ).data;

  let query: Channel.ListQuery | null = null;
  if (reads != null) query = loading ? null : readsQuery(reads, project);
  else if (storedReads.length > 0) query = { where: { key: { in: storedReads } } };

  // Two projects can hold a channel at one path, and a new channel can change projects.
  const elsewhere =
    !loading && selected?.project != null && selected.project !== project;
  const unread =
    touched &&
    reads != null &&
    selected?.path != null &&
    (elsewhere || !reads.includes(selected.path));
  const { set } = Form.useContext();
  // A reset of the form clears the mark.
  const marked = Form.useFieldValue(path.primaryUnread);
  useEffect(() => {
    if (marked !== unread) set(path.primaryUnread, unread, MARK_OPTIONS);
  }, [marked, unread, set]);

  return (
    <Channel.SelectSingle
      value={unread ? 0 : value}
      query={query}
      emptyContent={loading ? "" : NO_READS}
      onChange={(v: channel.Key | null) => onChange(v ?? 0)}
      allowNone
      icon={<Icon.Time />}
      footer={AUTO_OPTION}
      {...rest}
    />
  );
};
