import { useContext, useEffect, useState } from "react";
import { fetchObservePings, type PingProbeItem } from "../engine/policy6Api";
import { LiveRefresh, pollVisible } from "../engine/visiblePolling";
import type { NetworkSnapshot } from "../types/network";
import { useFreshInterval } from "./useFreshInterval";

type Scope = "overview" | "wan";

export function useLineProbes(scope: Scope, enabled = true) {
  const live = useContext(LiveRefresh) && enabled;
  const [round, setRound] = useState<{ items: PingProbeItem[]; expires: number } | null>(null);
  const fresh = useFreshInterval(round?.expires);
  useEffect(() => {
    if (!live) return;
    let ctl: AbortController | undefined;
    let quickTimer: number | undefined;
    let firstRound = true;
    async function receive() {
      const request = new AbortController();
      ctl = request;
      const items = await fetchObservePings(request.signal, scope === "wan");
      if (request.signal.aborted) return;
      const now = Date.now();
      const expires = Math.min(now, ...(items ?? []).map((p) => p.at ?? now)) + 60_000;
      setRound(items ? { items, expires } : null);
      // The original agent may still be starting its first asynchronous round.
      if (firstRound && scope === "overview" && items?.some((p) => !p.at && p.latencyMs == null && !p.lost)) {
        quickTimer = window.setTimeout(() => void receive(), 3200);
      }
      firstRound = false;
    }
    return pollVisible(receive, () => {
      ctl?.abort();
      setRound(null);
      window.clearTimeout(quickTimer);
    }, 30_000, true);
  }, [live, scope]);
  return live && fresh ? round?.items ?? null : null;
}

export function useWanLatency(snap: NetworkSnapshot) {
  const active = useContext(LiveRefresh) && snap.freshness === "live" && snap.wanOnline === true;
  const monitored = snap.router.lineMonitoring === true;
  const items = useLineProbes("wan", active && monitored);
  const ms = monitored ? items?.find((p) => p.id === "internet" && !p.lost)?.latencyMs
    : snap.router.carrierHopMs ?? snap.router.wan1LatencyMs;
  return active && ms != null && Number.isFinite(ms) && ms >= 0 ? ms : undefined;
}
