import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createServer } from "vite";

let flow;
let stats;
let types;
let graph;
let vite;
test.before(async () => {
  vite = await createServer({
    configFile: false, appType: "custom", optimizeDeps: { noDiscovery: true }, esbuild: { jsx: "automatic" },
    server: { middlewareMode: true, watch: null, hmr: false, ws: false },
  });
  flow = await vite.ssrLoadModule("/src/features/topology/flowTube.ts");
  types = await vite.ssrLoadModule("/src/features/topology/topologyTypes.ts");
  graph = await vite.ssrLoadModule("/src/features/topology/topologyBuilders.ts");
  stats = await vite.ssrLoadModule("/src/features/clients/latencyStats.ts");
});
test.after(() => vite.close());

const read = (p) => readFileSync(new URL(`../${p}`, import.meta.url), "utf8");
const edge = (from, to, x1, y1, x2, y2) => ({ id: `${from}-${to}`, from, to, x1, y1, x2, y2 });

test("topology tubes are evenly sampled and run on behind a device to its fork", () => {
  const [trunk, leaf] = flow.buildTubes([edge("isp", "gw", 0, 0, 100, 0), edge("gw", "tv", 160, 0, 400, 200)], false, 14);
  assert.equal(trunk.path.x.at(-1), 160);
  assert.equal(leaf.path.x.at(-1), 414);
  const gaps = Array.from({ length: leaf.path.count - 1 }, (_, i) =>
    Math.hypot(leaf.path.x[i + 1] - leaf.path.x[i], leaf.path.y[i + 1] - leaf.path.y[i]));
  assert.ok(Math.max(...gaps) - Math.min(...gaps) < 0.2);
});

test("tube width follows the rate, idle links have none, and both directions stay visible", () => {
  assert.equal(flow.tubeWidth(0), 0);
  const widths = [0.001, 0.1, 5, 500].map(flow.tubeWidth);
  assert.deepEqual([...widths].sort((a, b) => a - b), widths);
  assert.ok(widths[3] <= flow.TUBE_MAX_WIDTH);
  assert.equal(flow.uploadShare(1, 0), 0);
  assert.equal(flow.uploadShare(0, 1), 1);
  assert.equal(flow.uploadShare(100, 0.01), 0.15);
});

test("a very large tree keeps the particle count bounded", () => {
  const edges = Array.from({ length: 200 }, (_, i) => edge("gw", `c${i}`, 0, 0, 300, i * 90));
  const total = flow.particleCounts(flow.buildTubes(edges, false)).reduce((a, b) => a + b, 0);
  assert.ok(total <= flow.MAX_PARTICLES);
});

test("topology leaves, branches and active filtering use only visible live throughput", () => {
  const client = (id, fields) => ({ id, name: id, ip: id, kind: "tv", online: true, band: "wired", uplinkNodeId: "router", ...fields });
  const clients = [
    client("active", { rates: { openClash: { rxMbps: 0.001, txMbps: 0 } } }),
    client("history", { rxMbps: 100, rates: { recent: { rxMbps: 30 } } }),
    client("idle", { rates: { openClash: { rxMbps: 0 } } }),
    client("offline", { online: false, rates: { openClash: { txMbps: 10 } } }),
  ];
  const projected = types.topologyRates(clients, true, true);
  const opts = { showOnline: true, showOffline: true, uplinkFilter: "all", bandFilter: "all", query: "" };
  assert.deepEqual(types.filterTopologyClients(projected, { ...opts, onlyActiveRate: true }).map((c) => c.id), ["active"]);
  const snap = { router: { wan1DownMbps: 80 }, clients: projected, apNodes: [] };
  const { nodes, edges } = graph.buildTopologyGraph({
    snap, groupBy: "type", ...types.groupTopologyClients(projected, "type"),
    collapsed: {}, onlineCount: 3, narrow: false, orientation: "horizontal",
  });
  const node = (id) => nodes.find((n) => n.id === id);
  assert.equal(node("active").txMbps, 0);
  assert.equal(node("idle").rxMbps, 0);
  assert.equal(node("idle").txMbps, undefined);
  assert.equal(node("history").rxMbps, undefined);
  assert.equal(node("offline").txMbps, undefined);
  assert.equal(edges.find((e) => e.to === "active").rxMbps, 0.001);
  assert.equal(node("ssid-router-wired").rxMbps, 0.001);
  assert.equal(node("gateway").rxMbps, 80);
  assert.equal(types.rateLabel(0.00001, false).trim(), "<0.1 Kbps");
  assert.equal(types.rateLabel(0, false).trim(), "0 Kbps");
  assert.equal(types.rateLabel(undefined, false).trim(), "—");
  for (const unavailable of [types.topologyRates(clients, true, false), types.topologyRates(clients, false, true)]) {
    assert.deepEqual(types.measuredRates(unavailable), { rxMbps: undefined, txMbps: undefined });
  }
  assert.equal(types.topologyRates([client("demo", { txMbps: 5 })], true, false)[0].txMbps, 5);
});

test("latency summary leaves lost packets out of the averages", () => {
  assert.deepEqual(stats.summarizeLatency([1, -1, 3, -1]), { received: 2, lossPct: 50, min: 1, avg: 2, max: 3 });
  assert.deepEqual(stats.summarizeLatency([]), { received: 0, lossPct: 0, min: 0, avg: 0, max: 0 });
});

test("the read-only client detail keeps topology controls and omits latency actions", () => {
  for (const shell of ["Desktop", "Mobile"]) {
    assert.doesNotMatch(read(`src/features/clients/ClientDetail${shell}Shell.tsx`), /<LatencyTestButton/);
  }
  assert.match(read("src/components/UniFiFlowTopology.tsx"), /<TopologyControls[^>]*onOrientationChange=\{setOrientation\}/);
});

test("client details never mount device control or wake-on-LAN actions", () => {
  for (const shell of ["Desktop", "Mobile"]) assert.doesNotMatch(read(`src/features/clients/ClientDetail${shell}Shell.tsx`), /唤醒/);
  assert.doesNotMatch(read("src/features/clients/ClientDetailView.tsx"), /DevicePauseControls|ConnectivityDiagnoser|网络唤醒/);
});

test("folded access points survive a reload and bad saved data falls back to the defaults", () => {
  const got = types.restoreCollapsed('{"ap:02:00:00:00:00:01":true,"cat-iot":false,"wired":"no"}');
  assert.equal(got["ap:02:00:00:00:00:01"], true);
  assert.equal(got["cat-iot"], false);
  assert.equal(got.wired, true);
  for (const bad of [null, "null", "{", "3"]) assert.deepEqual(types.restoreCollapsed(bad), types.COLLAPSED_DEFAULT);
});

test("turning the tree fits it whole, even right after a group was opened", () => {
  assert.match(read("src/components/UniFiFlowTopology.tsx"), /userPositioned\.current = false; anchor\.current = null; \}, \[orientation,/);
});
