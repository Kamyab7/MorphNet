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
    type Config = { id: string; name: string; country: string; connection: string; endpoint: string };
    let configs: { profiles: Config[]; selected: string } = JSON.parse(localStorage.getItem("mock-configs") || '{"profiles":[],"selected":""}');
    const save = () => { localStorage.setItem("mock-configs", JSON.stringify(configs)); return structuredClone(configs); };
    let generation = 0;
    const app = window as unknown as {
      wails: {
        Call: {
          ByName: (name: string, ...args: string[]) => Promise<unknown>;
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
          if (name.endsWith(".Configs")) return structuredClone(configs);
          if (name.endsWith(".SaveConfig")) {
            if (!args[1].startsWith("morphnet://v1/")) throw new Error("invalid connection string");
            const old = configs.profiles.find(p => p.connection === args[1]);
            const profile = { id: old?.id || String(configs.profiles.length + 1), name: args[0], country: "", connection: args[1], endpoint: args[0].toLowerCase() + ".example.com:8443" };
            configs.profiles = [...configs.profiles.filter(p => p.id !== profile.id), profile];
            configs.selected = profile.id;
            return save();
          }
          if (name.endsWith(".DetectConfig")) {
            const profile = configs.profiles.find(p => p.id === args[0]);
            if (profile?.name === "Delayed") await new Promise<void>(resolve => {
              (window as unknown as { finishDetection: () => void }).finishDetection = resolve;
            });
            if (profile && configs.profiles.includes(profile)) profile.country = profile.name === "Unknown" ? "" : profile.name === "Frankfurt" ? "DE" : "NL";
            return save();
          }
          if (name.endsWith(".SelectConfig")) { configs.selected = args[0]; return save(); }
          if (name.endsWith(".DeleteConfig")) {
            configs.profiles = configs.profiles.filter(p => p.id !== args[0]);
            configs.selected = configs.profiles[0]?.id || "";
            return save();
          }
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
            const profile = configs.profiles.find(p => p.connection === args[0]);
            if (profile) state = { ...state, endpoint: profile.endpoint };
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
  await expect(page.getByText("Control client", { exact: true })).toHaveCount(0);
  await expect(page.getByText("Control connection only. No VPN protection.", { exact: true })).toHaveCount(0);
  await expect(page.getByText("No device routing · No traffic protection", { exact: true })).toHaveCount(0);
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
      page.getByRole("region", { name: "VPN traffic" }),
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
  ).toHaveCount(0);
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
  await expect(page.getByText("No device routing · No traffic protection")).toHaveCount(0);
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
  await expect(page.getByText("No device routing · No traffic protection")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Disconnect from server" })).not.toHaveClass(/\bon\b/);
  await expect(page.getByLabel("Upload speed")).toHaveText("0.00Mbps");
});


async function saveConfig(page: Page, name: string, first = false) {
  if (first) {
    await page.getByLabel("Connection string", { exact: true }).fill("morphnet://v1/" + name);
    await page.getByRole("button", { name: "Save config", exact: true }).click();
  } else {
    await page.getByRole("button", { name: "Add config" }).click();
    await page.getByLabel("Connection string", { exact: true }).fill("morphnet://v1/" + name);
  }
  await page.getByLabel("Config name").fill(name);
  await page.getByRole("dialog").getByRole("button", { name: "Save config", exact: true }).click();
  await expect(page.getByRole("dialog")).not.toBeVisible();
}

for (const size of [{ width: 360, height: 500 }, { width: 320, height: 480 }]) {
  test(`saved configs persist, show flags and switch connections at ${size.width}`, async ({ page }) => {
    await mockNative(page);
    await page.setViewportSize(size);
    await page.goto("/");
    await saveConfig(page, "Amsterdam", true);
    await expect(page.getByLabel("Config", { exact: true })).toContainText("🇳🇱 Amsterdam");
    await saveConfig(page, "Frankfurt");
    await expect(page.getByLabel("Config", { exact: true })).toContainText("Frankfurt");
    await page.reload();
    await expect(page.getByLabel("Config", { exact: true })).toContainText("Frankfurt");
    await page.getByRole("button", { name: "Connect to server" }).click();
    await expect(page.getByRole("status")).toHaveText("Connected to server");
    await expect(page.getByText("frankfurt.example.com:8443")).toBeVisible();
    await page.getByRole("combobox", { name: "Config", exact: true }).click();
    await page.getByRole("option", { name: "🇳🇱 Amsterdam", exact: true }).click();
    await expect(page.getByRole("status")).toHaveText("Connected to server");
    await expect(page.getByText("amsterdam.example.com:8443")).toBeVisible();
    await expect(page.getByRole("button", { name: "Remove config" })).toBeDisabled();
    await expect(page.getByRole("button", { name: "Add config" })).toBeDisabled();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && document.documentElement.scrollHeight <= innerHeight)).toBe(true);
    await page.getByRole("button", { name: "Disconnect from server" }).click();
    await page.getByRole("button", { name: "Remove config" }).click();
    await expect(page.getByLabel("Config", { exact: true })).toContainText("Frankfurt");
    await page.getByRole("button", { name: "Remove config" }).click();
    await expect(page.getByLabel("Connection string", { exact: true })).toHaveValue("");
    await page.reload();
    await expect(page.getByLabel("Connection string", { exact: true })).toBeVisible();
  });
}

test("saving invalid configs shows an error; cancelling an import keeps the selected config", async ({ page }) => {
  await mockNative(page);
  await page.goto("/");
  await page.getByLabel("Connection string", { exact: true }).fill("morphnet://invalid");
  await page.getByRole("button", { name: "Save config", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Save config", exact: true }).click();
  await expect(page.getByRole("alert")).toHaveText("invalid connection string");
  await page.keyboard.press("Escape");
  await saveConfig(page, "Amsterdam", true);
  await page.getByRole("button", { name: "Add config" }).click();
  await page.getByLabel("Connection string", { exact: true }).fill("morphnet://bad-draft");
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Connect to server" }).click();
  await expect(page.getByText("amsterdam.example.com:8443")).toBeVisible();
});


test("saving closes the dialog before detecting location and persists the returned flag", async ({ page }) => {
  await mockNative(page);
  await page.goto("/");
  await page.getByLabel("Connection string", { exact: true }).fill("morphnet://v1/Delayed");
  await page.getByRole("button", { name: "Save config", exact: true }).click();
  await expect(page.getByLabel("Location", { exact: true })).toHaveCount(0);
  await page.getByLabel("Config name").fill("Delayed");
  await page.getByRole("dialog").getByRole("button", { name: "Save config", exact: true }).click();
  await expect(page.getByRole("dialog")).not.toBeVisible();
  await expect(page.getByLabel("Config", { exact: true })).toContainText("🌐 Delayed");
  await page.evaluate(() => (window as unknown as { finishDetection: () => void }).finishDetection());
  await expect(page.getByLabel("Config", { exact: true })).toContainText("🇳🇱 Delayed");
  await page.reload();
  await expect(page.getByLabel("Config", { exact: true })).toContainText("🇳🇱 Delayed");
  await saveConfig(page, "Unknown");
  await expect(page.getByLabel("Config", { exact: true })).toHaveText("🌐 Unknown");
});


test("config menu supports keyboard selection, escape and outside dismissal", async ({ page }) => {
  await mockNative(page);
  await page.goto("/");
  await saveConfig(page, "Amsterdam", true);
  await saveConfig(page, "Frankfurt");
  const picker = page.getByRole("combobox", { name: "Config", exact: true });
  await picker.focus();
  await page.keyboard.press("ArrowDown");
  await expect(page.getByRole("listbox", { name: "Saved configs" })).toBeVisible();
  await expect(page.getByRole("option", { name: "🇩🇪 Frankfurt", exact: true })).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("Home");
  await page.keyboard.press("Enter");
  await expect(picker).toContainText("Amsterdam");
  await expect(picker).toHaveAttribute("aria-expanded", "false");
  await expect(picker).toBeFocused();
  await picker.press("Space");
  await picker.press("End");
  await picker.press("Escape");
  await expect(picker).toContainText("Amsterdam");
  await expect(page.getByRole("listbox")).toHaveCount(0);
  await picker.click();
  await page.getByText("MorphNet", { exact: false }).click();
  await expect(picker).toHaveAttribute("aria-expanded", "false");
  await picker.focus();
  await picker.press("f");
  await picker.press("Enter");
  await expect(picker).toContainText("Frankfurt");
  await picker.click();
  await picker.press("Tab");
  await expect(page.getByRole("listbox")).toHaveCount(0);
});

for (const size of [{ width: 360, height: 500 }, { width: 320, height: 480 }]) {
  test(`open config menu stays within the window at ${size.width}`, async ({ page }) => {
    await mockNative(page);
    await page.setViewportSize(size);
    await page.goto("/");
    await saveConfig(page, "Amsterdam", true);
    await saveConfig(page, "Frankfurt");
    await page.getByRole("combobox", { name: "Config", exact: true }).click();
    const menu = page.getByRole("listbox", { name: "Saved configs" });
    await expect(menu).toBeVisible();
    const box = (await menu.boundingBox())!;
    expect(box.x).toBeGreaterThanOrEqual(0);
    expect(box.y).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width).toBeLessThanOrEqual(size.width);
    expect(box.y + box.height).toBeLessThanOrEqual(size.height);
    await expect(menu).toHaveCSS("background-color", "rgb(11, 19, 35)");
  });
}
