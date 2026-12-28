import { mkdir, readFile, rename, writeFile } from "node:fs/promises";
import { dirname, resolve } from "node:path";

const base = (process.env.TRAFFIC_BASE_URL || "").replace(/\/$/, "");
const localDir = process.env.TRAFFIC_DATA_DIR || "";
if (!base && !localDir) throw new Error("Set TRAFFIC_BASE_URL or TRAFFIC_DATA_DIR to a read-only traffic archive source.");
const output = resolve(process.cwd(), "preview-data.json");
const timeout = AbortSignal.timeout(20_000);

async function getText(path) {
  const response = await fetch(`${base}/${path}`, { signal: timeout, cache: "no-store" });
  if (!response.ok) throw new Error(`Could not read ${path} (${response.status})`);
  return response.text();
}

async function getLargeText(path) {
  const url = base + "/" + path;
  const first = await fetch(url, { headers: { Range: "bytes=0-0" }, signal: timeout, cache: "no-store" });
  const firstRange = first.headers.get("content-range");
  if (first.status !== 206 || !firstRange) {
    if (!first.ok) throw new Error("Could not read " + path + " (" + first.status + ")");
    return first.text();
  }
  const total = Number(firstRange.split("/").at(-1));
  const chunkSize = 64 * 1024;
  const chunks = new Array(Math.ceil(total / chunkSize));
  await first.body?.cancel();
  let next = 0;
  async function downloadChunks() {
    while (next < chunks.length) {
      const index = next++;
      const start = index * chunkSize;
      const end = Math.min(total - 1, start + chunkSize - 1);
      const response = await fetch(url, { headers: { Range: "bytes=" + start + "-" + end }, signal: timeout, cache: "no-store" });
      const range = response.headers.get("content-range") || "";
      if (response.status !== 206 || !range.startsWith("bytes " + start + "-" + end + "/")) throw new Error("Incomplete archive range " + start + "-" + end);
      chunks[index] = new Uint8Array(await response.arrayBuffer());
    }
  }
  await Promise.all(Array.from({ length: Math.min(6, chunks.length) }, downloadChunks));
  const bytes = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) { bytes.set(chunk, offset); offset += chunk.length; }
  return new TextDecoder().decode(bytes);
}

function parseTsvLine(line) {
  const fields = [];
  let field = "";
  let quoted = false;
  for (let i = 0; i < line.length; i++) {
    const char = line[i];
    if (char === '"') {
      if (quoted && line[i + 1] === '"') { field += '"'; i++; }
      else quoted = !quoted;
    } else if (char === "\t" && !quoted) {
      fields.push(field); field = "";
    } else field += char;
  }
  fields.push(field);
  return fields;
}

function parseSnapshot(text, expectedRows) {
  const lines = text.replace(/^\uFEFF/, "").split(/\r?\n/).filter(Boolean);
  const header = parseTsvLine(lines.shift() || "");
  const index = Object.fromEntries(["mac", "ip", "tx_bytes", "rx_bytes", "conns"].map(key => [key, header.indexOf(key)]));
  if (Object.values(index).some(value => value < 0)) throw new Error("Archive columns do not match nlbwmon");
  if (expectedRows && lines.length !== expectedRows) throw new Error("Archive row count does not match manifest");

  const devices = new Map();
  for (const line of lines) {
    const fields = parseTsvLine(line);
    const mac = (fields[index.mac] || "").toLowerCase();
    const ip = fields[index.ip] || "";
    const tx = Number(fields[index.tx_bytes]);
    const rx = Number(fields[index.rx_bytes]);
    const conns = Number(fields[index.conns]);
    const localAddress = ip.startsWith("192.168.") || ip.startsWith("2409:") || ip.startsWith("fd");
    if (!ip || !Number.isInteger(Number(fields[index.tx_bytes])) || tx < 0 || rx < 0 || conns < 0) throw new Error("Archive has invalid counters");
    if (!localAddress) continue;
    const validMAC = /^(?:[a-f\d]{2}:){5}[a-f\d]{2}$/.test(mac) && mac !== "00:00:00:00:00:00" && !(Number.parseInt(mac.slice(0, 2), 16) & 1);
    const id = validMAC ? mac : "ip/" + ip;
    let device = devices.get(id);
    if (!device) { device = { mac: validMAC ? mac : "", ips: [], tx: 0, rx: 0, conns: 0 }; devices.set(id, device); }
    device.tx += tx; device.rx += rx; device.conns += conns;
    if (!device.ips.includes(ip)) device.ips.push(ip);
  }
  return [...devices.entries()].map(([id, device]) => ({ id, ...device }));
}

async function readLocal(name) { return readFile(resolve(localDir, name), "utf8"); }
const readSource = localDir ? readLocal : getText;
const manifest = JSON.parse(await readSource(localDir ? "manifest.json" : "data/manifest.json"));
const archive = [...(manifest.files || [])].sort((a, b) => String(b.date).localeCompare(String(a.date)))[0];
if (!archive || !/^[a-zA-Z0-9_.-]+\.csv$/.test(archive.csv)) throw new Error("No valid archive found");
const [snapshot, hostnames] = await Promise.all([
  localDir ? readLocal(archive.csv) : getLargeText("data/" + archive.csv),
  readSource(localDir ? "hostnames.json" : "data/hostnames.json").then(text => JSON.parse(text)).catch(() => ({})),
]);
const manualNames = Object.fromEntries(Object.entries(hostnames.by_mac || {}).map(([mac, name]) => [mac.toLowerCase(), String(name)]));
const ipNames = hostnames.by_ip || {};
const devices = parseSnapshot(snapshot, archive.rows).map(device => ({
  ...device,
  name: (device.mac && manualNames[device.mac]) || (!device.mac && device.ips.map(ip => ipNames[ip]).find(Boolean)) || device.ips[0] || device.mac,
  identified: Boolean(device.mac && manualNames[device.mac]) || (!device.mac && device.ips.some(ip => typeof ipNames[ip] === "string" && ipNames[ip].trim())),
}));
const result = { archiveDate: archive.date, monthlySnapshot: true, deviceCount: devices.length, unknownCount: devices.filter(device => !device.identified).length, devices };
await mkdir(dirname(output), { recursive: true });
const temporary = `${output}.${process.pid}.tmp`;
await writeFile(temporary, JSON.stringify(result), { mode: 0o600 });
await rename(temporary, output);
console.log(`Loaded ${devices.length} device records from ${archive.date}. Preview data was written to ignored local file preview-data.json.`);
