import type { Page } from "@playwright/test";
import { expect, type Reprise, test } from "./app";

const people = (page: Page) => page.getByRole("list", { name: "People to write to" }).getByRole("listitem");

async function open(page: Page, r: Reprise, campaign: string): Promise<void> {
  await r.start();
  await page.goto(`${r.url}/#/queue`);
  await page.locator("#campaign").selectOption(campaign);
  await expect(page.locator("#queue-sub")).toContainText(campaign);
}

test("Draft all drafts everyone and the contacts list follows", async ({ page, reprise }) => {
  reprise.campaign("Paris", ["Ada", "Alan", "Grace", "Linus", "Barbara"]);
  await open(page, reprise, "Paris");
  await expect(page.locator("#draft-all")).toHaveText("Draft all 5");
  await page.locator("#draft-all").click();
  await expect(page.locator("#progress")).toHaveText("Finished: 5 drafted.");
  await expect(people(page).filter({ hasText: "Drafted" })).toHaveCount(5);
  await expect(page.locator("#draft-all")).toHaveText("All drafted");
  await page.getByRole("link", { name: "Contacts" }).click();
  await page.locator("#f-status").selectOption("new");
  await expect(page.getByText("No contacts match")).toBeVisible();
});

test.describe("a slow AI tool", () => {
  test.use({ agentMs: 1500 });

  test("switching campaign stops the run instead of drafting into the new one", async ({ page, reprise }) => {
    reprise.campaign("Paris", ["Ada", "Alan", "Grace", "Linus", "Barbara", "Edsger"]);
    reprise.campaign("Vienna", ["Ken", "Dennis"]);
    await open(page, reprise, "Paris");
    await page.locator("#draft-all").click();
    await expect(page.locator("#run")).toBeVisible();
    await page.locator("#campaign").selectOption("Vienna");
    await expect(page.locator("#progress")).toContainText("Stopped");
    await expect(people(page)).toHaveCount(2);
    await page.waitForTimeout(2000); // long enough for any request still running to land
    expect(reprise.cli("list", "--campaign", "Vienna", "--status", "drafted")).toBe("");
    expect(reprise.cli("list", "--campaign", "Paris", "--status", "drafted")).not.toContain("Edsger");
  });
});

test("a double click on Mark sent removes only that person", async ({ page, reprise }) => {
  reprise.campaign("Paris", ["Ada", "Alan", "Grace"]);
  reprise.cli("draft", "--campaign", "Paris");
  await open(page, reprise, "Paris");
  await people(page).filter({ hasText: "Ada" }).click();
  await page.getByRole("button", { name: "Mark sent" }).dblclick();
  await expect(people(page)).toHaveCount(2);
  await expect(people(page).filter({ hasText: "Alan" })).toHaveCount(1);
  await expect(people(page).filter({ hasText: "Grace" })).toHaveCount(1);
});

test("an empty draft is not sent", async ({ page, reprise }) => {
  reprise.campaign("Paris", ["Ada"]);
  reprise.cli("draft", "--campaign", "Paris");
  await open(page, reprise, "Paris");
  await page.locator("#q-draft").fill("");
  await page.getByRole("button", { name: "Open in Gmail" }).click();
  await expect(page.locator("#progress")).toHaveText("Write or draft a message first.");
  expect(reprise.handedOver()).toBe("");
});

test("sending opens Gmail with the edited draft", async ({ page, reprise }) => {
  reprise.campaign("Paris", ["Ada"]);
  reprise.cli("draft", "--campaign", "Paris");
  await open(page, reprise, "Paris");
  await page.locator("#q-draft").fill("Hi Ada, the slides are attached.");
  await page.getByRole("button", { name: "Open in Gmail" }).click();
  await expect(page.locator("#progress")).toContainText("Opened in Gmail");
  await expect.poll(() => reprise.handedOver()).toContain("open https://mail.google.com/"); // opened in the background
  expect(decodeURIComponent(reprise.handedOver())).toContain("the slides are attached");
});

test("the queue layout and its setting stay in step", async ({ page, reprise }) => {
  reprise.campaign("Paris", ["Ada"]);
  reprise.cli("draft", "--campaign", "Paris");
  await open(page, reprise, "Paris");
  await page.locator("[data-layout=cards]").click();
  await page.getByRole("button", { name: "Edit", exact: true }).click();
  await expect(page.locator("#q-draft")).toBeFocused();
  await page.getByRole("link", { name: "Settings" }).click();
  await expect(page.locator("#s-layout")).toHaveValue("list");
  await page.locator("#s-layout").selectOption("cards");
  await page.reload();
  await page.getByRole("link", { name: "Queue" }).click();
  await expect(page.locator("[data-layout=cards]")).toHaveAttribute("aria-pressed", "true");
});

test("a draft written elsewhere appears without a reload, and never under your typing", async ({ page, reprise }) => {
  reprise.campaign("Paris", ["Ada", "Alan"]);
  reprise.cli("draft", "--campaign", "Paris", "1");
  await open(page, reprise, "Paris");
  await people(page).filter({ hasText: "Ada" }).click();
  await page.locator("#q-draft").fill("Hi Ada, still typing");
  reprise.cli("draft", "--campaign", "Paris", "2"); // another process, like Claude over MCP
  await expect(people(page).filter({ hasText: "Alan" })).toContainText("Drafted", { timeout: 10_000 });
  await expect(page.locator("#q-draft")).toBeFocused();
  await expect(page.locator("#q-draft")).toHaveValue("Hi Ada, still typing");
});

test("an email draft shows who it goes to and who is copied", async ({ page, reprise }) => {
  reprise.campaign("Paris", ["Ada"]);
  const id = reprise.cli("list", "--campaign", "Paris").trim().split(/\s+/)[0] ?? "";
  reprise.cli("edit", id, "--also-to", "zi@example.com", "--cc", "bob@example.com, cy@example.com");
  await open(page, reprise, "Paris");
  await page.locator("#draft-all").click();
  await expect(page.locator("#progress")).toHaveText("Finished: 1 drafted.");
  await expect(page.locator(".envelope").first()).toContainText("To: ada@example.com, zi@example.com");
  await expect(page.locator(".envelope").first()).toContainText("CC: bob@example.com, cy@example.com");
});
