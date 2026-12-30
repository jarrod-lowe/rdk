// This logs in to the site site in a real browser, with the test login web of people.
// The test is skipped until you have made it yours, in the three places below.
//
// Nobody sees Cognito's login pages here. When the app sends the browser there, rdk answers in their
// place, and sends it straight back. The app then gets a real token, with which it calls the real API.
// Whatever the app asks for, the token has the scopes that the project acme-core gives the login.
// It belongs to no person, so there is no name and no email address in it. Where test logins are off, as
// they are in production unless a policy says otherwise, a test that asks for `login` is skipped.
//
// Never print the token, or anything with it in it: anyone can read the log of a public repository.
//
// rdk created this file once; from now on it is yours, and rdk will not touch it again. If you delete
// it, rdk makes it again, unless another file here has this test.
import { expect, test } from "../../rdk-managed/browser-tests/rdk.ts";

test("someone logs in", async ({ page, login, problems }) => {
  // 1. Take this line out when you have done 2 and 3.
  test.skip(true, "this file does not say yet what to press, and what the page then shows");

  await page.goto("/");
  const sent = page.waitForRequest((request) => request.url().startsWith(`${login.address}/`));

  // 2. What to press to log in: the text of the button. If the app sends everyone to log in at once,
  //    take the line out, and move the one with waitForRequest up, above page.goto.
  await page.getByRole("button", { name: "Log in" }).click();
  await sent;

  // 3. What the page shows only to someone who is logged in. The best is something that came from the
  //    API, as that shows that the API takes the token. A test login may have no data of its own yet.
  await expect(page.getByText("Welcome")).toBeVisible();

  expect(await problems()).toEqual([]);
});
