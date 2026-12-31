// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status, UnexpectedError, user } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Access, Synnax, User } from "@synnaxlabs/pluto";
import { type SubmitEvent, useEffect, useId, useRef } from "react";

import { Core } from "@/platform/core";
import { Credential } from "@/platform/credential";
import { Modals } from "@/platform/modals";

const path = User.formPath;

const NAME_INPUT_PROPS: Partial<Input.TextProps> = {
  variant: "text",
  level: "h2",
  autoFocus: true,
  placeholder: "Full name",
  full: "x",
};

const USERNAME_INPUT_PROPS: Partial<Input.TextProps> = {
  placeholder: "None",
  name: "username",
  autoComplete: "username",
  full: "x",
};

const PASSWORD_INPUT_PROPS: Partial<Input.TextProps> = {
  placeholder: "None",
  type: "password",
  name: "password",
  // never the viewer's own saved password
  autoComplete: "new-password",
  full: "x",
};

const Register = ({ close }: Modals.ContentProps<Record<never, never>, void>) => {
  const client = Synnax.use();
  const { password: passwordAccepted } = Core.useAcceptedMethods(client?.params);
  const openCredentials = Credential.useModal();
  const open = useRef(true);
  useEffect(() => {
    open.current = true;
    return () => {
      open.current = false;
    };
  }, []);
  const { form, save, variant } = User.useForm({
    query: null,
    afterSave: ({ value }) => {
      if (!open.current) return;
      const { key, name } = value();
      if (key == null) throw new UnexpectedError("User key is null");
      close();
      openCredentials({ subject: user.resourceID(key), title: ["Sign-in", name] });
    },
  });
  Modals.useBusy(variant === "loading");
  const formID = useId();
  const handleSubmit = (e: SubmitEvent<HTMLFormElement>) => {
    e.preventDefault();
    // Hidden fields must not fail validation.
    if (!passwordAccepted) {
      form.set(path.username, "");
      form.set(path.password, "");
    }
    save();
  };

  return (
    <Modal.Frame>
      <Modal.Header icon={<Icon.User />}>User.Register</Modal.Header>
      <Modal.Body>
        <Form.Form<typeof User.formSchema> {...form}>
          <Flex.Box y>
            <Form.TextField
              path={path.name}
              label="Name"
              inputProps={NAME_INPUT_PROPS}
            />
            {/* the role stays out, because its select button would submit the form */}
            <form id={formID} onSubmit={handleSubmit} style={{ display: "contents" }}>
              <Form.TextField
                path={path.username}
                label="Username"
                visible={passwordAccepted}
                inputProps={USERNAME_INPUT_PROPS}
              />
              <Form.TextField
                path={path.password}
                label="Password"
                helpText={Credential.Password.RULE}
                visible={passwordAccepted}
                inputProps={PASSWORD_INPUT_PROPS}
              />
            </form>
            <Form.Field path={path.role} label="Role" emptiable>
              {({ value, onChange }) => (
                <Access.Role.Select value={value} onChange={onChange} />
              )}
            </Form.Field>
          </Flex.Box>
        </Form.Form>
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End>
          <Button.Button
            type="submit"
            form={formID}
            status={status.keepVariants(variant, "loading")}
            disabled={client == null}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
            variant="filled"
          >
            Register
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

export const useRegisterModal = Modals.create(Register);

/**
 * Reports whether the subject may register a user. Registering creates the user. On a
 * Core that accepts passwords, the form can also give the user a password, which needs
 * update on the user, and deletes the user when the password fails, which needs delete.
 */
export const useRegisterGranted = (): boolean => {
  const client = Synnax.use();
  const { password } = Core.useAcceptedMethods(client?.params);
  const create = Access.useCreateGranted(user.TYPE_RESOURCE_ID);
  const update = Access.useUpdateGranted(user.TYPE_RESOURCE_ID);
  const remove = Access.useDeleteGranted(user.TYPE_RESOURCE_ID);
  return create && (!password || (update && remove));
};
