// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, scale } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Resource, Scale } from "@synnaxlabs/pluto";
import { compare } from "@synnaxlabs/x";
import { type ReactElement, Suspense } from "react";

import { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";

const NO_USERS: resource.ID[] = [];

const User = ({ resource: r }: { resource: resource.Resource }): ReactElement => {
  const Item = Tree.useItems()[r.id.type] ?? Tree.DefaultItem;
  return (
    <Text.Text overflow="fade">
      {Item.icon(r)}
      {r.name}
    </Text.Text>
  );
};

const Users = ({ ids }: { ids: resource.ID[] }): ReactElement => (
  <Flex.Box y gap="small" aria-label="Users">
    {Resource.useMultiple({ ids })
      .toSorted(compare.by((r) => r.name, compare.natural))
      .map((r) => (
        <User key={`${r.id.type}:${r.id.key}`} resource={r} />
      ))}
  </Flex.Box>
);

interface DeleteParams {
  scale: Pick<scale.Scale, "key" | "name">;
}

const Delete = ({
  scale: s,
  close,
}: Modals.ContentProps<DeleteParams, void>): ReactElement => {
  const { data, variant: loaded } = Scale.useResult({ key: s.key, includeUses: true });
  const { update: remove, variant } = Scale.useDelete({ afterSuccess: () => close() });
  const busy = variant === "loading";
  Modals.useBusy(busy);
  const users = data?.uses ?? NO_USERS;
  const inUse = users.length > 0;
  return (
    <Modals.ConfirmLayout
      title="Scale.Delete"
      icon={<Icon.Scale />}
      message={
        inUse ? `${s.name} is in use` : `Are you sure you want to delete ${s.name}?`
      }
      description={
        inUse
          ? "Pick another scale in each of these tasks first."
          : "This action cannot be undone."
      }
      confirm={{
        label: "Delete",
        variant: busy ? "loading" : "error",
        disabled: inUse || loaded !== "success",
      }}
      cancel={{ disabled: busy }}
      onConfirm={() => remove(s.key)}
      onCancel={() => close()}
    >
      {inUse && (
        <Suspense>
          <Users ids={users} />
        </Suspense>
      )}
    </Modals.ConfirmLayout>
  );
};

/** Opens a dialog that deletes an unused scale, or lists the tasks that use it. */
export const useDeleteModal = Modals.create(Delete);
