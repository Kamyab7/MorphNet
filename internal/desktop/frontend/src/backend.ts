export type State = {
  phase: "disconnected" | "connecting" | "connected" | "error";
  routing: "inactive" | "connecting" | "active" | "error";
  tunnel: "inactive" | "connecting" | "ready" | "error";
  endpoint: string;
  serverName: string;
  message: string;
  protocols: string[];
  traffic: { uploadedBytes: number; downloadedBytes: number };
};

declare global {
  interface Window {
    wails?: {
      Call: { ByName: (name: string, ...args: unknown[]) => Promise<unknown> };
    };
  }
}

const service = "github.com/Kamyab7/MorphNet/internal/desktop.Service";
let bridge: NonNullable<Window["wails"]>["Call"] | undefined;
export const nativeAvailable = () =>
  typeof (bridge || window.wails?.Call)?.ByName === "function";

// Wails serves this module from its asset server. Vite's browser preview returns
// HTML at that path, so it must not import or simulate the native runtime.
export async function initializeBackend(): Promise<void> {
  if (nativeAvailable()) return;
  try {
    const url = "/wails/runtime.js";
    const response = await fetch(url, { method: "HEAD" });
    if (
      !response.ok ||
      !response.headers.get("content-type")?.includes("javascript")
    )
      return;
    const runtime = await import(/* @vite-ignore */ url);
    bridge = runtime.Call;
  } catch {
    /* The browser preview remains usable without native networking. */
  }
}
export function call(
  method: "Status" | "Connect" | "Disconnect",
  ...args: unknown[]
): Promise<State> {
  if (!nativeAvailable())
    return Promise.reject(new Error("Native desktop required"));
  return (bridge || window.wails!.Call).ByName(`${service}.${method}`, ...args) as Promise<State>;
}
export type SavedConfig = { id: string; name: string; country: string; connection: string; endpoint: string };
export type Configs = { profiles: SavedConfig[]; selected: string };
export function configCall(method: "Configs" | "SaveConfig" | "DetectConfig" | "SelectConfig" | "DeleteConfig", ...args: string[]): Promise<Configs> {
  if (!nativeAvailable()) return Promise.reject(new Error("Native desktop required"));
  return (bridge || window.wails!.Call).ByName(`${service}.${method}`, ...args) as Promise<Configs>;
}
export const disconnected: State = {
  routing: "inactive",
  phase: "disconnected",
  tunnel: "inactive",
  endpoint: "",
  serverName: "",
  message: "",
  protocols: [],
  traffic: { uploadedBytes: 0, downloadedBytes: 0 },
};
