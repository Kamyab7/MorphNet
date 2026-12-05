import { useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties, type KeyboardEvent } from "react";
import { createPortal } from "react-dom";
import { Check, ChevronDown } from "lucide-react";
import type { SavedConfig } from "./backend";
import { flag } from "./locations";

type Props = {
  profiles: SavedConfig[];
  value: string;
  disabled: boolean;
  onChange: (id: string) => void;
};

export default function ConfigPicker({ profiles, value, disabled, onChange }: Props) {
  const [open, setOpen] = useState(false);
  const [highlighted, setHighlighted] = useState(0);
  const [position, setPosition] = useState<CSSProperties>();
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const search = useRef({ text: "", time: 0 });
  const menuID = useId();
  const selected = profiles.find(p => p.id === value);
  const expanded = open && !disabled;

  function show() {
    setHighlighted(Math.max(0, profiles.findIndex(p => p.id === value)));
    setOpen(true);
    search.current = { text: "", time: 0 };
  }

  function choose(index: number) {
    const profile = profiles[index];
    setOpen(false);
    if (profile && profile.id !== value) onChange(profile.id);
  }

  useEffect(() => {
    if (disabled) setOpen(false);
  }, [disabled]);

  useLayoutEffect(() => {
    if (!expanded) return;
    function place() {
      const rect = trigger.current!.getBoundingClientRect();
      const below = window.innerHeight - rect.bottom;
      const above = rect.top;
      const upwards = below < 180 && above > below;
      setPosition({
        left: rect.left,
        width: rect.width,
        maxHeight: Math.min(196, Math.max(50, (upwards ? above : below) - 18)),
        ...(upwards ? { bottom: window.innerHeight - rect.top + 6 } : { top: rect.bottom + 6 }),
      });
    }
    place();
    window.addEventListener("resize", place);
    window.addEventListener("scroll", place, true);
    return () => {
      window.removeEventListener("resize", place);
      window.removeEventListener("scroll", place, true);
    };
  }, [expanded]);

  useEffect(() => {
    if (!expanded) return;
    function outside(event: PointerEvent) {
      const target = event.target as Node;
      if (!trigger.current?.contains(target) && !menu.current?.contains(target)) setOpen(false);
    }
    document.addEventListener("pointerdown", outside);
    return () => document.removeEventListener("pointerdown", outside);
  }, [expanded]);

  useEffect(() => {
    if (expanded) menu.current?.children[highlighted]?.scrollIntoView({ block: "nearest" });
  }, [expanded, highlighted, position]);

  function keyDown(event: KeyboardEvent<HTMLButtonElement>) {
    if (event.key === "Tab") { setOpen(false); return; }
    if (event.key === "Escape") {
      if (expanded) { event.preventDefault(); event.stopPropagation(); setOpen(false); }
      return;
    }
    if (["ArrowDown", "ArrowUp", "Home", "End", "Enter", " "].includes(event.key)) {
      event.preventDefault();
      if (!expanded) { show(); return; }
      if (event.key === "Enter" || event.key === " ") { choose(highlighted); return; }
      if (event.key === "Home") setHighlighted(0);
      else if (event.key === "End") setHighlighted(profiles.length - 1);
      else setHighlighted(index => (index + (event.key === "ArrowDown" ? 1 : -1) + profiles.length) % profiles.length);
      return;
    }
    if (event.key.length === 1 && !event.ctrlKey && !event.metaKey && !event.altKey) {
      event.preventDefault();
      if (!expanded) show();
      const now = performance.now();
      const text = (now - search.current.time < 700 ? search.current.text : "") + event.key.toLocaleLowerCase();
      search.current = { text, time: now };
      const index = profiles.findIndex(p => p.name.toLocaleLowerCase().startsWith(text));
      if (index >= 0) setHighlighted(index);
    }
  }

  return <>
    <button ref={trigger} id="saved-config" type="button" className="config-picker" role="combobox"
      aria-label="Config" aria-haspopup="listbox" aria-expanded={expanded} aria-controls={menuID}
      aria-activedescendant={expanded ? `${menuID}-${highlighted}` : undefined}
      disabled={disabled} onKeyDown={keyDown} onBlur={() => setOpen(false)}
      onClick={() => expanded ? setOpen(false) : show()}>
      <span className="config-picker-name">{selected ? `${flag(selected.country)} ${selected.name}` : "Choose config"}</span>
      <ChevronDown size={14} className={expanded ? "expanded" : ""} aria-hidden="true" />
    </button>
    {expanded && position && createPortal(
      <div ref={menu} id={menuID} role="listbox" aria-label="Saved configs" className="config-menu" style={position}
        onMouseDown={event => event.preventDefault()}>
        {profiles.map((profile, index) => <div key={profile.id} id={`${menuID}-${index}`}
          role="option" aria-selected={profile.id === value}
          className={`config-option ${index === highlighted ? "highlighted" : ""}`}
          onPointerMove={() => setHighlighted(index)} onClick={() => choose(index)}>
          <span className="config-picker-name">{flag(profile.country)} {profile.name}</span>
          {profile.id === value && <Check size={14} aria-hidden="true" />}
        </div>)}
      </div>, document.body,
    )}
  </>;
}
