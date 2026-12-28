import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createServer } from "vite";

const read = (path) => readFileSync(new URL("../" + path, import.meta.url), "utf8");

test("console base translates browser URLs and keeps root mode compatible", async (t) => {
  const { allowedConsoleMethod, appUrl, isConsoleEntry, stripAppBase } = await import("../src/lib/appBase.ts");
  t.after(() => delete globalThis.window);

  globalThis.window = { location: { pathname: "/clients" } };
  assert.equal(isConsoleEntry(), false);
  assert.equal(appUrl("/api/v1/telemetry"), "/api/v1/telemetry");

  globalThis.window = { location: { pathname: "/console/clients" } };
  assert.equal(isConsoleEntry(), true);
  assert.equal(appUrl("/api/v1/telemetry"), "/console/api/v1/telemetry");
  assert.equal(appUrl("/console/api/v1/telemetry"), "/console/api/v1/telemetry");
  assert.equal(appUrl("https://example.invalid/api"), "https://example.invalid/api");
  assert.equal(stripAppBase("/console"), "/");
  assert.equal(stripAppBase("/console/clients"), "/clients");

  for (const path of ["/api/v1/speedtest", "/api/v1/proxy-speedtest", "/api/v1/lan-speed/up", "/api/v1/speed-history", "/api/v1/ping"]) {
    assert.equal(allowedConsoleMethod(path, "POST"), true, path);
  }
  assert.equal(allowedConsoleMethod("/api/v1/speedtest?source=manual", "POST"), true);
  for (const [path, method] of [
    ["/api/v1/clients/alias", "POST"],
    ["/api/v1/mihomo/select", "POST"],
    ["/api/v1/docker/caddy/start", "POST"],
    ["/api/v1/speedtest/../mihomo/select", "POST"],
    ["/api/v1/proxy-speedtest/../docker/caddy/start", "POST"],
    ["/api/v1/lan-speed/../mihomo/mode", "POST"],
    ["/api/v1/speedtest/%2e%2e/mihomo/select", "POST"],
    ["/api/v1/speedtest%2f..%2fmihomo%2fselect", "POST"],
    ["/api/v1/speedtestfoo", "POST"],
    ["/api/v1/speedtest\\..\\mihomo\\select", "POST"],
    ["/api/v1/speed-history", "DELETE"],
    ["/api/v1/telemetry", "PUT"],
  ]) {
    assert.equal(allowedConsoleMethod(path, method), false, `${method} ${path}`);
  }
});

test("console routes round-trip under /console and retired bookmarks land on retained views", async (t) => {
  const vite = await createServer({
    configFile: false,
    appType: "custom",
    optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, watch: null, hmr: false, ws: false },
  });
  t.after(async () => {
    delete globalThis.window;
    await vite.close();
  });
  globalThis.window = { location: { pathname: "/console/" } };
  const { buildRouteUrl, normalizeAvailableRoute, parseRouteFromUrl } = await vite.ssrLoadModule("/src/hooks/useRouter.ts");

  assert.deepEqual(parseRouteFromUrl("/console/proxy", "?tab=flows", ""), {
    module: "proxy",
    tab: "flows",
    clientId: null,
    policyMac: "",
  });
  assert.equal(buildRouteUrl({ module: "proxy", tab: "flows", clientId: null, policyMac: "" }), "/console/proxy?tab=flows");
  assert.equal(buildRouteUrl({ module: "overview", tab: "dashboard", clientId: null, policyMac: "" }), "/console/");

  const route = (module, tab = "main", policyMac = "") => ({ module, tab, clientId: null, policyMac });
  assert.equal(buildRouteUrl(route("console")), "/console/console");
  assert.deepEqual(parseRouteFromUrl("/console/console", "", ""), route("console"));
  assert.deepEqual(parseRouteFromUrl("/console/", "", "#devices"), route("clients", "list"));
  assert.deepEqual(normalizeAvailableRoute(route("hardware", "radio")), route("topology", "flow"));
  assert.deepEqual(normalizeAvailableRoute(route("policy", "device", "AA:BB")), route("timeline", "main", "AA:BB"));
  assert.deepEqual(normalizeAvailableRoute(route("drive", "files")), route("docker", "main"));
  assert.deepEqual(normalizeAvailableRoute(route("settings", "wan")), route("console", "main"));
  assert.deepEqual(normalizeAvailableRoute(route("topology", "floorplan")), route("topology", "flow"));
  assert.deepEqual(normalizeAvailableRoute(route("clients", "bluetooth")), route("clients", "list"));
});

test("HTTP, XHR and EventSource all use /console and reject non-speed writes", async (t) => {
  const { httpEventSource, httpRaw, httpUpload } = await import("../src/lib/http.ts");
  const calls = [];
  const previousFetch = globalThis.fetch;
  const previousXhr = globalThis.XMLHttpRequest;
  const previousEventSource = globalThis.EventSource;
  t.after(() => {
    delete globalThis.window;
    globalThis.fetch = previousFetch;
    globalThis.XMLHttpRequest = previousXhr;
    globalThis.EventSource = previousEventSource;
  });
  globalThis.window = { location: { pathname: "/console/speed" } };
  globalThis.fetch = async (url, init) => {
    calls.push({ url, method: init?.method ?? "GET" });
    return Response.json({ ok: true });
  };

  const denied = await httpRaw("/api/v1/mihomo/select", { method: "POST", body: { group: "x" } });
  assert.equal(denied.status, 403);
  assert.equal(calls.length, 0);

  await httpRaw("/api/v1/telemetry?format=compact");
  await httpRaw("/api/v1/speedtest", { method: "POST" });
  assert.deepEqual(calls, [
    { url: "/console/api/v1/telemetry?format=compact", method: "GET" },
    { url: "/console/api/v1/speedtest", method: "POST" },
  ]);

  class FakeXHR {
    upload = {};
    status = 200;
    responseText = '{"ok":true}';
    open(method, url) {
      this.request = { method, url };
    }
    setRequestHeader() {}
    send() {
      calls.push({ xhr: this.request });
      queueMicrotask(() => this.onload());
    }
    abort() {}
  }
  globalThis.XMLHttpRequest = FakeXHR;
  const form = new FormData();
  await httpUpload("/api/v1/speedtest/upload", form);
  assert.deepEqual(calls.at(-1), { xhr: { method: "POST", url: "/console/api/v1/speedtest/upload" } });

  class FakeEventSource {
    constructor(url) {
      calls.push({ eventSource: url });
    }
    close() {}
  }
  globalThis.EventSource = FakeEventSource;
  const stream = httpEventSource("/api/v1/speedtest/stream", { onMessage() {}, checkAuthOnError: false });
  stream.close();
  assert.deepEqual(calls.at(-1), { eventSource: "/console/api/v1/speedtest/stream" });
});

test("production entry mounts the full app while navigation and writes stay read-only", () => {
  const main = read("src/main.tsx");
  assert.doesNotMatch(main, /console\/mount|import\(["']\.\/console/);
  assert.match(main, /return import\("\.\/render"\)/);

  const app = read("src/App.tsx");
  assert.doesNotMatch(app, /ControlStatusBar|sendLive|AliasForm|PolicyV5|HardwareRadioV5|SettingsV5|DockerDriveV5|HomeFloorplan/);
  for (const loader of ["OverviewV5", "TopologyV5", "ClientsV5", "TimelineView", "ProxyV5", "MobileConsoleV6", "SpeedV5", "DockerView"]) {
    assert.ok(app.includes(loader), loader);
  }

  const shell = read("src/components/v5/UniFiShell.tsx");
  for (const label of ["硬件", "设备管控", "文件", "设置", "户型"]) assert.doesNotMatch(shell, new RegExp(label), label);

  const search = read("src/components/GlobalSearch.tsx");
  assert.doesNotMatch(search, /module:\s*"(?:hardware|policy|drive|settings)"/);

  const speedRunner = read("src/features/speed/useSpeedTestRunner.ts");
  assert.match(speedRunner, /isConsoleEntry\(\)/);
  assert.match(speedRunner, /currentProxyLabel = tr\("当前代理链路"\)/);
  assert.match(speedRunner, /externalEnabled === false/);
});
