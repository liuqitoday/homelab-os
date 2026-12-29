import type { ClientDevice, ClientRate } from "../../types/network.ts";
import { fmtTime, fmtMbps } from "../../lib/format.ts";

export type RateSource = "recent" | "openClash";
export type ClientSort = "traffic" | "rate" | "name" | "rxMbps" | "txMbps";

export function formatClientRate(value?: number) {
  return value != null && value > 0 && value < 0.0001 ? "<0.1 Kbps" : fmtMbps(value);
}

export function rateWindow(rate?: ClientRate) {
  return rate ? fmtTime(rate.start, false) + "–" + fmtTime(rate.end, false) : "—";
}

export function clientRate(c: ClientDevice, source: RateSource) {
  if (!c.rates) return c.online ? c : undefined;
  if (source === "openClash" && !c.online) return undefined;
  return c.rates[source];
}

export function compareClients(a: ClientDevice, b: ClientDevice, sort: ClientSort, ascending: boolean, source: RateSource) {
  if (a.online !== b.online) return a.online ? -1 : 1;
  const direction = ascending ? 1 : -1;
  if (sort === "name") return direction * (a.alias || a.name).localeCompare(b.alias || b.name, "zh-CN");
  function score(c: ClientDevice) {
    if (sort === "traffic") {
      return c.totalRxGb == null && c.totalTxGb == null ? undefined : (c.totalRxGb ?? 0) + (c.totalTxGb ?? 0);
    }
    const r = clientRate(c, source);
    if (sort === "txMbps" || sort === "rxMbps") return r?.[sort];
    return r?.rxMbps == null || r.txMbps == null ? undefined : r.rxMbps + r.txMbps;
  }
  const x = score(a), y = score(b);
  if (x == null || y == null) return Number(x == null) - Number(y == null);
  return direction * (x - y);
}
