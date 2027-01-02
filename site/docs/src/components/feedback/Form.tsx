// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Breadcrumb } from "@synnaxlabs/lyra/breadcrumb";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Text } from "@synnaxlabs/lyra/text";
import { deep } from "@synnaxlabs/x";
import { type ReactElement, type SubmitEvent, useEffect, useState } from "react";
import * as z from "zod";

const path = deep.path<z.infer<typeof formSchema>>();

const formSchema = z.object({
  name: z.string().min(1, "Enter your name"),
  email: z.email("Enter a valid email"),
  description: z.string().min(1, "Please enter a message"),
});

interface SendButtonProps {
  loading: boolean;
  success: boolean;
  onClick: () => void;
}

const SendButton = ({ loading, success, onClick }: SendButtonProps): ReactElement => {
  const values = [
    Base.useFieldValue(path.name),
    Base.useFieldValue(path.email),
    Base.useFieldValue(path.description),
  ];
  const incomplete = values.some((v) => v == null || v.trim().length === 0);
  return (
    <Button.Button
      type="button"
      gap="medium"
      variant="outlined"
      status={loading ? "loading" : undefined}
      disabled={success || incomplete}
      onClick={onClick}
    >
      {success ? <Icon.Check /> : "Send"}
    </Button.Button>
  );
};

/** Sends the reader's feedback and closes the dialog. */
export const Form = (): ReactElement => {
  const { close } = Dialog.useContext();
  const [loading, setLoading] = useState(false);
  const [softSuccess, setSuccess] = useState(false);

  useEffect(() => {
    if (!softSuccess) return;
    const timeout = setTimeout(close, 300);
    return () => clearTimeout(timeout);
  }, [softSuccess, close]);

  const methods = Base.use<typeof formSchema>({
    schema: formSchema,
    values: {
      name: "",
      email: "",
      description: "",
    },
  });

  const handleSubmit = (e: SubmitEvent<HTMLFormElement>) => {
    e.preventDefault();
    submit();
  };

  const submit = () => {
    const post = async (): Promise<void> => {
      if (!methods.validate()) return;
      const data = new FormData();
      const value = methods.value();
      data.append("name", value.name);
      data.append("email", value.email);
      data.append("description", value.description);
      setLoading(true);
      let ok = false;
      try {
        const res = await fetch("https://formspree.io/f/mpwwklbr", {
          method: "POST",
          body: data,
          headers: { Accept: "application/json" },
        });
        ok = res.ok;
        if (!ok) console.error(res);
      } catch (e) {
        console.error(e);
      }
      setLoading(false);
      if (ok) setSuccess(true);
      else window.alert("Something went wrong. Please try again later");
    };
    post().catch(console.error);
  };

  return (
    <Base.Form<typeof formSchema> {...methods}>
      <Flex.Box
        el="form"
        id="my-form"
        className="feedback-form"
        onSubmit={handleSubmit}
        direction="y"
        style={{
          width: "800px",
          maxWidth: "100%",
        }}
        align="center"
        empty
      >
        <Nav.Bar location="top" size="5rem">
          <Nav.Bar.Start style={{ paddingLeft: "2rem" }}>
            <Breadcrumb.Breadcrumb>
              <Icon.Feedback color={9} />
              Feedback
            </Breadcrumb.Breadcrumb>
          </Nav.Bar.Start>
          <Nav.Bar.End style={{ paddingRight: "1rem" }}>
            <Button.Button
              type="button"
              variant="text"
              size="small"
              textColor={8}
              aria-label="Close"
              tooltip="Close"
              onClick={close}
            >
              <Icon.Close />
            </Button.Button>
          </Nav.Bar.End>
        </Nav.Bar>
        <Flex.Box
          direction="y"
          style={{ width: "100%", padding: "4rem 3rem 2rem 3rem" }}
          gap="small"
        >
          <Base.Field
            style={{ width: "100%" }}
            path={path.description}
            showLabel={false}
            showHelpText={false}
            grow
          >
            {(p) => (
              <Input.Text
                {...p}
                area
                aria-label="Feedback"
                maxLength={50000}
                placeholder="What can we improve?"
                autoFocus
                variant="text"
                grow
                shrink
                style={{
                  width: "100%",
                  maxHeight: 200,
                  flexBasis: 200,
                  height: "100%",
                  borderRadius: "2px",
                  fontSize: "var(--pluto-h4-size)",
                  whiteSpace: "pre-wrap",
                }}
              />
            )}
          </Base.Field>
          <Flex.Box direction="y" empty>
            <Base.Field path={path.name} label="Name" align="stretch">
              {(p) => <Input.Text {...p} size="medium" placeholder="Gaal Dornik" />}
            </Base.Field>
            <Base.Field path={path.email} label="Email">
              {(p) => (
                <Input.Text {...p} size="medium" placeholder="gaal@streeling.edu" />
              )}
            </Base.Field>
            <Text.Text level="small" color={10} style={{ display: "block" }}>
              We use your name and email to follow up on your feedback.{" "}
              <a href="https://formspree.io" target="_blank" rel="noreferrer">
                Formspree
              </a>{" "}
              handles these messages for us.
            </Text.Text>
          </Flex.Box>
        </Flex.Box>
        <Nav.Bar location="bottom" size="7rem">
          <Nav.Bar.End style={{ paddingRight: "1.5rem" }}>
            <SendButton loading={loading} success={softSuccess} onClick={submit} />
          </Nav.Bar.End>
        </Nav.Bar>
      </Flex.Box>
    </Base.Form>
  );
};
