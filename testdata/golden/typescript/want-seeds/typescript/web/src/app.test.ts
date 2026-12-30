import { expect, test } from "vitest";
import { show } from "./app";

test("the page has its title", () => {
  const root = document.createElement("main");
  show(root);
  expect(root.querySelector("h1")?.textContent).toBe("It works");
});
