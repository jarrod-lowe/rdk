// These are the tests of the site @SITE@, in a real browser. The pipeline runs them against each
// environment after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/browser-tests.sh <environment>
//
// rdk created this file once; from now on it is yours, and rdk will not touch it again. Change the
// test, and add more, here or in other files whose names end in .spec.ts. If you delete the file,
// rdk makes it again, unless another one has this test.
import { expect, test } from "../../rdk-managed/browser-tests/rdk.ts";

test("the page opens", async ({ page, problems }) => {
  const answer = await page.goto("/");
  expect(answer?.status()).toBe(200);

  // Nothing throws, every script and style loads, and no address is asked that the app may not use.
  expect.soft(await problems()).toEqual([]);

  // It shows some text. If yours has only pictures, look for one of them here.
  await expect(page.locator("body")).toHaveText(/\S/, { useInnerText: true });
});
