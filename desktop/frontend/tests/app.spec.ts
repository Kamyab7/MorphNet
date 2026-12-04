import { test, expect } from "@playwright/test";

test("power button toggles on and off and resets traffic", async ({ page }) => {
  await page.goto("/");
  const button = page.getByRole("button", { name: "VPN connection" });
  await expect(page.getByRole("status")).toHaveText("Off");
  await expect(button).toHaveAttribute("aria-pressed", "false");
  await button.click();
  await expect(page.getByRole("status")).toHaveText("On");
  await expect(button).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByLabel("Download speed")).toHaveText("42.6Mbps");
  await expect(page.getByLabel("Upload speed")).toHaveText("12.8Mbps");
  await button.click();
  await expect(page.getByRole("status")).toHaveText("Off");
  await expect(page.getByLabel("Download speed")).toHaveText("0.00Mbps");
  await expect(page.getByLabel("Upload speed")).toHaveText("0.00Mbps");
});

test("location selection resets the demo connection and keyboard toggling works", async ({
  page,
}) => {
  await page.goto("/");
  await page.keyboard.press("Tab");
  const button = page.getByRole("button", { name: "VPN connection" });
  await expect(button).toBeFocused();
  await page.keyboard.press("Space");
  await expect(page.getByRole("status")).toHaveText("On");
  await page
    .getByLabel("Location", { exact: true })
    .selectOption("Tokyo, Japan");
  await expect(page.getByLabel("Location", { exact: true })).toHaveValue(
    "Tokyo, Japan",
  );
  await expect(page.getByRole("status")).toHaveText("Off");
});

for (const size of [
  { width: 360, height: 460 },
  { width: 320, height: 420 },
]) {
  test(`compact layout fits ${size.width} × ${size.height}`, async ({
    page,
  }) => {
    await page.setViewportSize(size);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.goto("/");
    await page.evaluate(() => document.fonts.ready);
    expect(
      await page.evaluate(
        () =>
          document.documentElement.scrollWidth <= innerWidth &&
          document.documentElement.scrollHeight <= innerHeight,
      ),
    ).toBe(true);
    await expect(
      page.getByText("UI demo · No VPN protection"),
    ).toBeInViewport();
  });
}
