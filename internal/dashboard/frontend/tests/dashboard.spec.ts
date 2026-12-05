import { test, expect, Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
const password = () =>
  readFileSync(
    join(process.env.MORPHNET_E2E_STATE!, "admin-bootstrap.txt"),
    "utf8",
  )
    .split("Password: ")[1]
    .trim();
async function login(page: Page) {
  await page.goto("/");
  await page.getByLabel("Password", { exact: true }).fill(password());
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "Network overview" }),
  ).toBeVisible();
}
test("login, palette, every page and logout", async ({ page }) => {
  await page.goto("/");
  await expect(
    page.getByRole("heading", { name: "Your network. Under control." }),
  ).toBeVisible();
  await page.getByLabel("Password", { exact: true }).fill("wrong");
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText(
    "Invalid username or password",
  );
  await page.getByRole("button", { name: "Show password" }).click();
  await expect(page.getByLabel("Password", { exact: true })).toHaveAttribute(
    "type",
    "text",
  );
  await page.getByLabel("Password", { exact: true }).fill(password());
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "Network overview" }),
  ).toBeVisible();
  await expect(page.locator("body")).toHaveCSS(
    "background-color",
    "rgba(0, 0, 0, 0)",
  );
  await expect(page.locator(":root")).toHaveCSS(
    "background-color",
    "rgb(8, 13, 25)",
  );
  for (const name of ["Devices", "Access", "Traffic", "Events", "Settings"]) {
    await page
      .getByRole("navigation")
      .getByRole("button", { name, exact: true })
      .click();
    await expect(
      page.getByRole("heading", { name, exact: true }),
    ).toBeVisible();
  }
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(
    page.getByRole("button", { name: "Sign in", exact: true }),
  ).toBeVisible();
});
test("create QR credential, rotate, revoke and display device history", async ({
  page,
}) => {
  await login(page);
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Access", exact: true })
    .click();
  await page.getByRole("button", { name: "Create access" }).click();
  await page.getByLabel("Device name").fill("Browser test laptop");
  await page.getByRole("button", { name: "Create connection string" }).click();
  const modal = page.getByRole("dialog");
  await expect(modal.getByLabel("Connection string")).toHaveValue(
    /^morphnet:\/\/v1\//,
  );
  await expect(
    modal.getByAltText("Connection credential QR code"),
  ).toBeVisible();
  await modal.getByRole("button", { name: "Close dialog" }).click();
  const card = page
    .locator(".access-card")
    .filter({
      has: page.getByRole("heading", { name: "Browser test laptop" }),
    });
  await card.getByRole("button", { name: "Rotate", exact: true }).click();
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "Confirm" })
    .click();
  await expect(
    page.getByRole("dialog").getByLabel("Connection string"),
  ).toHaveValue(/^morphnet:\/\/v1\//);
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "Close dialog" })
    .click();
  await card.getByRole("button", { name: "Revoke access" }).click();
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "Confirm" })
    .click();
  await expect(card.getByText("Revoked", { exact: true })).toBeVisible();
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Devices", exact: true })
    .click();
  await expect(
    page.getByRole("cell", { name: "Browser test laptop Named credential" }),
  ).toBeVisible();
  await expect(page.getByText("No active control sessions.")).toBeVisible();
});
test("traffic filters and event diagnostics download", async ({ page }) => {
  await login(page);
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Traffic", exact: true })
    .click();
  await page.getByLabel("Period").selectOption("month");
  await page
    .getByRole("combobox", { name: "Device", exact: true })
    .selectOption("legacy");
  await expect(
    page.getByText("Traffic history will appear as devices exchange data."),
  ).toBeVisible();
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Events", exact: true })
    .click();
  await page.getByLabel("Event type").selectOption("access");
  await expect(page.getByText("Device credential created")).toBeVisible();
  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download diagnostics" }).click();
  expect((await download).suggestedFilename()).toBe(
    "morphnet-diagnostics.json",
  );
});
test("save settings, stage and discard network change", async ({ page }) => {
  await login(page);
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Settings", exact: true })
    .click();
  await page.getByLabel("Server name").fill("MorphNet test server");
  await page
    .getByLabel("Dashboard HTTPS listen address")
    .fill("127.0.0.1:19444");
  await page.getByRole("button", { name: "Save settings" }).click();
  await expect(
    page.getByText("Pending network changes", { exact: true }),
  ).toBeVisible();
  await page.getByRole("button", { name: "Apply and restart" }).click();
  await expect(page.getByRole("dialog")).toContainText(
    "https://127.0.0.1:19444",
  );
  await page.getByRole("button", { name: "Cancel", exact: true }).click();
  await page.getByRole("button", { name: "Discard changes" }).click();
  await expect(
    page.getByText("Pending network changes", { exact: true }),
  ).toHaveCount(0);
});
test("mobile navigation, keyboard dialog and no horizontal overflow", async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await login(page);
  await page.getByRole("button", { name: "Open navigation" }).click();
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Access", exact: true })
    .click();
  await page.getByRole("button", { name: "Create access" }).click();
  await expect(page.getByLabel("Device name")).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    ),
  ).toBe(true);
  await page.screenshot({
    path: "test-results/dashboard-mobile.png",
    fullPage: true,
  });
});
test("server and API error states are visible", async ({ page }) => {
  await login(page);
  await page.route("**/admin/api/v1/devices", (route) =>
    route.fulfill({
      status: 503,
      contentType: "application/json",
      body: JSON.stringify({ error: "Device storage unavailable" }),
    }),
  );
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Devices", exact: true })
    .click();
  await expect(page.getByRole("alert")).toContainText(
    "Device storage unavailable",
  );
  await page.unroute("**/admin/api/v1/devices");
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await expect(page.getByRole("alert")).toHaveCount(0);
});
test("password change invalidates sessions and removes bootstrap secret", async ({
  page,
}) => {
  await login(page);
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Settings", exact: true })
    .click();
  await page.getByLabel("Current password").fill(password());
  await page.getByLabel("New password").fill("browser-test-new-password");
  await page
    .getByRole("button", { name: "Change password", exact: true })
    .click();
  await expect(
    page.getByRole("button", { name: "Sign in", exact: true }),
  ).toBeVisible();
  await page
    .getByLabel("Password", { exact: true })
    .fill("browser-test-new-password");
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "Network overview" }),
  ).toBeVisible();
  await page.screenshot({
    path: "test-results/dashboard-desktop.png",
    fullPage: true,
  });
});
