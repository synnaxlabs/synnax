// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/credential/apikey/useCreateModal.css";

import {
  type auth,
  type resource,
  status,
  type TimeSpan,
  TimeStamp,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { useClock, useNow } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Credential } from "@synnaxlabs/pluto";
import type { StringTimeStamp } from "@synnaxlabs/x";
import { type ReactElement, useRef, useState } from "react";

import { Code } from "@/platform/code";
import { Expiry } from "@/platform/credential/apikey/expiry";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";

export interface CreateModalParams {
  /** The user who owns the new key. */
  subject: resource.ID;
}

type CloseProps = Pick<
  Modals.ContentProps<CreateModalParams, auth.apiKey.Key>,
  "close"
>;

interface NameProps extends CloseProps {
  subject: resource.ID;
  onCreated: (created: Credential.APIKey.CreateResult) => void;
}

const LABELS: Record<Exclude<Expiry.Expiry, "longest">, string> = {
  "30d": "30 days",
  "90d": "90 days",
  "1y": "1 year",
  custom: "Custom",
};

const label = (expiry: Expiry.Expiry, max: TimeSpan | null): string => {
  if (expiry !== "longest") return LABELS[expiry];
  return max == null ? "No expiry" : "As long as allowed";
};

const longestHelp = (max: TimeSpan | null): string =>
  max == null
    ? "The key works until you delete it."
    : `The key works for ${max.toString()}, the longest that the Core allows.`;

const Name = ({ subject, close, onCreated }: NameProps): ReactElement => {
  const [name, setName] = useState("");
  const clock = useClock();
  const [opened] = useState(() => clock());
  // Each open of the dialog reads the limit again.
  const limit = Credential.APIKey.useMaxLifetime({ at: Number(opened.valueOf()) });
  // The choices wait for the limit, so a click never picks one the Core refuses.
  const loaded = limit.variant === "success";
  const max = loaded ? limit.data : null;
  const allowed = Expiry.choices(max);
  const [picked, setExpiry] = useState<Expiry.Expiry | null>(null);
  const expiry =
    picked != null && allowed.includes(picked) ? picked : Expiry.preselect(max);
  const [pickedCustom, setCustom] = useState<StringTimeStamp | null>(null);
  const custom = pickedCustom ?? String(Expiry.preselectCustom(opened, max).valueOf());
  const query = { subject };
  const refreshKeys = Credential.APIKey.useRefresh();
  const { updateAsync, variant } = Credential.APIKey.useCreate({
    afterSuccess: ({ data }) => {
      refreshKeys(query);
      onCreated(data);
    },
  });
  const busy = variant === "loading";
  Modals.useBusy(busy);
  const empty = name.trim() === "";
  const customAt = new TimeStamp(custom);
  const now = useNow((now) => {
    if (expiry !== "custom" || !customAt.after(now)) return null;
    const fitsAt = max == null ? null : customAt.sub(max);
    return fitsAt?.after(now) === true ? fitsAt : customAt;
  });
  const past = expiry === "custom" && !customAt.after(now);
  const tooLate = expiry === "custom" && max != null && customAt.after(now.add(max));
  const customError = past
    ? "Expiry must be in the future"
    : tooLate
      ? `Expiry must be at most ${max?.toString()} from now`
      : undefined;
  // One key press can run both the field's handler and the submit command, before a
  // render shows the create as loading.
  const creating = useRef(false);
  const create = async (): Promise<void> => {
    await updateAsync({
      subject,
      name: name.trim(),
      expiry: Expiry.resolve(expiry, customAt),
    });
    creating.current = false;
  };
  const handleCreate = (): void => {
    if (creating.current || !loaded || empty || customError != null) return;
    creating.current = true;
    void create();
  };
  return (
    <>
      <Modal.Body>
        <Input.Text
          level="h2"
          variant="text"
          value={name}
          onChange={setName}
          onKeyDown={(e) => {
            if (e.key === "Enter") handleCreate();
          }}
          placeholder="Key name"
          aria-label="Key name"
          autoFocus
        />
        <Text.Text level="small" color={9}>
          Name the key after the script or service that uses it.
        </Text.Text>
        {limit.variant === "error" && (
          <Status.Summary
            variant="error"
            message="Failed to retrieve the key lifetime limit"
            description={limit.status.description}
          />
        )}
        {loaded && (
          <Input.Item
            label="Expiry"
            helpText={expiry === "longest" ? longestHelp(max) : undefined}
          >
            <Select.Buttons<Expiry.Expiry> value={expiry} onChange={setExpiry}>
              {allowed.map((e) => (
                <Select.Item<Expiry.Expiry> key={e} itemKey={e}>
                  {label(e, max)}
                </Select.Item>
              ))}
            </Select.Buttons>
          </Input.Item>
        )}
        {loaded && expiry === "custom" && (
          <Input.Item
            label="Expiry date"
            status={customError != null ? "error" : undefined}
            helpText={customError}
          >
            <Input.DateTime
              value={custom}
              onChange={setCustom}
              aria-label="Expiry date"
            />
          </Input.Item>
        )}
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End x align="center">
          <Button.Button
            variant="outlined"
            onClick={() => close()}
            disabled={busy}
            shortcut={Shortcut.CANCEL_COMMAND}
          >
            Cancel
          </Button.Button>
          <Button.Button
            variant="filled"
            status={status.keepVariants(variant, "loading")}
            disabled={!loaded || empty}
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

interface TokenProps extends CloseProps {
  created: Credential.APIKey.CreateResult;
}

const Token = ({ created, close }: TokenProps): ReactElement => {
  // Only Done closes the modal, because no other place shows the key again.
  Modals.useBusy(true);
  return (
    <>
      <Modal.Body className={CSS.BE("create-key", "token")}>
        <Text.Text level="h4">{`Copy the key for ${created.key.name}`}</Text.Text>
        <Text.Text color={9}>
          The Core shows it only once. Store it somewhere safe, such as a password
          manager.
        </Text.Text>
        <Code.Snippet label="API key" code={[[created.token]]} primary />
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End x align="center">
          <Button.Button variant="outlined" onClick={() => close(created.key.key)}>
            Done
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </>
  );
};

const Content = ({
  subject,
  close,
}: Modals.ContentProps<CreateModalParams, auth.apiKey.Key>): ReactElement => {
  const [created, setCreated] = useState<Credential.APIKey.CreateResult | null>(null);
  return (
    <Modal.Frame className={CSS.B("create-key")}>
      <Modal.Header icon={<Icon.APIKey />} closeHidden={created != null}>
        Create API key
      </Modal.Header>
      {created == null ? (
        <Name subject={subject} close={close} onCreated={setCreated} />
      ) : (
        <Token created={created} close={close} />
      )}
    </Modal.Frame>
  );
};

/**
 * Opens a modal that names and creates an API key, then shows its token once. Resolves
 * with the key once the user is done, or null when the user cancels.
 */
export const useCreateModal = Modals.createPrompt<auth.apiKey.Key, CreateModalParams>(
  Content,
);
