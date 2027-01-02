// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, user } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Flux } from "@synnaxlabs/pluto";
import { type record, verbs } from "@synnaxlabs/x";
import pluralize from "pluralize";
import { type ReactElement, useEffect, useState } from "react";

import {
  remove,
  type RemoveParams,
  retrieveScope,
  type Scope,
} from "@/feature/core-link/remove";
import { CoreLink } from "@/platform/core-link";
import { Modals } from "@/platform/modals";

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
  { link, secret, sharers, backups, user }: Scope,
  hereName: string,
  deletesUser: boolean,
): string => {
  const { name, route } = link;
  const deleted: string[] = [];
  if (user != null && deletesUser)
    deleted.push(`the user ${user.name} with its API keys`);
  if (secret != null) deleted.push(`the secret ${secret.name}`);
  const sentences: string[] = [];
  if (link.backups != null)
    sentences.push(
      CoreLink.describeRest({ hereName, name, stored: backups.length, sharers }),
    );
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

interface DeleteParams {
  link: record.KeyedNamed<link.Key>;
}

const Delete = ({
  link: { key, name },
  close,
}: Modals.ContentProps<DeleteParams, void>): ReactElement => {
  const { data: scope, variant, status } = useResultScope({ key });
  const hereName = CoreLink.useHereName();
  const invalidate = useInvalidateScope();
  // The read has no live updates, so the next dialog reads again.
  useEffect(() => () => invalidate({ key }), []);
  const { update, variant: removing } = useRemove({ afterSuccess: () => close() });
  const [choosesUser, setChoosesUser] = useState<boolean | null>(null);
  const [deletesBackups, setDeletesBackups] = useState(false);
  const canDeleteUser = Access.useDeleteGranted(
    scope?.user == null ? [] : user.resourceID(scope.user.key),
  );
  const canDeleteBackups = Access.useDeleteGranted(link.backup.RESOURCE_ID);
  const isBusy = removing === "loading";
  Modals.useBusy(isBusy);
  const deletesUser =
    scope?.user != null && canDeleteUser && (choosesUser ?? !scope.isUserPersonal);
  // Another link that keeps the backups needs them.
  const canOffer =
    scope != null && canDeleteBackups && CoreLink.findKeeper(scope.sharers) == null;
  const stored = canOffer ? scope.backups.length : 0;
  const handleConfirm = (): void => {
    if (scope == null) return;
    update({
      ...scope,
      user: deletesUser ? scope.user?.key : undefined,
      backups: deletesBackups ? scope.backups : [],
    });
  };
  return (
    <Modals.ConfirmLayout
      title="Link.Delete"
      icon={<Icon.Core />}
      message={`Are you sure you want to delete the link ${name}?`}
      description={
        scope == null ? CANNOT_UNDO : describeHere(scope, hereName, deletesUser)
      }
      confirm={{
        label: "Delete",
        variant: isBusy ? "loading" : "error",
        disabled: scope == null,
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
      {stored > 0 && (
        <Modals.ConfirmCheckbox
          label={`Also delete its ${pluralize("backup", stored, true)}`}
          description={`Without them, ${name} cannot be restored from this Core.`}
          value={deletesBackups}
          onChange={setDeletesBackups}
        />
      )}
      {scope != null && <Text.Text color={9}>{describeThere(scope)}</Text.Text>}
    </Modals.ConfirmLayout>
  );
};

/** Opens a dialog that deletes a link, and what it left on this Core. */
export const useDeleteModal = Modals.create(Delete);
