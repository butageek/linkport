import { useEffect, useRef, useState } from "react";

import { api } from "@/lib/api";
import type { Config } from "@/lib/types";

// Shared editor state for pages that mutate the config (Rules, Browsers).
// Every mutation autosaves: `mutate` applies the change and PUTs the whole
// config in one step, so the disk never waits for a separate Save click.
// Settings keeps its own explicit save flow.
export function useConfigEditor() {
  const [config, setConfig] = useState<Config | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [warnings, setWarnings] = useState<string[]>([]);
  // Flips true for a couple of seconds after a successful autosave so pages
  // can show an obvious "Saved" confirmation.
  const [justSaved, setJustSaved] = useState(false);
  const savedTimer = useRef<number | null>(null);

  // Latest config incl. not-yet-persisted mutations (setConfig alone lags
  // one render, which loses rapid consecutive mutations).
  const configRef = useRef<Config | null>(null);
  // Monotonic mutation sequence; only the newest PUT may touch state.
  const seq = useRef(0);
  // Serialized save queue: at most one PUT in flight. Rapid mutations
  // coalesce — each pump iteration flushes the latest configRef.current.
  // Waiters resolve once a PUT covering their seq has persisted (or a
  // superseding PUT has, when one was queued behind the failed/stale one).
  const saveQueue = useRef<{ seq: number; resolve: () => void }[]>([]);
  const pumping = useRef(false);

  useEffect(() => {
    return () => {
      if (savedTimer.current !== null) {
        window.clearTimeout(savedTimer.current);
      }
    };
  }, []);

  function updateConfig(c: Config | null) {
    configRef.current = c;
    setConfig(c);
  }

  function flashSaved() {
    if (savedTimer.current !== null) {
      window.clearTimeout(savedTimer.current);
    }
    setJustSaved(true);
    savedTimer.current = window.setTimeout(() => {
      savedTimer.current = null;
      setJustSaved(false);
    }, 2000);
  }

  function resolveUpTo(upTo: number) {
    const remaining: typeof saveQueue.current = [];
    for (const waiter of saveQueue.current) {
      if (waiter.seq <= upTo) waiter.resolve();
      else remaining.push(waiter);
    }
    saveQueue.current = remaining;
  }

  async function pumpSaves() {
    if (pumping.current) return;
    pumping.current = true;
    try {
      while (saveQueue.current.length > 0) {
        const target = configRef.current;
        if (!target) {
          for (const waiter of saveQueue.current.splice(0)) waiter.resolve();
          break;
        }
        const targetSeq = seq.current;
        try {
          const res = await api.saveConfig(target);
          if (targetSeq === seq.current) {
            updateConfig(res.config ?? target); // server may amend default_browser
            setWarnings(res.warnings);
            flashSaved();
          }
          resolveUpTo(targetSeq);
        } catch (e) {
          if (targetSeq !== seq.current) {
            // Superseded by a newer mutation: loop flushes the latest
            // configRef.current; waiters resolve once that persists.
            continue;
          }
          setError(e instanceof Error ? e.message : String(e));
          try {
            const disk = await api.getConfig(); // resync: disk is the truth
            if (seq.current === targetSeq) updateConfig(disk);
          } catch {
            /* portal unreachable; the error above already says so */
          }
          resolveUpTo(targetSeq);
        }
      }
    } finally {
      pumping.current = false;
      if (saveQueue.current.length === 0) {
        setBusy(false);
      } else {
        void pumpSaves();
      }
    }
  }

  function mutate(fn: (c: Config) => void) {
    const base = configRef.current;
    if (!base) return Promise.resolve();
    const next = structuredClone(base);
    fn(next);
    const mySeq = ++seq.current;
    updateConfig(next);
    setWarnings([]);
    setBusy(true);
    setError(null);
    return new Promise<void>((resolve) => {
      saveQueue.current.push({ seq: mySeq, resolve });
      void pumpSaves();
    });
  }

  return {
    config,
    setConfig: updateConfig,
    busy,
    error,
    setError,
    warnings,
    mutate,
    justSaved,
  };
}
