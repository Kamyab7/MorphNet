import React, {
  FormEvent,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import { createRoot } from "react-dom/client";
import {
  Activity,
  ArrowDown,
  ArrowUp,
  Check,
  ChevronRight,
  Clipboard,
  Download,
  Eye,
  EyeOff,
  KeyRound,
  LayoutDashboard,
  LogOut,
  Menu,
  Monitor,
  Plus,
  RefreshCw,
  Settings as SettingsIcon,
  ShieldCheck,
  Terminal,
  Wifi,
  X,
} from "lucide-react";
import "./styles.css";

type Network = {
  listen: string;
  advertise: string;
  udpListen: string;
  udpAdvertise: string;
  dashboardListen: string;
  egress: string;
  routing: boolean;
};
type Settings = {
  name: string;
  network: Network;
  pending: Network | null;
  applying: boolean;
  minuteDays: number;
  dailyDays: number;
  eventDays: number;
};
type Device = {
  id: string;
  name: string;
  legacy: boolean;
  revoked: boolean;
  expiresAt: string | null;
  createdAt: string;
  upload: number;
  download: number;
  lastSeen: string | null;
};
type Connection = {
  id: string;
  deviceId: string;
  startedAt: string;
  endedAt: string | null;
  lastSeen: string;
  ipv4: string;
  ipv6: string;
  ready: boolean;
  upload: number;
  download: number;
};
type Devices = {
  devices: Device[];
  connections: Connection[];
  history: Connection[];
};
type Overview = {
  name: string;
  version: string;
  uptime: number;
  control: boolean;
  transport: boolean;
  routing: boolean;
  activeTunnels: number;
  controlSessions: number;
  upload: number;
  download: number;
  uploadRate: number;
  downloadRate: number;
  sampledAt: string;
  collectionError: boolean;
};
type Event = {
  id: number;
  at: string;
  kind: string;
  message: string;
  deviceId: string;
};
type Bucket = { at: string; upload: number; download: number };
type Credential = { device: Device; connectionString: string; qr: string };
const pages = [
  ["Overview", LayoutDashboard],
  ["Devices", Monitor],
  ["Access", KeyRound],
  ["Traffic", Activity],
  ["Events", Terminal],
  ["Settings", SettingsIcon],
] as const;
const bytes = (v: number) => {
  if (!v) return "0 B";
  const n = Math.min(4, Math.floor(Math.log(Math.max(1, v)) / Math.log(1024)));
  return `${(v / 1024 ** n).toLocaleString(undefined, { maximumFractionDigits: n ? 1 : 0 })} ${["B", "KB", "MB", "GB", "TB"][n]}`;
};
const date = (v: string | null) => (v ? new Date(v).toLocaleString() : "Never");
const duration = (v: number) =>
  v >= 86400
    ? `${Math.floor(v / 86400)}d ${Math.floor((v % 86400) / 3600)}h`
    : v >= 3600
      ? `${Math.floor(v / 3600)}h ${Math.floor((v % 3600) / 60)}m`
      : `${Math.floor(v / 60)}m`;
function Brand() {
  return (
    <div className="brand">
      <img src="/shield.png" alt="" />
      <span>
        MorphNet<span className="violet">.</span>
      </span>
    </div>
  );
}
function Badge({
  children,
  tone = "muted",
}: {
  children: React.ReactNode;
  tone?: string;
}) {
  return (
    <span className={`badge ${tone}`}>
      <i />
      {children}
    </span>
  );
}
function App() {
  const [csrf, setCSRF] = useState<string | null>(null),
    [checking, setChecking] = useState(true),
    [page, setPage] = useState("Overview"),
    [mobile, setMobile] = useState(false),
    [error, setError] = useState(""),
    [notice, setNotice] = useState(""),
    [busy, setBusy] = useState(false);
  const [overview, setOverview] = useState<Overview | null>(null),
    [devices, setDevices] = useState<Devices>({
      devices: [],
      connections: [],
      history: [],
    }),
    [events, setEvents] = useState<Event[]>([]),
    [settings, setSettings] = useState<Settings | null>(null),
    [buckets, setBuckets] = useState<Bucket[]>([]),
    [period, setPeriod] = useState("day"),
    [deviceFilter, setDeviceFilter] = useState(""),
    [kind, setKind] = useState(""),
    [credential, setCredential] = useState<Credential | null>(null),
    [create, setCreate] = useState(false),
    [confirm, setConfirm] = useState<{
      title: string;
      description: string;
      action: () => Promise<void>;
    } | null>(null);
  const [username, setUsername] = useState("admin"),
    [password, setPassword] = useState(""),
    [visible, setVisible] = useState(false),
    [deviceName, setDeviceName] = useState(""),
    [expiry, setExpiry] = useState(""),
    [currentPassword, setCurrentPassword] = useState(""),
    [newPassword, setNewPassword] = useState("");
  const csrfRef = useRef(csrf);
  csrfRef.current = csrf;
  const api = useCallback(
    async <T,>(path: string, method = "GET", body?: unknown): Promise<T> => {
      const response = await fetch("/admin/api/v1/" + path, {
        method,
        headers: {
          "Content-Type": "application/json",
          ...(csrfRef.current ? { "X-CSRF-Token": csrfRef.current } : {}),
        },
        body: body === undefined ? undefined : JSON.stringify(body),
      });
      const result = await response.json();
      if (!response.ok) {
        if (response.status === 401) setCSRF(null);
        throw Error(result.error || "Request failed");
      }
      return result as T;
    },
    [],
  );
  useEffect(() => {
    api<{ csrf: string }>("session")
      .then((v) => setCSRF(v.csrf))
      .catch(() => {})
      .finally(() => setChecking(false));
  }, [api]);
  const refresh = useCallback(async () => {
    if (!csrf) return;
    const o = await api<Overview>("overview");
    setOverview(o);
    if (["Devices", "Access", "Traffic"].includes(page))
      setDevices(await api<Devices>("devices"));
    if (page === "Events")
      setEvents(
        (await api<Event[]>(
          "events" + (kind ? "?kind=" + encodeURIComponent(kind) : ""),
        )) || [],
      );
    if (page === "Traffic") {
      const t = await api<{ buckets: Bucket[] }>(
        "traffic?period=" +
          period +
          "&deviceId=" +
          encodeURIComponent(deviceFilter),
      );
      setBuckets(t.buckets || []);
    }
  }, [api, csrf, page, kind, period, deviceFilter]);
  useEffect(() => {
    if (!csrf) return;
    let active = true;
    const load = () =>
      refresh().catch((e) => {
        if (active) setError(e.message);
      });
    void load();
    const timer = setInterval(load, 5000);
    return () => {
      active = false;
      clearInterval(timer);
    };
  }, [csrf, refresh]);
  useEffect(() => {
    if (csrf && page === "Settings")
      api<Settings>("settings")
        .then(setSettings)
        .catch((e) => setError(e.message));
  }, [csrf, page, api]);
  useEffect(() => {
    if (!credential && !create && !confirm) return;
    const close = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !busy) {
        setCredential(null);
        setCreate(false);
        setConfirm(null);
      }
    };
    document.addEventListener("keydown", close);
    return () => document.removeEventListener("keydown", close);
  }, [credential, create, confirm, busy]);
  const act = async (action: () => Promise<void>) => {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await action();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const login = (e: FormEvent) => {
    e.preventDefault();
    void act(async () => {
      const v = await api<{ csrf: string }>("login", "POST", {
        username,
        password,
      });
      setCSRF(v.csrf);
      setPage("Overview");
      setPassword("");
    });
  };
  const revoke = (d: Device) =>
    setConfirm({
      title: d.legacy ? "Disable legacy shared access?" : `Revoke ${d.name}?`,
      description:
        "All sessions using this credential will disconnect and cannot reconnect. Existing connection strings will stop working.",
      action: async () => {
        await api(`devices/${d.id}/revoke`, "POST");
        setConfirm(null);
        await refresh();
        setNotice("Access revoked.");
      },
    });
  const rotate = (d: Device) =>
    setConfirm({
      title: `Rotate ${d.name}?`,
      description:
        "Current sessions will disconnect. Replace the old connection string with the new one on the client.",
      action: async () => {
        const v = await api<Credential>(`devices/${d.id}/rotate`, "POST");
        setConfirm(null);
        setCredential(v);
        await refresh();
      },
    });
  const download = async () => {
    const data = await api<unknown>("diagnostics");
    const url = URL.createObjectURL(
      new Blob([JSON.stringify(data, null, 2)], { type: "application/json" }),
    );
    const a = document.createElement("a");
    a.href = url;
    a.download = "morphnet-diagnostics.json";
    a.click();
    URL.revokeObjectURL(url);
  };
  if (checking)
    return (
      <div className="loading">
        <Brand />
        <p>Connecting to server…</p>
      </div>
    );
  if (!csrf)
    return (
      <main className="login-screen">
        <div className="login-card">
          <Brand />
          <div className="eyebrow">SERVER CONSOLE</div>
          <h1>
            Your network.
            <br />
            Under control.
          </h1>
          <p className="subtle">Sign in to manage your MorphNet server.</p>
          {error && (
            <div role="alert" className="alert error">
              {error}
            </div>
          )}
          {notice && (
            <div role="status" className="alert">
              {notice}
            </div>
          )}
          <form onSubmit={login}>
            <label>
              Username
              <input
                autoComplete="username"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                required
              />
            </label>
            <label>
              Password
              <div className="password-field">
                <input
                  type={visible ? "text" : "password"}
                  autoComplete="current-password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  required
                />
                <button
                  type="button"
                  className="icon"
                  aria-label={visible ? "Hide password" : "Show password"}
                  onClick={() => setVisible(!visible)}
                >
                  {visible ? <EyeOff size={17} /> : <Eye size={17} />}
                </button>
              </div>
            </label>
            <button className="primary wide" disabled={busy}>
              {busy ? (
                "Signing in…"
              ) : (
                <>
                  Sign in <ChevronRight size={17} />
                </>
              )}
            </button>
          </form>
          <p className="login-help">
            Use the administrator password printed by the server installer. Lost
            access? Run the password reset command on your server.
          </p>
        </div>
        <div className="login-footer">
          <ShieldCheck size={14} /> Private server administration
        </div>
      </main>
    );
  return (
    <div className="app-shell">
      <aside className={mobile ? "sidebar open" : "sidebar"}>
        <Brand />
        <span className="eyebrow">SERVER CONSOLE</span>
        <nav aria-label="Main navigation">
          {pages.map(([name, Icon]) => (
            <button
              key={name}
              className={name === page ? "nav-item active" : "nav-item"}
              aria-current={page === name ? "page" : undefined}
              onClick={() => {
                setPage(name);
                setMobile(false);
                setError("");
                setNotice("");
              }}
            >
              <Icon size={18} />
              {name}
              {name === page && <span className="nav-dot" />}
            </button>
          ))}
        </nav>
        <div className="sidebar-bottom">
          <Badge tone="success">Server connected</Badge>
          <p>{overview?.version || "MorphNet"}</p>
          <button
            className="nav-item"
            disabled={busy}
            onClick={() =>
              void act(async () => {
                await api("logout", "POST");
                setCSRF(null);
              })
            }
          >
            <LogOut size={17} />
            Sign out
          </button>
        </div>
      </aside>
      {mobile && (
        <button
          className="nav-scrim"
          aria-label="Close navigation"
          onClick={() => setMobile(false)}
        />
      )}
      <main className="main">
        <header className="topbar">
          <div className="breadcrumb">
            <button
              className="icon mobile-menu"
              aria-label="Open navigation"
              onClick={() => setMobile(true)}
            >
              <Menu size={21} />
            </button>
            <span>Server console</span>
            <ChevronRight size={14} />
            <strong>{page}</strong>
          </div>
          <div className="admin">
            <span className="avatar">A</span>admin
          </div>
        </header>
        <div className="content">
          <div className="page-heading">
            <div>
              <div className="eyebrow">MORPHNET SERVER</div>
              <h1>{page === "Overview" ? "Network overview" : page}</h1>
              <p className="subtle">
                {
                  {
                    Overview:
                      "A live view of your server and connected tunnels.",
                    Devices:
                      "Connections and activity across your device credentials.",
                    Access: "Create and manage private connection credentials.",
                    Traffic:
                      "Tunnel payload usage, measured from the client’s perspective.",
                    Events: "Connection activity and changes to your server.",
                    Settings:
                      "Configure your server and administrator account.",
                  }[page]
                }
              </p>
            </div>
            {page === "Access" ? (
              <button className="primary" onClick={() => setCreate(true)}>
                <Plus size={16} />
                Create access
              </button>
            ) : (
              <button
                className="secondary"
                disabled={busy}
                onClick={() =>
                  void act(async () => {
                    await refresh();
                    if (page === "Settings")
                      setSettings(await api<Settings>("settings"));
                  })
                }
              >
                <RefreshCw size={15} />
                Refresh
              </button>
            )}
          </div>
          {error && (
            <div className="alert error" role="alert">
              {error}
              <button
                className="icon"
                aria-label="Dismiss error"
                onClick={() => setError("")}
              >
                <X size={15} />
              </button>
            </div>
          )}
          {notice && (
            <div className="alert" role="status">
              {notice}
            </div>
          )}
          {overview &&
            (overview.collectionError ||
              Date.now() - new Date(overview.sampledAt).getTime() > 20000) && (
              <div className="alert warning" role="status">
                Traffic collection is delayed. Values may be stale; last
                successful sample: {date(overview.sampledAt)}.
              </div>
            )}
          {page === "Overview" &&
            (!overview ? (
              <Empty text="Loading server status…" />
            ) : (
              <>
                <div className="hero-panel">
                  <div>
                    <Badge tone={overview.routing ? "success" : "warning"}>
                      {overview.routing ? "Routing ready" : "Transport only"}
                    </Badge>
                    <h2>{overview.name}</h2>
                    <p>
                      Server readiness is shown below. Client internet access
                      depends on its routing and network.
                    </p>
                  </div>
                  <div className="hero-icon">
                    <ShieldCheck size={47} />
                  </div>
                </div>
                <div className="metrics">
                  <Metric
                    title="Active tunnels"
                    value={String(overview.activeTunnels)}
                    hint={`${overview.controlSessions} control sessions`}
                    icon={<Wifi size={19} />}
                  />
                  <Metric
                    title="Upload"
                    value={bytes(overview.uploadRate) + "/s"}
                    hint={`${bytes(overview.upload)} total`}
                    icon={<ArrowUp size={19} />}
                  />
                  <Metric
                    title="Download"
                    value={bytes(overview.downloadRate) + "/s"}
                    hint={`${bytes(overview.download)} total`}
                    icon={<ArrowDown size={19} />}
                  />
                  <Metric
                    title="Uptime"
                    value={duration(overview.uptime)}
                    hint={overview.version}
                    icon={<Activity size={19} />}
                  />
                </div>
                <section className="panel">
                  <div className="panel-heading">
                    <h2>Service health</h2>
                    <span className="subtle">Live status</span>
                  </div>
                  <div className="health-grid">
                    {[
                      [
                        "Control service",
                        overview.control,
                        "Authenticated client coordination",
                      ],
                      [
                        "MorphWeft UDP",
                        overview.transport,
                        "Encrypted tunnel transport",
                      ],
                      [
                        "IPv4 routing / NAT",
                        overview.routing,
                        "Server egress configuration",
                      ],
                    ].map(([title, ok, description]) => (
                      <div className="health" key={String(title)}>
                        <Badge tone={ok ? "success" : "warning"}>
                          {ok ? "Ready" : "Unavailable"}
                        </Badge>
                        <h3>{title}</h3>
                        <p>{description}</p>
                      </div>
                    ))}
                  </div>
                </section>
                <div className="info-note">
                  <ShieldCheck size={17} />
                  <span>
                    Credentials and administrator access are separate. Manage
                    device invitations in Access.
                  </span>
                </div>
              </>
            ))}
          {page === "Devices" && (
            <>
              <section className="panel">
                <div className="panel-heading">
                  <h2>
                    Device credentials{" "}
                    <span className="count">{devices.devices.length}</span>
                  </h2>
                  <Badge>
                    {devices.connections.filter((c) => c.ready).length} tunnels
                    online
                  </Badge>
                </div>
                <div className="table-scroll">
                  <table>
                    <thead>
                      <tr>
                        <th>Device</th>
                        <th>Status</th>
                        <th>Last activity</th>
                        <th>Upload / Download</th>
                        <th>Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {devices.devices.map((d) => (
                        <tr key={d.id}>
                          <td>
                            <strong>{d.name}</strong>
                            <small>
                              {d.legacy
                                ? "Shared credential"
                                : "Named credential"}
                            </small>
                          </td>
                          <td>
                            <DeviceBadge
                              device={d}
                              connections={devices.connections}
                            />
                          </td>
                          <td>{date(d.lastSeen)}</td>
                          <td className="numeric">
                            {bytes(d.upload)} / {bytes(d.download)}
                          </td>
                          <td>
                            <button
                              className="danger-text"
                              disabled={busy || d.revoked}
                              onClick={() => revoke(d)}
                            >
                              Revoke
                            </button>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                  {!devices.devices.length && (
                    <Empty text="No device credentials yet. Create one in Access." />
                  )}
                </div>
              </section>
              <section className="panel">
                <div className="panel-heading">
                  <h2>Active control sessions</h2>
                  <span className="subtle">
                    Simultaneous sessions appear separately
                  </span>
                </div>
                <div className="table-scroll">
                  <table>
                    <thead>
                      <tr>
                        <th>Device / Session</th>
                        <th>Tunnel</th>
                        <th>VPN address</th>
                        <th>Connected</th>
                        <th>Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {devices.connections.map((c) => (
                        <tr key={c.id}>
                          <td>
                            <strong>
                              {devices.devices.find((d) => d.id === c.deviceId)
                                ?.name || c.deviceId}
                            </strong>
                            <small className="mono">{c.id.slice(0, 12)}</small>
                          </td>
                          <td>
                            <Badge tone={c.ready ? "success" : "warning"}>
                              {c.ready ? "Established" : "Waiting"}
                            </Badge>
                          </td>
                          <td className="mono">
                            {c.ipv4 || "Not assigned"}
                            <small>{c.ipv6}</small>
                          </td>
                          <td>{date(c.startedAt)}</td>
                          <td>
                            <button
                              disabled={busy}
                              className="danger-text"
                              onClick={() =>
                                setConfirm({
                                  title: "Disconnect this session?",
                                  description:
                                    "The client may reconnect using its existing credential. Revoke access to prevent reconnection.",
                                  action: async () => {
                                    await api(
                                      `connections/${c.id}/disconnect`,
                                      "POST",
                                    );
                                    setConfirm(null);
                                    await refresh();
                                  },
                                })
                              }
                            >
                              Disconnect
                            </button>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                  {!devices.connections.length && (
                    <Empty text="No active control sessions." />
                  )}
                </div>
              </section>
              <section className="panel">
                <div className="panel-heading">
                  <h2>Recent connections</h2>
                  <span className="subtle">Last 100 sessions</span>
                </div>
                <div className="table-scroll">
                  <table>
                    <thead>
                      <tr>
                        <th>Device</th>
                        <th>Connected</th>
                        <th>Disconnected</th>
                        <th>Upload / Download</th>
                      </tr>
                    </thead>
                    <tbody>
                      {devices.history.map((c) => (
                        <tr key={c.id}>
                          <td>
                            {devices.devices.find((d) => d.id === c.deviceId)
                              ?.name || c.deviceId}
                          </td>
                          <td>{date(c.startedAt)}</td>
                          <td>{date(c.endedAt)}</td>
                          <td>
                            {bytes(c.upload)} / {bytes(c.download)}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                  {!devices.history.length && (
                    <Empty text="Connection history will appear here." />
                  )}
                </div>
              </section>
            </>
          )}
          {page === "Access" && (
            <>
              <div className="info-note">
                <KeyRound size={18} />
                <span>
                  Each named credential can be shared across sessions. It
                  identifies access, not physical hardware. Connection strings
                  are shown once when created or rotated.
                </span>
              </div>
              <div className="access-grid">
                {devices.devices.map((d) => (
                  <section className="panel access-card" key={d.id}>
                    <div className="access-card-top">
                      <div className="credential-icon">
                        <KeyRound size={21} />
                      </div>
                      <DeviceBadge
                        device={d}
                        connections={devices.connections}
                      />
                    </div>
                    <h2>{d.name}</h2>
                    <p>
                      {d.legacy
                        ? "Preserved from your existing installation. Create individual credentials before disabling shared access."
                        : "Private connection credential with independent revocation."}
                    </p>
                    <dl>
                      <div>
                        <dt>Created</dt>
                        <dd>{date(d.createdAt)}</dd>
                      </div>
                      <div>
                        <dt>Expires</dt>
                        <dd>{d.expiresAt ? date(d.expiresAt) : "No expiry"}</dd>
                      </div>
                    </dl>
                    <div className="card-actions">
                      {!d.legacy && (
                        <button
                          className="secondary"
                          disabled={
                            busy ||
                            (!!d.expiresAt &&
                              Date.parse(d.expiresAt) <= Date.now())
                          }
                          onClick={() => rotate(d)}
                        >
                          <RefreshCw size={14} />
                          Rotate
                        </button>
                      )}
                      <button
                        className="danger-text"
                        disabled={busy || d.revoked}
                        onClick={() => revoke(d)}
                      >
                        {d.legacy ? "Disable shared access" : "Revoke access"}
                      </button>
                    </div>
                  </section>
                ))}
              </div>
              {!devices.devices.length && (
                <Empty text="Create your first device credential to get started." />
              )}
            </>
          )}
          {page === "Traffic" && (
            <>
              <div className="filters">
                <label>
                  Period
                  <select
                    value={period}
                    onChange={(e) => setPeriod(e.target.value)}
                  >
                    {[
                      ["hour", "Last hour"],
                      ["day", "Last 24 hours"],
                      ["week", "Last 7 days"],
                      ["month", "Last 30 days"],
                    ].map(([v, l]) => (
                      <option key={v} value={v}>
                        {l}
                      </option>
                    ))}
                  </select>
                </label>
                <label>
                  Device
                  <select
                    aria-label="Device"
                    value={deviceFilter}
                    onChange={(e) => setDeviceFilter(e.target.value)}
                  >
                    <option value="">All devices</option>
                    {devices.devices.map((d) => (
                      <option key={d.id} value={d.id}>
                        {d.name}
                      </option>
                    ))}
                  </select>
                </label>
              </div>
              <div className="metrics two">
                <Metric
                  title="Uploaded in period"
                  value={bytes(buckets.reduce((v, b) => v + b.upload, 0))}
                  hint="Client → internet"
                  icon={<ArrowUp size={19} />}
                />
                <Metric
                  title="Downloaded in period"
                  value={bytes(buckets.reduce((v, b) => v + b.download, 0))}
                  hint="Internet → client"
                  icon={<ArrowDown size={19} />}
                />
              </div>
              <section className="panel">
                <div className="panel-heading">
                  <h2>Traffic history</h2>
                  <div className="legend">
                    <span className="cyan">● Upload</span>
                    <span className="violet">● Download</span>
                  </div>
                </div>
                <Chart buckets={buckets} period={period} />
              </section>
              <p className="subtle">
                Payload bytes exclude control traffic and encryption overhead.
                Missing samples indicate unavailable history.
              </p>
            </>
          )}
          {page === "Events" && (
            <>
              <div className="filters">
                <label>
                  Event type
                  <select
                    value={kind}
                    onChange={(e) => setKind(e.target.value)}
                  >
                    <option value="">All events</option>
                    {[
                      "connection",
                      "authentication",
                      "access",
                      "routing",
                      "admin",
                      "server",
                    ].map((k) => (
                      <option key={k}>{k}</option>
                    ))}
                  </select>
                </label>
                <button
                  className="secondary"
                  disabled={busy}
                  onClick={() => void act(download)}
                >
                  <Download size={15} />
                  Download diagnostics
                </button>
              </div>
              <section className="panel">
                <div className="panel-heading">
                  <h2>Recent events</h2>
                  <span className="subtle">Latest 200 · secrets excluded</span>
                </div>
                <div className="event-list">
                  {events.map((e) => (
                    <article className="event" key={e.id}>
                      <span
                        className={`event-marker ${e.kind === "authentication" ? "violet" : ""}`}
                      >
                        <Activity size={16} />
                      </span>
                      <div>
                        <strong>{e.message}</strong>
                        <div>
                          <Badge>{e.kind}</Badge>
                          {e.deviceId && (
                            <span className="mono subtle">{e.deviceId}</span>
                          )}
                        </div>
                      </div>
                      <time>{date(e.at)}</time>
                    </article>
                  ))}
                  {!events.length && (
                    <Empty text="No events match this filter." />
                  )}
                </div>
              </section>
            </>
          )}
          {page === "Settings" &&
            (settings ? (
              <>
                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    void act(async () => {
                      const v = await api<Settings>(
                        "settings",
                        "PUT",
                        settings,
                      );
                      setSettings(v);
                      setNotice(
                        v.pending
                          ? "Settings saved. Network changes are pending until you apply and restart."
                          : "Settings saved.",
                      );
                    });
                  }}
                >
                  <section className="panel form-panel">
                    <div className="panel-heading">
                      <h2>Server identity</h2>
                    </div>
                    <label>
                      Server name
                      <input
                        value={settings.name}
                        maxLength={128}
                        required
                        onChange={(e) =>
                          setSettings({ ...settings, name: e.target.value })
                        }
                      />
                    </label>
                  </section>
                  <section className="panel form-panel">
                    <div className="panel-heading">
                      <h2>Network configuration</h2>
                      <Badge tone="warning">Restart required</Badge>
                    </div>
                    <p className="subtle">
                      Changes disconnect clients when applied. Local validation
                      cannot verify provider firewalls. Allow the new ports
                      before restarting.
                    </p>
                    <div className="form-grid">
                      {(
                        [
                          ["listen", "VPN HTTPS listen address"],
                          ["advertise", "Advertised VPN endpoint"],
                          ["udpListen", "UDP listen address"],
                          ["udpAdvertise", "Advertised UDP endpoint"],
                          ["dashboardListen", "Dashboard HTTPS listen address"],
                          ["egress", "Internet egress interface"],
                        ] as const
                      ).map(([field, label]) => (
                        <label key={field}>
                          {label}
                          <input
                            required={
                              field !== "egress" || settings.network.routing
                            }
                            value={settings.network[field]}
                            onChange={(e) =>
                              setSettings({
                                ...settings,
                                network: {
                                  ...settings.network,
                                  [field]: e.target.value,
                                },
                              })
                            }
                          />
                        </label>
                      ))}
                    </div>
                    <label className="checkbox">
                      <input
                        type="checkbox"
                        checked={settings.network.routing}
                        onChange={(e) =>
                          setSettings({
                            ...settings,
                            network: {
                              ...settings.network,
                              routing: e.target.checked,
                            },
                          })
                        }
                      />
                      Enable IPv4 routing / NAT
                    </label>
                  </section>
                  <section className="panel form-panel">
                    <div className="panel-heading">
                      <h2>History retention</h2>
                    </div>
                    <div className="form-grid">
                      {(
                        [
                          ["minuteDays", "Minute-level traffic (days)", 365],
                          ["dailyDays", "Daily traffic (days)", 3650],
                          ["eventDays", "Events and connections (days)", 365],
                        ] as const
                      ).map(([field, label, max]) => (
                        <label key={field}>
                          {label}
                          <input
                            type="number"
                            min="1"
                            max={max}
                            required
                            value={settings[field]}
                            onChange={(e) =>
                              setSettings({
                                ...settings,
                                [field]: Number(e.target.value),
                              })
                            }
                          />
                        </label>
                      ))}
                    </div>
                    <p className="subtle">
                      Lifetime byte totals are preserved when old history is
                      removed.
                    </p>
                  </section>
                  <div className="save-row">
                    <button className="primary" disabled={busy}>
                      <Check size={16} />
                      Save settings
                    </button>
                  </div>
                </form>
                {settings.pending && (
                  <section className="panel pending">
                    <Badge tone="warning">Pending network changes</Badge>
                    <h2>Ready to apply</h2>
                    <p>
                      Clients will disconnect. The dashboard will move to{" "}
                      <strong className="mono">
                        {dashboardURL(settings.pending)}
                      </strong>
                      . Your browser may need to trust its certificate again.
                    </p>
                    <p className="subtle">
                      A startup failure restores the previous configuration.
                      Provider firewall reachability cannot be checked locally.
                    </p>
                    <div className="card-actions">
                      <button
                        className="primary"
                        disabled={busy}
                        onClick={() =>
                          setConfirm({
                            title: "Apply network changes and restart?",
                            description: `All VPN sessions will disconnect. Reopen the dashboard at ${dashboardURL(settings.pending!)}. Ensure your provider firewall allows the new ports.`,
                            action: async () => {
                              await api("settings/apply", "POST");
                              setConfirm(null);
                              setNotice(
                                `Server restarting. Open ${dashboardURL(settings.pending!)} after a few seconds. If startup fails, the previous settings will be restored.`,
                              );
                            },
                          })
                        }
                      >
                        Apply and restart
                      </button>
                      <button
                        className="secondary"
                        disabled={busy}
                        onClick={() =>
                          void act(async () =>
                            setSettings(
                              await api<Settings>("settings/discard", "POST"),
                            ),
                          )
                        }
                      >
                        Discard changes
                      </button>
                    </div>
                  </section>
                )}
                <section className="panel form-panel">
                  <div className="panel-heading">
                    <h2>Administrator password</h2>
                    <KeyRound size={18} />
                  </div>
                  <p className="subtle">
                    Changing the password signs out all administrator sessions.
                  </p>
                  <form
                    onSubmit={(e) => {
                      e.preventDefault();
                      void act(async () => {
                        await api("password", "POST", {
                          current: currentPassword,
                          password: newPassword,
                        });
                        setCSRF(null);
                        setCurrentPassword("");
                        setNewPassword("");
                        setNotice(
                          "Password changed. Sign in with your new password.",
                        );
                      });
                    }}
                  >
                    <div className="form-grid">
                      <label>
                        Current password
                        <input
                          type="password"
                          autoComplete="current-password"
                          value={currentPassword}
                          required
                          onChange={(e) => setCurrentPassword(e.target.value)}
                        />
                      </label>
                      <label>
                        New password
                        <input
                          type="password"
                          autoComplete="new-password"
                          minLength={12}
                          maxLength={72}
                          value={newPassword}
                          required
                          onChange={(e) => setNewPassword(e.target.value)}
                        />
                      </label>
                      <small className="subtle">Use 12–72 bytes.</small>
                    </div>
                    <button className="secondary" disabled={busy}>
                      Change password
                    </button>
                  </form>
                </section>
              </>
            ) : (
              <Empty text="Loading settings…" />
            ))}
          <footer>
            Self-hosted. Privately connected.
            <span>MorphNet server console</span>
          </footer>
        </div>
      </main>
      {create && (
        <Modal title="Create device access" close={() => setCreate(false)}>
          <p className="subtle">
            Create a private connection string for a named device.
          </p>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              void act(async () => {
                const v = await api<Credential>("devices", "POST", {
                  name: deviceName,
                  expiresAt: expiry ? new Date(expiry).toISOString() : null,
                });
                setCredential(v);
                setCreate(false);
                setDeviceName("");
                setExpiry("");
                await refresh();
              });
            }}
          >
            <label>
              Device name
              <input
                autoFocus
                value={deviceName}
                maxLength={128}
                required
                placeholder="e.g. Personal laptop"
                onChange={(e) => setDeviceName(e.target.value)}
              />
            </label>
            <label>
              Expiry <span className="subtle">Optional</span>
              <input
                type="datetime-local"
                value={expiry}
                onChange={(e) => setExpiry(e.target.value)}
              />
            </label>
            <button className="primary wide" disabled={busy}>
              Create connection string
            </button>
          </form>
          {error && (
            <p role="alert" className="error-text">
              {error}
            </p>
          )}
        </Modal>
      )}
      {credential && (
        <Modal
          title={`${credential.device.name} access`}
          close={() => setCredential(null)}
        >
          <div className="alert warning">
            Save this connection string now. It cannot be retrieved after
            closing this window.
          </div>
          <img
            className="qr"
            src={credential.qr}
            alt="Connection credential QR code"
          />
          <label>
            Connection string
            <textarea
              className="mono"
              readOnly
              value={credential.connectionString}
              rows={4}
            />
          </label>
          <button
            className="primary wide"
            onClick={() =>
              void act(async () => {
                await navigator.clipboard.writeText(
                  credential.connectionString,
                );
                setNotice("Connection string copied.");
              })
            }
          >
            <Clipboard size={16} />
            Copy connection string
          </button>
          <p className="subtle">
            Import this string into the MorphNet desktop app. Keep it private.
          </p>
          {notice && <p role="status">{notice}</p>}
        </Modal>
      )}
      {confirm && (
        <Modal
          title={confirm.title}
          close={() => {
            if (!busy) setConfirm(null);
          }}
        >
          <p>{confirm.description}</p>
          <div className="card-actions">
            <button
              className="secondary"
              disabled={busy}
              onClick={() => setConfirm(null)}
            >
              Cancel
            </button>
            <button
              className="primary"
              disabled={busy}
              onClick={() => void act(confirm.action)}
            >
              {busy ? "Working…" : "Confirm"}
            </button>
          </div>
          {error && (
            <p className="error-text" role="alert">
              {error}
            </p>
          )}
        </Modal>
      )}
    </div>
  );
}
function dashboardURL(n: Network) {
  const host = n.advertise.replace(/:\d+$/, "");
  const port = n.dashboardListen.match(/:(\d+)$/)?.[1] || "8444";
  return `https://${host}:${port}`;
}
function Metric({
  title,
  value,
  hint,
  icon,
}: {
  title: string;
  value: string;
  hint: string;
  icon: React.ReactNode;
}) {
  return (
    <section className="metric">
      <div>
        <span>{title}</span>
        {icon}
      </div>
      <strong>{value}</strong>
      <small>{hint}</small>
    </section>
  );
}
function Empty({ text }: { text: string }) {
  return (
    <div className="empty">
      <Activity size={27} />
      <p>{text}</p>
    </div>
  );
}
function DeviceBadge({
  device: d,
  connections,
}: {
  device: Device;
  connections: Connection[];
}) {
  const expired = !!d.expiresAt && Date.parse(d.expiresAt) <= Date.now();
  return (
    <Badge
      tone={
        d.revoked
          ? "error"
          : expired
            ? "warning"
            : connections.some((c) => c.deviceId === d.id && c.ready)
              ? "success"
              : "muted"
      }
    >
      {d.revoked
        ? "Revoked"
        : expired
          ? "Expired"
          : connections.some((c) => c.deviceId === d.id && c.ready)
            ? "Online"
            : "Offline"}
    </Badge>
  );
}
function Modal({
  title,
  close,
  children,
}: {
  title: string;
  close: () => void;
  children: React.ReactNode;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dialog = ref.current;
    dialog?.showModal();
    (
      dialog?.querySelector("input, textarea, select") as HTMLElement | null
    )?.focus();
    return () => dialog?.close();
  }, []);
  return (
    <dialog
      ref={ref}
      className="modal"
      aria-label={title}
      onCancel={(e) => {
        e.preventDefault();
        close();
      }}
    >
      <div className="modal-heading">
        <h2>{title}</h2>
        <button className="icon" onClick={close} aria-label="Close dialog">
          <X size={20} />
        </button>
      </div>
      {children}
    </dialog>
  );
}
function Chart({ buckets, period }: { buckets: Bucket[]; period: string }) {
  if (!buckets.length)
    return (
      <Empty text="Traffic history will appear as devices exchange data." />
    );
  const end = Date.now(),
    span =
      { hour: 3600000, day: 86400000, week: 604800000, month: 2592000000 }[
        period
      ] || 86400000,
    start = end - span;
  const points = Array.from({ length: 60 }, (_, i) => ({
    at: start + (i * span) / 60,
    upload: 0,
    download: 0,
    present: false,
  }));
  for (const b of buckets) {
    const i = Math.max(
      0,
      Math.min(59, Math.floor(((Date.parse(b.at) - start) / span) * 60)),
    );
    points[i].upload += b.upload;
    points[i].download += b.download;
    points[i].present = true;
  }
  const max = Math.max(1, ...points.flatMap((p) => [p.upload, p.download]));
  return (
    <div className="chart">
      <div className="chart-axis">
        <span>{bytes(max)}</span>
        <span>{bytes(max / 2)}</span>
        <span>0 B</span>
      </div>
      <svg
        viewBox="0 0 900 240"
        role="img"
        aria-label="Upload and download traffic history"
      >
        <defs>
          <linearGradient id="up" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="#42deff" stopOpacity=".3" />
            <stop offset="100%" stopColor="#42deff" stopOpacity="0" />
          </linearGradient>
          <linearGradient id="down" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="#a78bfa" stopOpacity=".25" />
            <stop offset="100%" stopColor="#a78bfa" stopOpacity="0" />
          </linearGradient>
        </defs>
        {[20, 120, 220].map((y) => (
          <line
            key={y}
            x1="0"
            y1={y}
            x2="900"
            y2={y}
            stroke="#263750"
            strokeDasharray="4 6"
          />
        ))}
        {(["download", "upload"] as const).map((key) => (
          <g key={key}>
            {points.map((p, i) => {
              if (!p.present) return null;
              const h = (p[key] / max) * 195;
              return (
                <rect
                  key={i}
                  x={i * 15 + 1}
                  y={220 - h}
                  width="12"
                  height={Math.max(1, h)}
                  fill={key === "upload" ? "#42deff" : "#a78bfa"}
                  opacity={key === "upload" ? 0.85 : 0.5}
                >
                  <title>
                    {new Date(p.at).toLocaleString()}: {key} {bytes(p[key])}
                  </title>
                </rect>
              );
            })}
          </g>
        ))}
      </svg>
      <div className="chart-labels">
        <span>{new Date(start).toLocaleString()}</span>
        <span>{new Date(end).toLocaleString()}</span>
      </div>
    </div>
  );
}
createRoot(document.getElementById("root")!).render(<App />);
