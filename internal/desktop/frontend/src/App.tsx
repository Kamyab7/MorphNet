import { useEffect, useRef, useState } from "react";
import { ArrowDown, ArrowUp, Plus, Power, Save, Trash2, X, Network, ShieldCheck, ShieldOff } from "lucide-react";
import { flag } from "./locations";
import {
  call,
  configCall,
  type Configs,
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
  const [configs, setConfigs] = useState<Configs>({ profiles: [], selected: "" });
  const [configError, setConfigError] = useState("");
  const [busy, setBusy] = useState(false);
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState("");
  const dialog = useRef<HTMLDialogElement>(null);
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
      if (mounted) {
        void refresh();
        if (nativeAvailable()) void configCall("Configs").then(next => {
          if (!mounted) return;
          setConfigs(next);
          setConnection(next.profiles.find(p => p.id === next.selected)?.connection || "");
        }).catch(() => {
          if (mounted) setConfigError("Could not load saved configs. Try reopening the app.");
        });
      }
    });
    const timer = setInterval(() => void refresh(), 1000);
    return () => {
      mounted = false;
      clearInterval(timer);
    };
  }, []);

  const active = state.phase === "connected" || state.phase === "connecting";
  const selected = configs.profiles.find(p => p.id === configs.selected);
  useEffect(() => {
    if (editing) dialog.current?.showModal();
    else dialog.current?.close();
  }, [editing]);

  async function saveConfig() {
    setBusy(true);
    setConfigError("");
    try {
      const next = await configCall("SaveConfig", name, connection.trim());
      setConfigs(next);
      setConnection(next.profiles.find(p => p.id === next.selected)?.connection || "");
      setEditing(false);
      // Save and close first; merge only the detected flag so a late lookup
      // cannot undo a selection change or restore a removed config.
      const id = next.selected;
      void configCall("DetectConfig", id).then(detected => {
        const country = detected.profiles.find(p => p.id === id)?.country;
        if (!country) return;
        setConfigs(current => ({
          ...current,
          profiles: current.profiles.map(p => p.id === id ? { ...p, country } : p),
        }));
      }).catch(() => { /* The config is already saved; keep its globe icon. */ });
    } catch (error) {
      setConfigError(typeof error === "string" ? error : error instanceof Error ? error.message : "Could not save config.");
    } finally { setBusy(false); }
  }

  async function switchConfig(id: string) {
    setBusy(true);
    setConfigError("");
    const version = ++request.current;
    try {
      const next = await configCall("SelectConfig", id);
      const profile = next.profiles.find(p => p.id === id)!;
      setConfigs(next);
      setConnection(profile.connection);
      if (active && version === request.current) {
        setState({ ...disconnected, phase: "connecting" });
        const result = await call("Connect", profile.connection);
        if (version === request.current) setState(result);
      }
    } catch {
      setConfigError("Could not switch config. Try again.");
    } finally { setBusy(false); }
  }

  async function deleteConfig() {
    setBusy(true);
    setConfigError("");
    try {
      const next = await configCall("DeleteConfig", configs.selected);
      setConfigs(next);
      setConnection(next.profiles.find(p => p.id === next.selected)?.connection || "");
    } catch { setConfigError("Could not remove config. Try again."); }
    finally { setBusy(false); }
  }

  function addConfig() {
    setName("");
    setConfigError("");
    if (selected) setConnection("");
    setEditing(true);
  }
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
    <main className="vpn-app" data-phase={state.phase} data-routing={state.routing}>
      <header className="app-header">
        <span className="brand">
          <span className="brand-mark"><Network size={18} strokeWidth={1.7} aria-hidden="true" /></span>
          MorphNet<span className="brand-dot">.</span>
        </span>
        <span className="mode-label">
          {native ? "Control client" : "Browser preview"}
        </span>
      </header>
      <section className="connection" aria-label="Server connection">
        <div className="power-orbit">
        <button
          className={`power-button ${state.routing === "active" ? "on" : ""}`}
          type="button"
          aria-label={active ? "Disconnect from server" : "Connect to server"}
          aria-pressed={active}
          disabled={!native || (busy && !active) || (!active && !connection.trim())}
          onClick={() => void toggle()}
        >
          <Power size={30} strokeWidth={1.5} aria-hidden="true" />
        </button>
        </div>
        <p className="status" role="status">
          <span className="status-dot" aria-hidden="true" />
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
      <section className="server-input" aria-label="Server configuration">
        {configs.profiles.length > 0 ? <>
          <div className="config-heading">
            <label htmlFor="saved-config">Config <span className="config-count">{configs.profiles.length} saved</span></label>
            <div className="config-actions">
              <button type="button" className="icon-button" aria-label="Add config" title={active ? "Disconnect to add a config" : "Add config"} disabled={active || busy} onClick={addConfig}><Plus size={15} /></button>
              <button type="button" className="icon-button remove-button" aria-label="Remove config" title={active ? "Disconnect to remove this config" : "Remove config"} disabled={active || busy} onClick={() => void deleteConfig()}><Trash2 size={14} /></button>
            </div>
          </div>
          <select id="saved-config" aria-label="Config" value={configs.selected} disabled={busy}
            onChange={event => void switchConfig(event.target.value)}>
            {configs.profiles.map(profile => <option key={profile.id} value={profile.id}>
              {flag(profile.country)} {profile.name}
            </option>)}
          </select>
        </> : <>
          <div className="config-heading"><label htmlFor="connection-string">Connection string</label><span className="config-count">Add your server</span></div>
          <div className="config-row">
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
            <button type="button" className="icon-button import-button" aria-label="Save config" title="Save config" disabled={!native || active || busy || !connection.trim()} onClick={addConfig}><Save size={16} /></button>
          </div>
        </>}
        <p className="server-address" title={state.endpoint || selected?.endpoint}>
          <span className="endpoint-dot" aria-hidden="true" />
          <span>{state.endpoint || selected?.endpoint || "Paste a connection string to get started."}</span>
        </p>
        {configError && !editing && <p className="config-error" role="alert">{configError}</p>}
      </section>
      <dialog ref={dialog} aria-labelledby="config-dialog-title" onCancel={event => {
        if (busy) { event.preventDefault(); return; }
        setEditing(false);
        if (selected) setConnection(selected.connection);
      }} onClose={() => setEditing(false)}>
        {editing && <form onSubmit={event => { event.preventDefault(); void saveConfig(); }}>
          <div className="dialog-heading"><div><span className="eyebrow">YOUR SERVERS</span><h2 id="config-dialog-title">Save config</h2></div><button type="button" className="icon-button" aria-label="Close" disabled={busy} onClick={() => {
            setEditing(false);
            if (selected) setConnection(selected.connection);
          }}><X size={16} /></button></div>
          <p className="dialog-description">Give your server a name. Its location flag is detected after saving.</p>
          <label htmlFor="config-name">Config name <span className="optional-label">Optional</span></label>
          <input id="config-name" value={name} onChange={event => setName(event.target.value)} placeholder="e.g. Amsterdam" maxLength={100} disabled={busy} autoFocus />
          <label htmlFor="config-connection">Connection string</label>
          <input id="config-connection" type="password" value={connection} onChange={event => setConnection(event.target.value)} placeholder="Paste morphnet://…" maxLength={4096} autoComplete="off" spellCheck={false} disabled={busy} required />
          {configError && <p className="config-error" role="alert">{configError}</p>}
          <button className="save-button" type="submit" disabled={busy || !connection.trim()}>{busy ? "Saving…" : "Save config"}</button>
        </form>}
      </dialog>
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
      <footer>
        {state.routing === "active" ? <ShieldCheck size={12} aria-hidden="true" /> : <ShieldOff size={12} aria-hidden="true" />}
        <span>{state.routing === "active"
          ? "Transport ready · IPv4 routed · IPv6 blocked"
          : "No device routing · No traffic protection"}</span>
      </footer>
    </main>
  );
}
