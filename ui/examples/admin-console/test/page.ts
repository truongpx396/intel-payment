// How an operator works the page, for the tests: by the words on it.
import { fireEvent, screen, within } from "@testing-library/react";

export type Scoped = ReturnType<typeof within>;

export const type = (label: string | RegExp, value: string, inside: Scoped | typeof screen = screen) => fireEvent.change(inside.getByLabelText(label), { target: { value } });
export const press = (name: string | RegExp, inside: Scoped | typeof screen = screen) => fireEvent.click(inside.getByRole("button", { name }));
export const region = async (name: string) => within(await screen.findByRole("region", { name }));
export const signIn = (who = "dana", realm?: string) => {
  type("Your name", who);
  if (realm !== undefined) type("Realm (optional)", realm);
};
