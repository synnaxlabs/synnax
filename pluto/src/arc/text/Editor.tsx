// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, query, type Synnax as Client } from "@synnaxlabs/client";

import { NAME } from "@/arc/language";
import { useHasText, useSingleDispatch, useType } from "@/arc/queries";
import { useKey } from "@/arc/Suspended";
import { collab } from "@/arc/text/collab";
import { Code } from "@/code";
import { Synnax } from "@/synnax";

const AUTOMATION_PLACEHOLDER = "Start typing to write your automation";
const MODULE_PLACEHOLDER = "Start typing to write your module";

export interface EditorProps extends Pick<
  Code.EditorProps,
  "autoFocus" | "extraMenuItems" | "openResource"
> {}

const bootstrap = (client: Client | null, key: arc.Key): collab.Text | null => {
  const cached = client?.arcs.watch(key).getCached();
  if (!query.isLive(cached) || cached.source.mode !== "text") return null;
  const doc = cached.source.text.doc;
  return doc != null ? collab.Text.bootstrap(doc) : null;
};

export const Editor = ({
  autoFocus = false,
  extraMenuItems,
  openResource,
}: EditorProps) => {
  const resourceKey = useKey();
  const client = Synnax.use();
  const isModule = useType() === "module";
  const dispatch = useSingleDispatch();
  const hasText = useHasText();

  // text is the working CRDT replica. It is bootstrapped once the document loads and
  // lives for the editor's lifetime, materializing the value and translating edits to
  // operations.
  const text = hasText ? bootstrap(client, resourceKey) : null;

  const handleEdit = (edits: readonly collab.Change[]) => {
    if (text == null) return;
    const actions = text.applyChanges(collab.changesToDiffs(text.value(), edits));
    if (actions.length > 0) dispatch(actions);
  };

  // connect subscribes the editor to operations from other editors: each cached update
  // for this arc is merged into the replica and reflected into the editor as a minimal
  // edit. Returning the unsubscribe lets React tear the subscription down on unmount.
  const connect = (handle: Code.EditorHandle | null) => {
    if (handle == null || text == null || client == null) return;
    return client.arcs.watch(resourceKey).onChange((cached) => {
      if (!query.isLive(cached) || cached.source.mode !== "text") return;
      text.sync(cached.source.text.doc);
      handle.setValue(text.value());
    });
  };

  if (text == null) return null;
  const value = text.value();
  return (
    <Code.Editor
      ref={connect}
      initialValue={value}
      onEdit={handleEdit}
      language={NAME}
      isModule={isModule}
      resource={arc.resourceID(resourceKey)}
      stored
      background={0}
      placeholder={isModule ? MODULE_PLACEHOLDER : AUTOMATION_PLACEHOLDER}
      autoFocus={autoFocus && value.length === 0}
      extraMenuItems={extraMenuItems}
      openResource={openResource}
      scrollBeyondLastLine
    />
  );
};
