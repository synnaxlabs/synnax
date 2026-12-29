// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type link, user } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Flux } from "@synnaxlabs/pluto";
import { type record, verbs } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";

import {
  remove,
  type RemoveParams,
  retrieveScope,
  type Scope,
} from "@/feature/core-link/remove";
import { Modals } from "@/platform/modals";
import { UsedBy } from "@/platform/used-by";

const RESOURCE_NAME = "link";
const CANNOT_UNDO = "This action cannot be undone.";

const { useResult: useResultScope, useInvalidate: useInvalidateScope } =
  Flux.createRetrieve<{ key: link.Key }, Scope>({
    name: RESOURCE_NAME,
    retrieve: async ({ client, query: { key } }) => await retrieveScope(client, key),
  });

const { useUpdate: useRemove } = Flux.createUpdate<RemoveParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await remove(client, data);
    return data;
  },
});

/** Says what goes on this Core, and whether the other one can still log in to it. */
const describeHere = (
  { link: { name, route }, secret, user }: Scope,
  deletesUser: boolean,
): string => {
  const deleted: string[] = [];
  if (user != null && deletesUser)
    deleted.push(`the user ${user.name} with its API keys`);
  if (secret != null) deleted.push(`the secret ${secret.name}`);
  const sentences: string[] = [];
  if (user != null)
    sentences.push(
      deletesUser
        ? `${name} can no longer log in to this Core.`
        : `${name} can still log in to this Core as the user ${user.name}.`,
    );
  else if (route.user != null)
    sentences.push(
      `${name} can still log in to this Core. An Owner can delete its user.`,
    );
  if (deleted.length > 0)
    sentences.push(`This also deletes ${deleted.join(", and ")}.`);
  return [...sentences, CANNOT_UNDO].join(" ");
};

/** Says what the other Core keeps, which this one cannot delete. */
const describeThere = ({ link: { name, route } }: Scope): string => {
  const kept = `The user of this Core on ${name} stays. Delete it there.`;
  return route.user == null
    ? kept
    : `${kept} ${name} also keeps its link to this Core.`;
};

interface BlockersProps extends Pick<Scope, "blockers"> {
  deletes: boolean;
  onChange: (deletes: boolean) => void;
  onSelect: () => void;
}

/** The records that use the link, with the choice to delete them too. */
const Blockers = ({
  blockers,
  deletes,
  onChange,
  onSelect,
}: BlockersProps): ReactElement => {
  const single = blockers.length === 1;
  return (
    <Flex.Box y gap="small">
      <Text.Text weight={450}>
        {single ? "This task uses the link:" : "These tasks use the link:"}
      </Text.Text>
      <UsedBy.List
        kind={RESOURCE_NAME}
        uses={blockers.map(({ record }) => ({ id: record }))}
        onSelect={onSelect}
      />
      <Modals.ConfirmCheckbox
        label={single ? "Also delete the task" : "Also delete the tasks"}
        description="A running task stops first."
        value={deletes}
        onChange={onChange}
      />
    </Flex.Box>
  );
};

interface DeleteParams {
  link: record.KeyedNamed<link.Key>;
}

const Delete = ({
  link: { key, name },
  close,
}: Modals.ContentProps<DeleteParams, void>): ReactElement => {
  const { data: scope, variant, status } = useResultScope({ key });
  const invalidate = useInvalidateScope();
  // The read has no live updates, so the next dialog reads again.
  useEffect(() => () => invalidate({ key }), [invalidate, key]);
  const { update, variant: removing } = useRemove({ afterSuccess: () => close() });
  const [choosesUser, setChoosesUser] = useState<boolean | null>(null);
  const [deletesBlockers, setDeletesBlockers] = useState(false);
  const canDeleteUser = Access.useDeleteGranted(
    scope?.user == null ? [] : user.resourceID(scope.user.key),
  );
  const isBusy = removing === "loading";
  Modals.useBusy(isBusy);
  const deletesUser =
    scope?.user != null && canDeleteUser && (choosesUser ?? !scope.isUserPersonal);
  const isBlocked = scope != null && scope.blockers.length > 0 && !deletesBlockers;
  const handleConfirm = (): void => {
    if (scope == null) return;
    update({ ...scope, user: deletesUser ? scope.user?.key : undefined });
  };
  return (
    <Modals.ConfirmLayout
      title="Link.Delete"
      icon={<Icon.Core />}
      message={`Are you sure you want to delete the link ${name}?`}
      description={scope == null ? CANNOT_UNDO : describeHere(scope, deletesUser)}
      confirm={{
        label: "Delete",
        variant: isBusy ? "loading" : "error",
        disabled: scope == null || isBlocked,
      }}
      cancel={{ disabled: isBusy }}
      onConfirm={handleConfirm}
      onCancel={() => close()}
    >
      {variant === "error" && <Status.Summary level="small" status={status} />}
      {scope?.user != null && (
        <Modals.ConfirmCheckbox
          label={`Also delete the user ${scope.user.name}`}
          description={canDeleteUser ? undefined : "Only an Owner can delete the user."}
          value={deletesUser}
          onChange={setChoosesUser}
          disabled={!canDeleteUser}
        />
      )}
      {scope != null && scope.blockers.length > 0 && (
        <Blockers
          blockers={scope.blockers}
          deletes={deletesBlockers}
          onChange={setDeletesBlockers}
          onSelect={() => close()}
        />
      )}
      {scope != null && <Text.Text color={9}>{describeThere(scope)}</Text.Text>}
    </Modals.ConfirmLayout>
  );
};

/** Opens a dialog that deletes a link, and what it left on this Core. */
export const useDeleteModal = Modals.create(Delete);
