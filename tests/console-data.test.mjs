import test from "node:test";
import assert from "node:assert/strict";
import { hourlyPoints, mergeSeries, rowsFor } from "../src/engine/collector.ts";

test("24-hour samples aggregate into covered hours and keep missing intervals visible", () => {
  const points = [];
  for (let hour = 0; hour < 24; hour++) {
    for (let index = 1; index <= 12; index++) {
      const end = hour * 3600 + index * 300;
      if (hour === 9 && index === 7) continue;
      points.push({ start: end - 300, stamp: end, kind: "sample", tx: 100, rx: 200 });
    }
  }
  const result = hourlyPoints({ from: 1, to: 86401, points });
  assert.equal(result.length, 24);
  assert.equal(result[0].kind, "hour");
  assert.equal(result[0].tx, 1200);
  assert.equal(result[0].rx, 2400);
  assert.equal(result[9].kind, "incomplete");
  assert.equal(result[9].measured, 11);
  assert.equal(result[9].tx, 1100);
  assert.equal(result[10].kind, "hour");
});

test("partial device counters never claim a full hour of coverage", () => {
  const from = 3600;
  const hours = hourlyPoints({ from, to: from + 86400, points: [
    { start: from, stamp: from + 3600, kind: "incomplete", tx: 80, rx: 50 },
    { start: from + 3600, stamp: from + 7200, kind: "sample", tx: 90, rx: 0 },
  ] });
  assert.equal(hours[0].kind, "incomplete");
  assert.equal(hours[0].tx, 80);
  assert.equal(hours[1].kind, "hour");
  assert.equal(hours[1].rx, 0);
  assert.equal(hours[2].tx, null);
});

test("short live series merge by timestamps without duplicate bars", () => {
  const previous = { at: 120, series: Array.from({ length: 120 }, (_, i) => ({ at: i + 6 })) };
  const next = { at: 125, series: Array.from({ length: 60 }, (_, i) => ({ at: i + 66 })) };
  const merged = mergeSeries(previous, next);
  assert.equal(merged.length, 120);
  assert.equal(merged[59].at, 65);
  assert.equal(merged.at(-1).at, 125);
});

test("clients with unknown byte counts stay unknown beside measured devices", () => {
  const device = { id: "id", mac: "02:00:00:00:00:01", ips: [], name: "NAS", identified: true, tx: 200, rx: 100, conns: 1 };
  const client = { mac: "02:00:00:00:00:02", ip: "192.0.2.2", hostname: "Phone", interface: "wl0", band: "5 GHz", wireless: true, identified: false, online: true, signal: -61, noise: -95, snr: 34, tx: 150, rx: 1, connectedSec: 93866 };
  const rows = rowsFor([device], [client]);
  assert.deepEqual(rows.map((row) => [row.name, row.tx, row.rx]), [["NAS", 200, 100], [client.hostname, null, null]]);
  assert.equal(rows[1].client, client, "AP station measurements must survive device reconciliation");
});
