import { test, expect, type Page } from "@playwright/test";

async function mockNative(page: Page) {
  await page.addInitScript(() => {
    const off = {
      phase: "disconnected",
      tunnel: "inactive",
      routing: "inactive",
      endpoint: "",
      serverName: "",
      message: "",
      protocols: [],
      traffic: { uploadedBytes: 0, downloadedBytes: 0 },
    };
    let state = { ...off };
    let generation = 0;
    const app = window as unknown as {
      wails: {
        Call: {
          ByName: (name: string, ...args: string[]) => Promise<typeof off>;
        };
      };
      loseConnection: () => void;
      loseTransport: () => void;
      loseRouting: () => void;
    };
    app.loseConnection = () => {
      state = {
        ...off,
        phase: "error",
        message: "cannot reach the control server",
      };
    };
    app.loseRouting = () => {
      state = { ...state, routing: "error", message: "Device routing stopped; reconnect after checking the uplink and helper" };
    };
    app.loseTransport = () => {
      state = {
        ...state,
        tunnel: "error",
        message: "Raw transport lost; server remains connected",
      };
    };
    app.wails = {
      Call: {
        ByName: async (name, ...args) => {
          if (
            !name.startsWith(
              "github.com/Kamyab7/MorphNet/internal/desktop.Service.",
            )
          )
            throw new Error("Wrong binding name");
          if (name.endsWith(".Status")) {
            if (state.routing === "active") state = { ...state, traffic: { uploadedBytes: state.traffic.uploadedBytes + 1000000, downloadedBytes: state.traffic.downloadedBytes + 2000000 } };
            return { ...state };
          }
          if (name.endsWith(".Disconnect")) {
            generation++;
            state = { ...off };
            return state;
          }
          if (name.endsWith(".Connect")) {
            const attempt = ++generation;
            state = { ...off, phase: "connecting" };
            await new Promise((resolve) => setTimeout(resolve, 300));
            if (attempt !== generation) return { ...state };
            state =
              args[0] === "morphnet://invalid"
                ? {
                    ...off,
                    phase: "error",
                    message: "invalid connection string or unsupported version",
                  }
                : {
                    ...off,
                    phase: "connected",
                    endpoint: "vpn.example.com:8443",
                    serverName: "My server",
                    message: "No VPN protocol configured",
                  };
            if (args[0] === "morphnet://morphweft")
              state = {
                ...state,
                tunnel: "ready",
                message: "Raw transport ready · No device routing",
              };
            if (args[0] === "morphnet://routed") state = { ...state, tunnel: "ready", routing: "active", message: "Device routing active · IPv6 blocked" };
            if (args[0] === "morphnet://routing-failure") state = { ...state, tunnel: "ready", routing: "error", message: "Linux routing setup failed; check helper service" };
            return { ...state };
          }
          throw new Error("Unknown binding");
        },
      },
    };
  });
}

test("browser preview requires the desktop instead of simulating a connection", async ({
  page,
}) => {
  await page.goto("/");
  await expect(page.getByText("Browser preview")).toBeVisible();
  await expect(
    page.getByText("Open the desktop app to connect."),
  ).toBeVisible();
  await page.getByLabel("Connection string").fill("morphnet://test");
  await expect(
    page.getByRole("button", { name: "Connect to server" }),
  ).toBeDisabled();
  await expect(page.getByLabel("Download speed")).toHaveText("0.00Mbps");
});

test("native import, connection and disconnect preserve zero VPN traffic", async ({
  page,
}) => {
  await mockNative(page);
  await page.goto("/");
  await page.getByLabel("Connection string").fill("morphnet://test");
  await page.getByRole("button", { name: "Connect to server" }).click();
  await expect(page.getByRole("status")).toHaveText("Connecting…");
  await expect(page.getByRole("status")).toHaveText("Connected to server");
  await expect(page.getByText("No VPN protocol configured")).toBeVisible();
  await expect(page.getByText("vpn.example.com:8443")).toBeVisible();
  await expect(page.getByLabel("Download speed")).toHaveText("0.00Mbps");
  await expect(page.getByLabel("Upload speed")).toHaveText("0.00Mbps");
  await page.getByRole("button", { name: "Disconnect from server" }).click();
  await expect(page.getByRole("status")).toHaveText("Disconnected");
  await expect(page.getByLabel("Connection string")).toBeEnabled();
  await page.reload();
  await expect(page.getByLabel("Connection string")).toHaveValue("");
});

test("bad strings show a safe error and can be retried", async ({ page }) => {
  await mockNative(page);
  await page.goto("/");
  await page.getByLabel("Connection string").fill("morphnet://invalid");
  await page.getByRole("button", { name: "Connect to server" }).click();
  await expect(page.getByRole("alert")).toContainText(
    "invalid connection string",
  );
  await page.getByLabel("Connection string").fill("morphnet://test");
  await page.getByRole("button", { name: "Connect to server" }).click();
  await expect(page.getByRole("status")).toHaveText("Connected to server");
});

test("pending connection is cancellable and lost server sessions clear connected state", async ({
  page,
}) => {
  await mockNative(page);
  await page.goto("/");
  await page.getByLabel("Connection string").fill("morphnet://test");
  await page.getByRole("button", { name: "Connect to server" }).click();
  await page.getByRole("button", { name: "Disconnect from server" }).click();
  await expect(page.getByRole("status")).toHaveText("Disconnected");
  await page.waitForTimeout(500);
  await expect(page.getByRole("status")).toHaveText("Disconnected");
  await page.getByRole("button", { name: "Connect to server" }).click();
  await expect(page.getByRole("status")).toHaveText("Connected to server");
  await page.evaluate(() =>
    (window as unknown as { loseConnection: () => void }).loseConnection(),
  );
  await expect(page.getByRole("status")).toHaveText("Connection error");
  await expect(page.getByRole("alert")).toContainText("cannot reach");
});

for (const size of [
  { width: 360, height: 500 },
  { width: 320, height: 480 },
]) {
  test(`compact layout and keyboard access at ${size.width} × ${size.height}`, async ({
    page,
  }) => {
    await mockNative(page);
    await page.setViewportSize(size);
    await page.emulateMedia({ reducedMotion: "reduce" });
    const errors: string[] = [];
    page.on("pageerror", (error) => errors.push(error.message));
    await page.goto("/");
    await page.evaluate(() => document.fonts.ready);
    await page.getByLabel("Connection string").fill("morphnet://test");
    await page.getByRole("button", { name: "Connect to server" }).focus();
    await page.keyboard.press("Space");
    await expect(page.getByRole("status")).toHaveText("Connected to server");
    expect(
      await page.evaluate(
        () =>
          document.documentElement.scrollWidth <= innerWidth &&
          document.documentElement.scrollHeight <= innerHeight,
      ),
    ).toBe(true);
    await expect(
      page.getByText("No device routing · No traffic protection"),
    ).toBeInViewport();
    expect(errors).toEqual([]);
  });
}

test("raw transport readiness and failure do not imply device routing", async ({
  page,
}) => {
  await mockNative(page);
  await page.goto("/");
  await page.getByLabel("Connection string").fill("morphnet://morphweft");
  await page.getByRole("button", { name: "Connect to server" }).click();
  await expect(page.getByRole("status")).toHaveText("Connected to server");
  await expect(
    page.getByText("Raw transport ready · No device routing"),
  ).toBeVisible();
  await page.evaluate(() =>
    (window as unknown as { loseTransport: () => void }).loseTransport(),
  );
  await expect(
    page.getByText("Raw transport lost; server remains connected"),
  ).toBeVisible();
  await expect(page.getByRole("status")).toHaveText("Connected to server");
  await expect(
    page.getByText("No device routing · No traffic protection"),
  ).toBeVisible();
});


test("routing activation enables power indicator and real payload rates; helper loss clears it", async ({ page }) => {
  await mockNative(page);
  await page.goto("/");
  await page.getByLabel("Connection string").fill("morphnet://routed");
  await page.getByRole("button", { name: "Connect to server" }).click();
  await expect(page.getByRole("status")).toHaveText("Connected to server");
  await expect(page.getByText("Device routing active · IPv6 blocked")).toBeVisible();
  await expect(page.getByText("Transport ready · IPv4 routed · IPv6 blocked")).toBeVisible();
  await expect(page.getByRole("button", { name: "Disconnect from server" })).toHaveClass(/\bon\b/);
  await expect(page.getByLabel("Download speed")).not.toHaveText("0.00Mbps");
  await expect(page.getByLabel("Upload speed")).not.toHaveText("0.00Mbps");
  await page.evaluate(() => (window as unknown as { loseRouting: () => void }).loseRouting());
  await expect(page.getByText("No device routing · No traffic protection")).toBeVisible();
  await expect(page.getByRole("button", { name: "Disconnect from server" })).not.toHaveClass(/\bon\b/);
  await expect(page.getByLabel("Download speed")).toHaveText("0.00Mbps");
  await expect(page.getByRole("status")).toHaveText("Connected to server");
});

test("routing setup failure never displays VPN success", async ({ page }) => {
  await mockNative(page);
  await page.goto("/");
  await page.getByLabel("Connection string").fill("morphnet://routing-failure");
  await page.getByRole("button", { name: "Connect to server" }).click();
  await expect(page.getByText("Linux routing setup failed; check helper service")).toBeVisible();
  await expect(page.getByText("No device routing · No traffic protection")).toBeVisible();
  await expect(page.getByRole("button", { name: "Disconnect from server" })).not.toHaveClass(/\bon\b/);
  await expect(page.getByLabel("Upload speed")).toHaveText("0.00Mbps");
});
