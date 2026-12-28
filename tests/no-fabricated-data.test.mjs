import test from "node:test";
import assert from "node:assert/strict";
import {
  createLiveBaseSnapshot,
  fetchLivePortHistory,
  fetchLiveTelemetry,
  hasDockerObservation,
  mergeLiveTelemetry,
} from "../src/engine/liveAdapter.ts";
import { formatMbps } from "../src/engine/formatters.ts";
import { fmtBpsRate, fmtBytes, fmtCount, fmtGb, fmtMbps, formatClock } from "../src/lib/format.ts";
import { httpGet, HttpError, subscribeUnauthorized } from "../src/lib/http.ts";

test("missing backhaul and bufferbloat readings stay undefined instead of fabricated defaults", () => {
  const base = createLiveBaseSnapshot();
  assert.equal(base.sqm.bufferbloatGrade, undefined);
  assert.equal(base.freshness, "connecting");
  assert.equal(base.router.cpuLoadPct, undefined);
  assert.equal(base.router.tempC, undefined);
  assert.equal(base.router.powerWatts, undefined);
  assert.equal(base.router.wan1DownMbps, undefined);
  assert.equal(base.router.wan1UpMbps, undefined);
  assert.equal(base.router.memUsedGb, undefined);
  assert.equal(base.router.uptimeSec, undefined);
  assert.equal(base.tailscale.subnet, "");

  const merged = mergeLiveTelemetry(base, {
    timestamp: 1000,
    system: { wanOnline: true },
    ports: [
      { id: "eth0", status: "up-2.5g", speedMbps: 2500, duplex: "Full", rxMbps: 10, txMbps: 2, crcErrors: 0, ratesValid: true },
      { id: "eth1", status: "up-2.5g", speedMbps: 2500, duplex: "Full", rxMbps: 0, txMbps: 0, crcErrors: 0, ratesValid: false },
      { id: "eth2", status: "down", speedMbps: 0, duplex: "--", rxMbps: 0, txMbps: 0, crcErrors: 0, ratesValid: false },
    ],
    clients: [
      { mac: "AA:BB:CC:00:00:01", ip: "192.0.2.10", hostname: "unknown-dev", online: true },
      { mac: "AA:BB:CC:00:00:02", ip: "192.0.2.2", hostname: "BE6500Pro-AP", model: "AP", online: true, band: "wired", uplinkNode: "router" },
    ],
  });

  assert.equal(merged.freshness, "live");
  // Unknown client band, uplink, connection, SSID must NOT be fabricated
  const unknown = merged.clients.find((c) => c.mac === "AA:BB:CC:00:00:01");
  assert.ok(unknown);
  assert.equal(unknown.band, undefined);
  assert.equal(unknown.uplinkNodeId, undefined);
  assert.equal(unknown.connection, undefined);
  assert.equal(unknown.uplinkLabel, undefined);
  assert.equal(unknown.ssid, undefined);

  // Port peer and cableNote must NOT be hardcoded; unmeasured port rates stay undefined
  const eth1 = merged.ports.find((p) => p.id === "ETH1");
  const eth2 = merged.ports.find((p) => p.id === "ETH2");
  assert.equal(eth1?.connectedTo, undefined);
  assert.equal(eth1?.cableNote, undefined);
  assert.equal(eth1?.rxMbps, undefined);
  assert.equal(eth2?.connectedTo, undefined);

  // Missing system metrics stay undefined (never coerced to 0)
  assert.equal(merged.router.cpuLoadPct, undefined);
  assert.equal(merged.router.tempC, undefined);
  assert.equal(merged.router.wan1LatencyMs, undefined);
  assert.equal(merged.sqm.bufferbloatGrade, undefined);
});

test("canonical formatters return em-dash for missing or invalid inputs and support TB", () => {
  for (const bad of [undefined, null, Number.NaN, -1, Number.POSITIVE_INFINITY]) {
    assert.equal(fmtBytes(bad), "—");
    assert.equal(fmtMbps(bad), "—");
    assert.equal(fmtGb(bad), "—");
    assert.equal(fmtCount(bad), "—");
  }
  assert.equal(formatClock(undefined), "—");
  assert.equal(fmtBytes(0), "0 B");
  assert.equal(fmtBytes(1536), "1.5 KB");
  assert.equal(fmtBytes(2 * 1024 ** 4), "2.0 TB");
  assert.equal(fmtGb(2048), "2.00 TB");
});

test("unified http client broadcasts 401 unauthorized globally and surfaces HttpError", async (t) => {
  let unauthorizedCalls = 0;
  const unsub = subscribeUnauthorized(() => {
    unauthorizedCalls += 1;
  });
  t.after(unsub);

  t.mock.method(globalThis, "fetch", async () => new Response(JSON.stringify({ error: "需要重新登录" }), { status: 401 }));
  await assert.rejects(
    httpGet("/api/v1/protected"),
    (err) => err instanceof HttpError && err.status === 401 && err.message === "需要重新登录",
  );
  assert.equal(unauthorizedCalls, 1);
});

test("unmeasured proxy/mihomo/docker/tailscale/history/AP fields stay undefined instead of 0 or hardcoded APs", () => {
  const base = createLiveBaseSnapshot();
  assert.deepEqual(base.apNodes, []);

  // Empty payload MUST NOT fabricate 2 hardcoded AP nodes
  const emptyMerge = mergeLiveTelemetry(base, {
    timestamp: 1000,
    system: { wanOnline: true },
    ports: [],
    clients: [],
    docker: [{ id: "d1", name: "caddy", image: "caddy:2", status: "running" }],
    mihomo: {
      online: true,
      mode: "rule",
      proxies: {
        Proxy: { name: "Proxy", type: "Selector", now: "NodeA", all: ["NodeA"] },
        NodeA: { name: "NodeA", type: "Vless" },
      },
    },
    tailscale: { online: true },
    history: [{ ts: 1000, downMbps: 10, upMbps: 5 }],
  });

  assert.deepEqual(emptyMerge.apNodes, []);
  const nodeA = emptyMerge.usNodes.find((n) => n.name === "NodeA");
  assert.ok(nodeA);
  assert.equal(nodeA.latencyMs, undefined);
  assert.equal(nodeA.lossPct, undefined);
  assert.equal(nodeA.status, "unknown");

  assert.equal(emptyMerge.mihomo.memoryMb, undefined);
  assert.equal(emptyMerge.mihomo.activeConnections, undefined);
  assert.equal(emptyMerge.mihomo.proxyTrafficGb, undefined);
  assert.equal(emptyMerge.mihomo.directTrafficGb, undefined);
  assert.equal(emptyMerge.mihomo.proxyRateMbps, undefined);

  assert.equal(emptyMerge.docker[0].cpuPct, undefined);
  assert.equal(emptyMerge.docker[0].memMb, undefined);

  assert.equal(emptyMerge.tailscale.peersOnline, undefined);
  assert.equal(emptyMerge.tailscale.rxMbps, undefined);

  assert.equal(emptyMerge.throughputHistory[0]?.latencyMs, undefined);

  // Full merge with flows marks flowsFreshness = "live"; compact merge without flows marks flowsFreshness = "stale"
  const fullMerge = mergeLiveTelemetry(emptyMerge, {
    timestamp: 1002,
    system: { wanOnline: true },
    mihomo: {
      online: true,
      flows: [{ id: "f1", sourceIp: "192.0.2.10", dest: "example.com", port: 443, chain: "DIRECT", network: "tcp", rule: "MATCH", downloadMb: 1, uploadMb: 0.5 }],
    },
  });
  assert.equal(fullMerge.flowsFreshness, "live");
  assert.equal(fullMerge.flows.length, 1);

  const compactMerge = mergeLiveTelemetry(fullMerge, {
    timestamp: 1004,
    compact: true,
    system: { wanOnline: true },
    mihomo: { online: true },
  });
  assert.equal(compactMerge.flowsFreshness, "stale");
  assert.equal(compactMerge.flows.length, 1);

  // fmtBpsRate and formatMbps never fabricate "0" or "NaN Mbps"
  assert.equal(fmtBpsRate(undefined), "");
  assert.equal(fmtBpsRate(0), "");
  assert.equal(fmtBpsRate(-5), "");
  assert.equal(fmtBpsRate(undefined, "—"), "—");
  assert.equal(formatMbps(Number.NaN), "—");
});

test("full console telemetry keeps unknown ports, containers, clients and proxy mode unmeasured", async (t) => {
  const previousFetch = globalThis.fetch;
  t.after(() => {
    globalThis.fetch = previousFetch;
  });
  let requested = "";
  globalThis.fetch = async (url) => {
    requested = String(url);
    return Response.json({
      timestamp: 1000,
      system: { host: "", osVersion: "" },
      ports: [
        {
          id: "wan-phys",
          role: "WAN1",
          label: "WAN",
          status: "unknown",
          ratesValid: true,
          rxMbps: 12,
          txMbps: 3,
        },
      ],
      clients: [
        {
          mac: "02:00:00:00:00:20",
          ip: "192.0.2.20",
          hostname: "",
          online: true,
        },
      ],
      apNodes: [],
      dockerAvailable: true,
      docker: [
        { id: "c1", name: "sample", image: "sample:1", status: "running" },
        { name: "missing-id", image: "sample:2", status: "stopped" },
        { id: "c2", name: "paused", image: "sample:3", status: "paused" },
        { id: "c3", name: "mystery", image: "sample:4", status: "mystery" },
      ],
      disks: [],
      mihomo: { online: true },
    });
  };

  const payload = await fetchLiveTelemetry(true, undefined, true);
  assert.equal(requested, "/api/v1/telemetry?format=full&compact=1&history=1");
  assert.ok(payload);

  const snap = mergeLiveTelemetry(createLiveBaseSnapshot(), payload);
  assert.equal(snap.router.wan1DownMbps, 12);
  assert.equal(snap.router.wan1UpMbps, 3);
  assert.equal(snap.ports[0].id, "WAN-PHYS");
  assert.equal(snap.ports[0].role, "WAN1");
  assert.equal(snap.ports[0].status, "unknown");
  assert.equal(snap.ports[0].speedMbps, undefined);
  assert.equal(snap.ports[0].duplex, undefined);
  assert.equal(snap.ports[0].crcErrors, undefined);

  assert.equal(snap.clients[0].fixedIp, undefined);
  assert.equal(snap.clients[0].localDns, "");
  assert.equal(snap.clients[0].policy, undefined);
  assert.equal(snap.dockerAvailable, true);
  assert.deepEqual(snap.docker.map((container) => [container.id, container.status]), [
    ["c1", "running"],
    ["c2", "paused"],
    ["c3", "unknown"],
  ]);
  assert.equal(snap.docker[0].network, "");
  assert.equal(snap.docker[0].ports, "");
  assert.equal(snap.docker[0].uptime, "");
  assert.equal(snap.mihomo.mode, "unknown");
  assert.equal(snap.mihomo.version, "");
  assert.equal(snap.mihomo.tunStack, "");
});

test("rate gaps survive API sanitization and WAN/Proxy series merges", async (t) => {
  const p0 = { at: 2000, up: 100, down: 200 };
  const p2 = { at: 6000, up: 300, down: 400 };
  const p3 = { at: 8000, up: 500, down: 600 };
  t.mock.method(globalThis, "fetch", async () =>
    Response.json({
      timestamp: 8000,
      system: { host: "", osVersion: "", wanOnline: true },
      ports: [],
      clients: [],
      apNodes: [],
      docker: [],
      dockerAvailable: true,
      disks: [],
      wanRates: [p0, null, p2],
      mihomo: { online: true, proxyRates: [p0, null, p2] },
    }),
  );

  const payload = await fetchLiveTelemetry(false, undefined, true);
  assert.deepEqual(payload.wanRates, [p0, null, p2]);
  assert.deepEqual(payload.mihomo.proxyRates, [p0, null, p2]);

  const full = mergeLiveTelemetry(createLiveBaseSnapshot(), payload);
  assert.deepEqual(full.wanRates, [p0, null, p2]);
  assert.deepEqual(full.mihomo.proxyRates, [p0, null, p2]);

  const compact = mergeLiveTelemetry(full, {
    timestamp: 10000,
    compact: true,
    system: { host: "", osVersion: "", wanOnline: true },
    ports: [],
    clients: [],
    apNodes: [],
    docker: [],
    dockerAvailable: true,
    disks: [],
    wanRates: [null, p2, p3],
    mihomo: { online: true, proxyRates: [null, p2, p3] },
  });
  assert.deepEqual(compact.wanRates, [p0, null, p2, p3]);
  assert.deepEqual(compact.mihomo.proxyRates, [p0, null, p2, p3]);
});

test("Docker collection availability is explicit and unavailable observations stay unavailable", () => {
  const base = createLiveBaseSnapshot();
  assert.equal(base.dockerAvailable, undefined);
  assert.equal(hasDockerObservation(base.dockerAvailable, base.docker), false);

  const unavailable = mergeLiveTelemetry(base, {
    timestamp: 1000,
    system: { host: "", osVersion: "" },
    ports: [],
    clients: [],
    apNodes: [],
    docker: [],
    dockerAvailable: false,
    disks: [],
  });
  assert.equal(unavailable.dockerAvailable, false);
  assert.equal(hasDockerObservation(unavailable.dockerAvailable, unavailable.docker), false);

  const observedEmpty = mergeLiveTelemetry(base, {
    timestamp: 1000,
    system: { host: "", osVersion: "" },
    ports: [],
    clients: [],
    apNodes: [],
    docker: [],
    dockerAvailable: true,
    disks: [],
  });
  assert.equal(observedEmpty.dockerAvailable, true);
  assert.equal(hasDockerObservation(observedEmpty.dockerAvailable, observedEmpty.docker), true);
});

test("AP band counts missing from radio telemetry stay undefined instead of falling back to empty-list zeros", () => {
  const snap = mergeLiveTelemetry(createLiveBaseSnapshot(), {
    timestamp: 1000,
    system: { host: "", osVersion: "", wanOnline: true },
    ports: [],
    clients: [],
    apNodes: [
      { id: "ap-a", name: "AP A" },
      { id: "ap-b", name: "AP B", clients5g: 2 },
    ],
    docker: [],
    dockerAvailable: true,
    disks: [],
  });
  const [missing, partial] = snap.apNodes;
  assert.equal(missing.clients5g, undefined);
  assert.equal(missing.clients24g, undefined);
  assert.equal(missing.clientsIot, undefined);
  assert.equal(missing.clientsWired, undefined);
  assert.equal(partial.clients5g, 2);
  assert.equal(partial.clients24g, undefined);
  assert.equal(partial.clientsIot, undefined);
  assert.equal(partial.clientsWired, undefined);
});

test("proxy flow protocols stay unknown unless the collector reports a recognized protocol", () => {
  const snap = mergeLiveTelemetry(createLiveBaseSnapshot(), {
    timestamp: 1000,
    system: { host: "", osVersion: "" },
    ports: [],
    clients: [],
    apNodes: [],
    docker: [],
    dockerAvailable: true,
    disks: [],
    mihomo: {
      online: true,
      flows: [
        { id: "tcp", sourceIp: "192.0.2.10", host: "example.com", port: 443, network: "tcp", rule: "MATCH", egress: "DIRECT", isProxy: false, downloadMb: 1, uploadMb: 0 },
        { id: "udp", sourceIp: "192.0.2.10", host: "example.com", port: 443, network: "udp", rule: "MATCH", egress: "DIRECT", isProxy: false, downloadMb: 1, uploadMb: 0 },
        { id: "missing", sourceIp: "192.0.2.10", host: "example.com", port: 80, rule: "MATCH", egress: "DIRECT", isProxy: false, downloadMb: 1, uploadMb: 0 },
        { id: "other", sourceIp: "192.0.2.10", host: "example.com", port: 80, network: "sctp", rule: "MATCH", egress: "DIRECT", isProxy: false, downloadMb: 1, uploadMb: 0 },
      ],
    },
  });
  assert.deepEqual(
    Object.fromEntries(snap.flows.map((flow) => [flow.id, flow.protocol])),
    { tcp: "TCP/TLS", udp: "QUIC/UDP", missing: undefined, other: undefined },
  );
});

test("ports history responses with ok:false are unavailable instead of valid empty history", async (t) => {
  const responses = [
    { ok: false, stepSec: 300, updatedAt: 0, ports: [] },
    {
      ok: true,
      stepSec: 300,
      updatedAt: 1000,
      ports: [{ id: "wan", totalRxBytes: 1, totalTxBytes: 2, peakRxMbps: 3, peakTxMbps: 4, latestCrc: 0, crcDelta24h: 0, points: [] }],
    },
  ];
  t.mock.method(globalThis, "fetch", async () => Response.json(responses.shift()));
  assert.equal(await fetchLivePortHistory(), null);
  assert.equal((await fetchLivePortHistory())?.ports.length, 1);
});
