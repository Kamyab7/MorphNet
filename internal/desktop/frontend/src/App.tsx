import { useEffect, useRef, useState } from "react";
import { ArrowDown, ArrowUp, Power } from "lucide-react";
import {
  call,
  disconnected,
  initializeBackend,
  nativeAvailable,
  type State,
} from "./backend";

const labels = {
  disconnected: "Disconnected",
  connecting: "Connecting…",
  connected: "Connected to server",
  error: "Connection error",
};

export default function App() {
  const [state, setState] = useState<State>(disconnected);
  const [connection, setConnection] = useState("");
  const [native, setNative] = useState(nativeAvailable);
  const request = useRef(0);
  const sample = useRef({ time: performance.now(), up: 0, down: 0 });
  const [rates, setRates] = useState({ up: 0, down: 0 });
  useEffect(() => {
    const now = performance.now();
    const seconds = (now - sample.current.time) / 1000;
    const { uploadedBytes: up, downloadedBytes: down } = state.traffic;
    setRates({
      up: state.routing === "active" && seconds > 0 ? Math.max(0, up - sample.current.up) * 8 / seconds / 1e6 : 0,
      down: state.routing === "active" && seconds > 0 ? Math.max(0, down - sample.current.down) * 8 / seconds / 1e6 : 0,
    });
    sample.current = { time: now, up, down };
  }, [state]);
  useEffect(() => {
    let mounted = true;
    const refresh = async () => {
      const available = nativeAvailable();
      setNative(available);
      if (!available) return;
      const version = request.current;
      try {
        const next = await call("Status");
        if (mounted && version === request.current) setState(next);
      } catch {
        if (mounted && version === request.current)
          setState({
            ...disconnected,
            phase: "error",
            message: "Desktop service is unavailable",
          });
      }
    };
    void initializeBackend().then(() => {
      if (mounted) void refresh();
    });
    const timer = setInterval(() => void refresh(), 1000);
    return () => {
      mounted = false;
      clearInterval(timer);
    };
  }, []);

  const active = state.phase === "connected" || state.phase === "connecting";
  async function toggle() {
    const version = ++request.current;
    const disconnect = active;
    setState(
      disconnect ? disconnected : { ...disconnected, phase: "connecting" },
    );
    try {
      const next = await call(
        disconnect ? "Disconnect" : "Connect",
        ...(disconnect ? [] : [connection.trim()]),
      );
      if (version === request.current) setState(next);
    } catch {
      if (version === request.current)
        setState({
          ...disconnected,
          phase: "error",
          message: "Desktop connection failed; try again",
        });
    }
  }

  return (
    <main className="vpn-app">
      <header className="app-header">
        <span className="brand">
          MorphNet<span>.</span>
        </span>
        <span className="mode-label">
          {native ? "Control client" : "Browser preview"}
        </span>
      </header>
      <section className="connection" aria-label="Server connection">
        <button
          className={`power-button ${state.routing === "active" ? "on" : ""}`}
          type="button"
          aria-label={active ? "Disconnect from server" : "Connect to server"}
          aria-pressed={active}
          disabled={!native || (!active && !connection.trim())}
          onClick={() => void toggle()}
        >
          <Power size={28} strokeWidth={1.6} aria-hidden="true" />
        </button>
        <p className="status" role="status">
          {labels[state.phase]}
        </p>
        <p
          className={`connection-message ${state.phase === "error" || state.routing === "error" ? "error" : ""}`}
          aria-live="polite"
          role={state.phase === "error" ? "alert" : undefined}
        >
          {!native
            ? "Open the desktop app to connect."
            : state.message || "Control connection only. No VPN protection."}
        </p>
      </section>
      <div className="server-input">
        <label htmlFor="connection-string">Connection string</label>
        <input
          id="connection-string"
          type="password"
          placeholder="Paste morphnet://…"
          value={connection}
          onChange={(event) => setConnection(event.target.value)}
          disabled={active}
          autoComplete="off"
          spellCheck={false}
          maxLength={4096}
        />
        <p className="server-address" title={state.endpoint}>
          {state.endpoint || "No server imported"}
        </p>
      </div>
      <section className="traffic" aria-label="VPN traffic">
        <div>
          <h2>
            <ArrowDown size={13} aria-hidden="true" />
            Download
          </h2>
          <p aria-label="Download speed">
            <span>{rates.down.toFixed(2)}</span>
            <small>Mbps</small>
          </p>
        </div>
        <div>
          <h2>
            <ArrowUp size={13} aria-hidden="true" />
            Upload
          </h2>
          <p aria-label="Upload speed">
            <span>{rates.up.toFixed(2)}</span>
            <small>Mbps</small>
          </p>
        </div>
      </section>
      <footer>{state.routing === "active"
        ? "Transport ready · IPv4 routed · IPv6 blocked"
        : "No device routing · No traffic protection"}</footer>
    </main>
  );
}
