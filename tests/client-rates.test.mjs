import test from "node:test";
import assert from "node:assert/strict";
import { clientRate, compareClients, formatClientRate } from "../src/features/clients/clientRates.ts";

test("client speed sorting keeps missing directions and offline clients behind measured zero", () => {
  const clients = [
    { name: "offline", online: false, rates: { openClash: { txMbps: 5 } } },
    { name: "other", online: true, rates: { recent: { txMbps: 9 } } },
    { name: "idle", online: true, rates: { openClash: { txMbps: 0, rxMbps: 2 } } },
    { name: "busy", online: true, rates: { openClash: { txMbps: 3 } } },
  ];
  const sorted = (key, asc) => clients.toSorted((a, b) => compareClients(a, b, key, asc, "openClash")).map(c => c.name);
  assert.deepEqual(sorted("txMbps", false), ["busy", "idle", "other", "offline"]);
  assert.deepEqual(sorted("txMbps", true), ["idle", "busy", "other", "offline"]);
  assert.deepEqual(sorted("rxMbps", true), ["idle", "other", "busy", "offline"]);
  assert.equal(clientRate(clients[1], "openClash"), undefined);
  assert.equal(clientRate(clients[0], "openClash"), undefined);
  assert.equal(formatClientRate(0), "0 Kbps");
  assert.equal(formatClientRate(undefined), "—");
  assert.notEqual(formatClientRate(0.000001), formatClientRate(0));
});
