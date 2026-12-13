import type { Page } from "@playwright/test";
import { expect, type Reprise, test } from "./app";

const people = (page: Page) => page.getByRole("list", { name: "People to write to" }).getByRole("button");

async function contacts(page: Page, r: Reprise): Promise<void> {
  await r.start();
  await page.goto(`${r.url}/#/contacts`);
  await expect(page.locator("#rows tr")).not.toHaveCount(0);
}

test("fields save as you type, and an accidental change can be put back", async ({ page, reprise }) => {
  reprise.campaign("Paris", ["Ada", "Alan"]);
  await contacts(page, reprise);
  await page.getByRole("button", { name: "Ada", exact: true }).click();
  await expect(page.getByRole("button", { name: "Add contact" })).toBeHidden();

  await page.getByLabel("First name").fill("");
  await expect(page.locator(".field .saved").first()).toHaveText("Saved");
  await expect(page.locator("#detail-title")).toHaveText("ada@example.com");
  expect(reprise.cli("list")).not.toContain("Ada");

  await page.getByLabel("Notes: what you talked about").fill("Talked about Drupal AI");
  await page.getByLabel("Notes: what you talked about").blur();
  await expect(
    page
      .locator(".field")
      .filter({ has: page.locator("#d-notes") })
      .locator(".saved"),
  ).toHaveText("Saved");

  await page.getByText("Earlier values").click();
  const firstName = page.locator("#history li").filter({ hasText: "First name" });
  await expect(firstName).toContainText("Ada");
  await firstName.getByRole("button", { name: "Restore" }).click();
  await expect(page.getByLabel("First name")).toHaveValue("Ada");
  await expect(page.locator("#detail-title")).toHaveText("Ada");
  await expect(page.getByLabel("Notes: what you talked about")).toHaveValue("Talked about Drupal AI");
});

test("Back and Forward return to the page and person you were on", async ({ page, reprise }) => {
  reprise.campaign("Paris", ["Ada", "Alan"]);
  await reprise.start();
  await page.goto(`${reprise.url}/#/queue`);
  await page.getByRole("link", { name: "Contacts" }).click();
  await page.getByRole("button", { name: "Ada", exact: true }).click();
  await page.getByRole("button", { name: "Alan", exact: true }).click();
  await expect(page.locator("#detail-title")).toHaveText("Alan");

  await page.getByRole("button", { name: "Back" }).click();
  await expect(page.locator("#detail-title")).toHaveText("Ada");
  await page.keyboard.press("Alt+ArrowLeft");
  await page.keyboard.press("Alt+ArrowLeft");
  await expect(page.locator("#queue")).toBeVisible();
  await page.getByRole("button", { name: "Forward" }).click();
  await page.getByRole("button", { name: "Forward" }).click();
  await expect(page.locator("#contacts")).toBeVisible();
  await expect(page.locator("#detail-title")).toHaveText("Ada");
});

test("the queue and the contacts list work from the keyboard", async ({ page, reprise }) => {
  reprise.campaign("Paris", ["Ada", "Alan", "Grace"]);
  reprise.cli("draft", "--campaign", "Paris");
  await reprise.start();
  await page.goto(`${reprise.url}/#/queue`);
  await page.locator("#campaign").selectOption("Paris");
  await expect(people(page)).toHaveCount(3);

  await page.keyboard.press("1"); // focus lands on the heading, then ↓ goes into the list
  await page.keyboard.press("ArrowDown");
  await expect(people(page).first()).toBeFocused();
  await page.keyboard.press("ArrowDown");
  await expect(page.locator(".sheet h2")).toHaveText(await people(page).nth(1).locator("strong").textContent());
  await page.keyboard.press("ArrowRight");
  await expect(page.locator("#q-draft")).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(people(page).nth(1)).toBeFocused();

  await page.keyboard.press("/");
  await expect(page.locator("#q")).toBeFocused();
  await expect(page.locator("#contacts")).toBeVisible();
  await page.keyboard.press("Escape"); // leaves the search box as it is
  await page.locator("#rows .name-button").first().focus();
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("ArrowRight");
  await expect(page.locator("#detail-title")).toBeFocused();
  await expect(page.locator("#detail-title")).toHaveText(await page.locator("#rows .name-button").nth(1).textContent());

  await page.locator("body").click();
  await page.keyboard.press("?");
  await expect(page.locator("#shortcuts")).toBeFocused();
});

test("skipping is for one campaign, and can be undone", async ({ page, reprise }) => {
  reprise.campaign("Paris", ["Ada", "Alan"]);
  await reprise.start();
  await page.goto(`${reprise.url}/#/queue`);
  await page.locator("#campaign").selectOption("Paris");
  await people(page).filter({ hasText: "Ada" }).click();
  await page.getByRole("button", { name: "Skip in this campaign" }).click();
  await expect(people(page)).toHaveCount(1);
  await expect(page.locator("#progress")).toContainText("in Paris only");

  await page.getByRole("link", { name: "Contacts" }).click();
  await expect(page.locator("#status-col")).toHaveText("Status in Paris");
  await page.getByRole("button", { name: "Ada", exact: true }).click();
  await page.getByRole("button", { name: "Back in the queue" }).click();
  await expect(page.locator("#queue-count")).toHaveText("2");
});

test("the top bar stays in view when you scroll", async ({ page, reprise }) => {
  reprise.campaign(
    "Paris",
    Array.from({ length: 60 }, (_, i) => `Person${String(i)}`),
  );
  await contacts(page, reprise);
  await page.mouse.wheel(0, 3000);
  await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(100);
  expect((await page.locator(".topbar").boundingBox())?.y).toBe(0);
});

test("Contacts lists everyone, not only the campaign open in the queue", async ({ page, reprise }) => {
  reprise.campaign("Paris", ["Ada"]);
  reprise.campaign("LinkedIn", ["Ken", "Dennis"]);
  await reprise.start();
  await page.goto(`${reprise.url}/#/queue`);
  await page.locator("#campaign").selectOption("Paris");
  await page.getByRole("link", { name: "Contacts" }).click();
  await expect(page.locator("#rows tr")).toHaveCount(3);
  await page.locator("#f-event").selectOption("LinkedIn");
  await expect(page.locator("#rows tr")).toHaveCount(2);
  await page.locator("#f-event").selectOption("");
  await page.locator("#f-status").selectOption("new"); // a status means: at that point in Paris
  await expect(page.locator("#rows tr")).toHaveCount(1);
});

test("shift-click selects a range, and the selection can be drafted again", async ({ page, reprise }) => {
  reprise.campaign("Paris", ["Ada", "Alan", "Grace", "Linus"]);
  await reprise.start();
  await page.goto(`${reprise.url}/#/queue`);
  await page.locator("#campaign").selectOption("Paris");
  await page.getByRole("link", { name: "Contacts" }).click();
  const box = (name: string) => page.getByRole("checkbox", { name: `Select ${name}` });
  await box("Linus").click();
  await box("Alan").click({ modifiers: ["Shift"] });
  await expect(page.locator("#selected-count")).toHaveText("3 selected");
  await page.getByRole("button", { name: "Draft again in Paris" }).click();
  await expect(page.locator("#progress")).toHaveText("Finished: 3 drafted.");
  expect(reprise.cli("list", "--campaign", "Paris", "--status", "drafted")).not.toContain("Ada");

  // drafts that exist are only replaced after a second click
  await page.getByRole("link", { name: "Contacts" }).click();
  await box("Grace").click();
  await page.locator("#bulk-draft").click();
  await expect(page.locator("#bulk-draft")).toHaveText("Replace 1 draft? Click again");
  await page.locator("#bulk-draft").click();
  await expect(page.locator("#progress")).toHaveText("Finished: 1 drafted.");
});
