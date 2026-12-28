import { useEffect, useState } from "react";
import { httpGet } from "../lib/http.ts";
import { pollVisible } from "./visiblePolling.ts";

export type Rate = { up: number; down: number; at: number };
export type Client = {
  mac: string;
  ip: string;
  hostname: string;
  interface: string;
  band: string;
  wireless: boolean;
  identified: boolean;
  online: boolean | null;
  signal: number | null;
  noise: number | null;
  snr: number | null;
  tx: number | null;
  rx: number | null;
  connectedSec: number | null;
};
export type Device = {
  id: string;
  mac: string;
  ips: string[];
  name: string;
  identified: boolean;
  tx: number;
  rx: number;
  conns: number;
};
export type Link = {
  id: string;
  parent: string;
  name: string;
  kind: string;
  mac?: string;
};
type Health = {
  cpu: number | null;
  memory: number | null;
  load: number | null;
  temperature: number | null;
};
type Radio = {
  interface: string;
  ssid: string;
  bssid: string;
  mode: string;
  band: string;
  channel: number;
  frequencyMHz: number;
  hardwareModes: string;
  txPowerDbm: number | null;
  noiseFloorDbm: number | null;
  maxRateMbps: number | null;
  clients: number | null;
};
export type AccessPoint = {
  at: number;
  address: string;
  hostname: string;
  model: string;
  boardName: string;
  system: string;
  kernel: string;
  distribution: string;
  version: string;
  revision: string;
  uptimeSec: number | null;
  health: Health | null;
  radios: Radio[];
};
export type Live = {
  at: number;
  wan: Rate | null;
  lan: Rate | null;
  physical: Rate | null;
  iptv: Rate | null;
  series: (Rate | null)[];
  gateway: Health | null;
  server: Health | null;
  accessPoint: AccessPoint | null;
  gatewayMs: number | null;
  internetMs: number | null;
  clients: Client[];
  clientsOk: boolean;
  wirelessOk: boolean;
  topology: Link[] | null;
  proxy: { version: string; node: string; connections: number | null } | null;
  containers:
    | { name: string; image: string; state: string; memory: number | null }[]
    | null;
  rules: { mac: string; port: string; packets: number; bytes: number }[] | null;
  iptvRunning: boolean | null;
  playlist: boolean | null;
};
export type Point = {
  stamp?: number;
  date?: string;
  start: string | number;
  kind: string;
  tx: number | null;
  rx: number | null;
  measured?: number;
};
export type Traffic = {
  tx: number | null;
  rx: number | null;
  devices: Device[];
  points?: Point[];
  date?: string;
  start?: string;
  end?: string;
  from?: number;
  to?: number;
};
export const endpoint = "/console/api/v1/";

// Attribute each measured interval to its ending hour, without splitting or
// filling gaps. Keep the aggregate independent of the per-device totals.
export function hourlyPoints(traffic: Traffic): Point[] {
  const { points, from, to } = traffic;
  if (!points?.length || !from || !to || to - from !== 86400)
    return points ?? [];
  const hours = Array.from({ length: 24 }, (_, i): Point => ({
    stamp: from + (i + 1) * 3600,
    start: from + i * 3600,
    kind: "gap",
    tx: null,
    rx: null,
    measured: 0,
  }));
  const covered = hours.map(() => 0);
  for (const p of points) {
    if (!p.stamp) continue;
    const hour = hours[Math.ceil((p.stamp - from) / 3600) - 1];
    if (!hour) continue;
    if (p.tx != null && p.rx != null) {
      hour.tx = (hour.tx ?? 0) + p.tx;
      hour.rx = (hour.rx ?? 0) + p.rx;
      hour.measured = (hour.measured ?? 0) + 1;
      if (p.kind !== "sample") hour.kind = "incomplete";
      if (p.kind === "sample" && typeof p.start === "number") {
        for (let i = 0; i < hours.length; i++) {
          const a = from + i * 3600;
          covered[i] += Math.max(
            0,
            Math.min(p.stamp, a + 3600) - Math.max(p.start, a),
          );
        }
      }
      if (hour.kind === "gap") hour.kind = "hour";
    } else hour.kind = "incomplete";
  }
  for (const [i, hour] of hours.entries()) {
    if (!hour.measured) hour.kind = "gap";
    else if (covered[i] < 3600) hour.kind = "incomplete";
  }
  return hours;
}

// The short reply overlaps the end of our buffer. Match by sample time, never by value.
export function mergeSeries(previous: Live | undefined, next: Live) {
  if (!previous || next.at < previous.at || next.series.length < 60)
    return next.series;
  const anchor = next.series.find((p) => p !== null);
  if (!anchor) return next.series;
  const overlap =
    previous.series.findIndex((p) => p?.at === anchor.at) -
    next.series.indexOf(anchor);
  if (overlap < 0) return next.series;
  return [...previous.series.slice(0, overlap), ...next.series].slice(-1200);
}

export function useCollector<T extends Live | Traffic>(
  path: string,
  interval: number,
  revision = 0,
) {
  const [result, setResult] = useState<{
    path: string;
    data?: T;
    failed?: boolean;
  }>();
  useEffect(() => {
    if (!path) return;
    let active: AbortController | undefined;
    let previous: Live | undefined;
    return pollVisible(
      async (silent) => {
        const controller = new AbortController();
        active = controller;
        const live = path === "telemetry";
        const long = live && (!silent || !previous);
        try {
          const value = await httpGet<T>(
            endpoint + path + (long ? "?history=long" : ""),
            { signal: controller.signal, cache: "no-store", timeoutMs: 13000 },
          );
          if (controller.signal.aborted) return;
          if (
            live &&
            "series" in value &&
            Array.isArray(value.series) &&
            Array.isArray(value.clients)
          ) {
            if (!long) value.series = mergeSeries(previous, value);
            previous = value;
          } else if (
            live ||
            !("devices" in value) ||
            !Array.isArray(value.devices)
          )
            throw new Error("Unexpected collector response");
          setResult({ path, data: value });
        } catch (_error) {
          if (controller.signal.aborted) return;
          previous = undefined;
          setResult({ path, failed: true });
        }
      },
      () => {
        active?.abort();
        if (path === "telemetry") setResult(undefined);
      },
      interval,
      interval > 0,
    );
  }, [path, interval, revision]);
  return result?.path === path ? result : undefined;
}

export function rowsFor(devices: Device[], clients: Client[]) {
  const remaining = new Map(clients.map((c) => [c.mac, c]));
  const rows = devices.map((d) => {
    const c = remaining.get(d.mac);
    remaining.delete(d.mac);
    return {
      ...d,
      name: d.identified ? d.name : c?.hostname || d.name,
      client: c,
    };
  });
  const missing = Array.from(remaining.values(), (c) => ({
    id: c.mac,
    mac: c.mac,
    ips: c.ip ? [c.ip] : [],
    name: c.hostname || c.mac,
    identified: !!c.identified,
    tx: null,
    rx: null,
    conns: null,
    client: c,
  }));
  return [...rows, ...missing];
}
