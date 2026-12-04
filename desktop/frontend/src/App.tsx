import { useState } from "react";
import { ArrowDown, ArrowUp, ChevronDown, Power } from "lucide-react";
import { locations } from "./data";

export default function App() {
  const [on, setOn] = useState(false);
  const [location, setLocation] = useState(locations[0]);

  return (
    <main className="vpn-app">
      <header className="app-header">
        <span className="brand">
          MorphNet<span>.</span>
        </span>
        <span className="demo-label">Demo</span>
      </header>

      <section className="connection" aria-label="Connection">
        <button
          className={`power-button ${on ? "on" : ""}`}
          type="button"
          aria-label="VPN connection"
          aria-pressed={on}
          onClick={() => setOn(!on)}
        >
          <Power size={30} strokeWidth={1.6} aria-hidden="true" />
        </button>
        <p className="status" role="status">
          {on ? "On" : "Off"}
        </p>
      </section>

      <div className="location">
        <label htmlFor="location">Location</label>
        <div className="select-wrap">
          <select
            id="location"
            value={location}
            onChange={(event) => {
              setLocation(event.target.value);
              setOn(false);
            }}
          >
            {locations.map((item) => (
              <option key={item}>{item}</option>
            ))}
          </select>
          <ChevronDown size={14} aria-hidden="true" />
        </div>
      </div>

      <section className="traffic" aria-label="Simulated traffic">
        <div>
          <h2>
            <ArrowDown size={13} aria-hidden="true" />
            Download
          </h2>
          <p aria-label="Download speed">
            <span>{on ? "42.6" : "0.00"}</span>
            <small>Mbps</small>
          </p>
        </div>
        <div>
          <h2>
            <ArrowUp size={13} aria-hidden="true" />
            Upload
          </h2>
          <p aria-label="Upload speed">
            <span>{on ? "12.8" : "0.00"}</span>
            <small>Mbps</small>
          </p>
        </div>
      </section>
      <footer>UI demo · No VPN protection</footer>
    </main>
  );
}
