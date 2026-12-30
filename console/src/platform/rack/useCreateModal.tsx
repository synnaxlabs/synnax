// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack, status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Note } from "@synnaxlabs/lyra/note";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Rack, Synnax } from "@synnaxlabs/pluto";
import { type ReactElement, useEffect, useRef, useState } from "react";

import { Code } from "@/platform/code";
import { Modals } from "@/platform/modals";

interface NameProps {
  onCreated: (created: Rack.CreateResult) => void;
}

const Name = ({ onCreated }: NameProps): ReactElement => {
  const client = Synnax.use();
  const [name, setName] = useState("");
  const [error, setError] = useState<string>();
  const mounted = useRef(true);
  useEffect(
    () => () => {
      mounted.current = false;
    },
    [],
  );
  const create = Rack.useCreate({
    afterSuccess: async ({ data }) => {
      if (mounted.current) return onCreated(data);
      // unmounted before the key could be shown, so nobody holds its secret
      await client?.auth.apiKeys.delete(data.key.key);
    },
  });
  // a user who cannot delete keys could not clean up a key created after a close
  Modals.useBusy(create.variant === "loading");
  const handleCreate = (): void => {
    const trimmed = name.trim();
    if (trimmed === "") return setError("Name is required");
    create.update({ name: trimmed });
  };
  return (
    <>
      <Modal.Body>
        <Modals.NameInput
          value={name}
          error={error}
          onChange={(next) => {
            setName(next);
            setError(undefined);
          }}
        />
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End>
          <Button.Button
            variant="filled"
            status={status.keepVariants(create.variant, "loading")}
            disabled={client == null}
            onClick={handleCreate}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
          >
            Create
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </>
  );
};

interface KeyProps {
  created: Rack.CreateResult;
  close: () => void;
}

const Key = ({ created, close }: KeyProps): ReactElement => (
  <>
    <Modal.Body>
      <Flex.Box y>
        <Text.Text level="h4">{`Copy the key for ${created.rack.name}`}</Text.Text>
        <Note.Note variant="warning" y gap="small">
          <Text.Text weight={500} status="warning">
            <Icon.Warning />
            You can only see this key once
          </Text.Text>
          <Text.Text level="small" color={9}>
            Give it to the Driver when you install it. If you lose it, create a new key.
          </Text.Text>
        </Note.Note>
        <Code.Snippet label="API key" code={[[created.token]]} primary />
      </Flex.Box>
    </Modal.Body>
    <Modal.Footer>
      <Nav.Bar.End>
        <Button.Button variant="outlined" onClick={close}>
          Done
        </Button.Button>
      </Nav.Bar.End>
    </Modal.Footer>
  </>
);

const Create = ({
  close,
}: Modals.ContentProps<Record<never, never>, void>): ReactElement => {
  const [created, setCreated] = useState<Rack.CreateResult | null>(null);
  return (
    <Modal.Frame>
      <Modal.Header icon={<Icon.Rack />}>Driver.Create</Modal.Header>
      {created == null ? (
        <Name onCreated={setCreated} />
      ) : (
        <Key created={created} close={() => close()} />
      )}
    </Modal.Frame>
  );
};

/** Opens a modal that creates a rack together with the API key its Driver uses. */
export const useCreateModal = Modals.create(Create);

/**
 * Reports whether the subject may create a rack together with its API key. The key
 * needs create and update on the rack.
 */
export const useCreateGranted = (): boolean => {
  const create = Access.useCreateGranted(rack.TYPE_RESOURCE_ID);
  const update = Access.useUpdateGranted(rack.TYPE_RESOURCE_ID);
  return create && update;
};
