// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, status } from "@synnaxlabs/client";
import type { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import type { ReactElement } from "react";

import { Modals } from "@/platform/modals";
import { List } from "@/platform/used-by/List";

export interface DeleteLayoutProps {
  title: string;
  icon: Icon.ReactElement;
  /** The kind of the items, such as "scale". */
  kind: string;
  /** The items to delete. */
  items: { name: string }[];
  /** The records that use the items, or none while they load. */
  users: resource.ID[];
  /** The read of the users. Delete waits until it succeeds. */
  read: { variant: status.Variant; status: status.Status };
  /** What the delete does, which shows while no record uses the items. */
  description?: string;
  /** How the user ends the uses, which shows while there are any. */
  remedy: string;
  /** The delete is on its way. */
  busy: boolean;
  onDelete: () => void;
  onClose: () => void;
}

/**
 * The content of a dialog that deletes items. While a record uses one of them, it lists
 * the records and disables Delete.
 */
export const DeleteLayout = ({
  title,
  icon,
  kind,
  items,
  users,
  read,
  description = "This action cannot be undone.",
  remedy,
  busy,
  onDelete,
  onClose,
}: DeleteLayoutProps): ReactElement => {
  Modals.useBusy(busy);
  const inUse = users.length > 0;
  const single = items.length === 1 ? items[0].name : undefined;
  let message = `Are you sure you want to delete ${single ?? `${items.length} ${kind}s`}?`;
  if (inUse)
    message =
      single == null ? `Some of these ${kind}s are in use` : `${single} is in use`;
  return (
    <Modals.ConfirmLayout
      title={title}
      icon={icon}
      message={message}
      description={inUse ? remedy : description}
      confirm={{
        label: "Delete",
        variant: busy ? "loading" : "error",
        disabled: read.variant !== "success" || inUse,
      }}
      cancel={{ disabled: busy }}
      onConfirm={onDelete}
      onCancel={onClose}
    >
      {read.variant === "error" && (
        <Status.Summary level="small" status={read.status} />
      )}
      {inUse && (
        <List kind={kind} uses={users.map((id) => ({ id }))} onSelect={onClose} />
      )}
    </Modals.ConfirmLayout>
  );
};
