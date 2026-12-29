import { tr } from "../../i18n/index.ts";
import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from "react";
import type { ClientDevice, NetworkSnapshot } from "../../types/network";
import type { AuditWindow } from "../../features/clients/useClientLogs";
import { createLiveBaseSnapshot } from "../../engine/liveAdapter";
import { useCompactLayout } from "../../hooks/useCompactLayout";
import { shallowEqual, useTelemetrySlice, type TelemetryState } from "../../store/telemetryStore";
import type { ClientModalTab } from "./ClientDetailLogsPanel";
import type { RateSource } from "../../features/clients/clientRates";
import { ClientListView } from "../../features/clients/ClientListView";
import { ClientDetailView } from "../../features/clients/ClientDetailView";
import { useClientsHistory } from "../../features/clients/useClientsHistory";

export type ClientsSubTab = "list" | "bluetooth";

interface ClientsV5Props {
  snap?: NetworkSnapshot;
  live: boolean;
  subTab?: ClientsSubTab;
  onSubTabChange?: (tab: ClientsSubTab) => void;
  selectedClientId: string | null;
  onSelectClient: (id: string) => void;
  onCloseClient: () => void;
  onOpenTimeline?: (mac?: string) => void;
  onOpenFlows?: (clientQuery?: string) => void;
}

const BASE_SNAP = createLiveBaseSnapshot();

const selectClientsSlice = (s: TelemetryState) => ({
  sources: s.snap.sources,
  clients: s.snap.clients,
  apNodes: s.snap.apNodes,
  ports: s.snap.ports,
  flows: s.snap.flows,
  flowsFreshness: s.snap.flowsFreshness,
  freshness: s.snap.freshness,
  wanOnline: s.snap.wanOnline,
  router: s.snap.router,
  ispTimeline: s.snap.ispTimeline,
});

// Each source publishes one interval for the whole batch. No network reads.
function useFreshInterval(deadline?: number) {
  const subscribe = useCallback((notify: () => void) => {
    if (!deadline || deadline <= Date.now()) return () => {};
    const timer = window.setTimeout(notify, deadline - Date.now() + 1);
    document.addEventListener("visibilitychange", notify);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", notify);
    };
  }, [deadline]);
  return useSyncExternalStore(subscribe, () => deadline != null && Date.now() < deadline, () => false);
}

export function ClientsV5({
  snap: snapProp,
  live,
  selectedClientId,
  onSelectClient,
  onCloseClient,
  onOpenTimeline,
  onOpenFlows,
}: ClientsV5Props) {
  const storeSlice = useTelemetrySlice(selectClientsSlice, shallowEqual);
  const raw = useMemo<NetworkSnapshot>(
    () =>
      snapProp ?? {
        ...BASE_SNAP,
        sources: storeSlice.sources,
        clients: storeSlice.clients,
        apNodes: storeSlice.apNodes,
        ports: storeSlice.ports,
        flows: storeSlice.flows,
        flowsFreshness: storeSlice.flowsFreshness,
        freshness: storeSlice.freshness,
        wanOnline: storeSlice.wanOnline,
        router: storeSlice.router,
        ispTimeline: storeSlice.ispTimeline,
      },
    [snapProp, storeSlice],
  );
  const [source, setSource] = useState<RateSource>("recent");
  const activeRate = raw.clients.find((c) => c.rates?.[source])?.rates?.[source];
  const fresh = useFreshInterval(activeRate?.expiresAt);
  const showRate = fresh && (source === "recent" || (live && raw.freshness === "live"));
  const snap = useMemo(() => {
    if (!activeRate || showRate) return raw;
    return { ...raw, clients: raw.clients.map((c) => c.rates?.[source]
      ? { ...c, rates: { ...c.rates, [source]: undefined } } : c) };
  }, [raw, source, activeRate, showRate]);
  const compact = useCompactLayout();
  const [modalTab, setModalTab] = useState<ClientModalTab>("overview");
  const [tpWindow, setTpWindow] = useState<AuditWindow>("24h");

  useEffect(() => {
    setModalTab("overview");
  }, [selectedClientId]);

  const activeClient: ClientDevice | null = useMemo(
    () => (selectedClientId ? snap.clients.find((c) => c.id === selectedClientId) ?? null : null),
    [selectedClientId, snap.clients],
  );

  const { tpData, seriesWindow, auditWindow, recentLogs, recentDomains } = useClientsHistory(
    activeClient,
    tpWindow,
    modalTab,
    live,
  );

  useEffect(() => {
    if (!activeClient) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        const tag = (e.target as HTMLElement | null)?.tagName;
        if (tag === "INPUT" || tag === "TEXTAREA") return;
        // An open dialog takes Escape for itself; capture runs before it closes.
        if (document.querySelector('[role="dialog"][aria-modal="true"]')) return;
        onCloseClient();
      }
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [activeClient, onCloseClient]);

  if (!snap.clients.length && [snap.sources?.gateway, snap.sources?.ap].some((s) => s && s.status !== "ok")) {
    return <div className="p-5 text-center text-[var(--u5-ink-3)]" role="status">{tr("终端数据暂不可用")}</div>;
  }

  if (activeClient) {
    const activeMac = activeClient.mac ?? "";
    const activeIp = activeClient.ip ?? "";
    const activeSeries =
      tpData?.window === seriesWindow &&
      (activeMac ? tpData.mac?.toUpperCase() === activeMac.toUpperCase() : tpData.ip === activeIp)
        ? tpData
        : null;
    const hasPersisted = (activeSeries?.points.length ?? 0) > 0;
    const winDownGb =
      hasPersisted && activeSeries ? activeSeries.totalDownBytes / (1024 * 1024 * 1024) : undefined;
    const winUpGb =
      hasPersisted && activeSeries ? activeSeries.totalUpBytes / (1024 * 1024 * 1024) : undefined;

    return (
      <div role="tabpanel" aria-label={tr("终端详情")} className="flex min-h-0 flex-1 flex-col">
        <ClientDetailView
          source={source}
          client={activeClient}
          snap={snap}
          compact={compact}
          modalTab={modalTab}
          tpWindow={tpWindow}
          seriesWindow={seriesWindow}
          auditWindow={auditWindow}
          activeSeries={activeSeries}
          winDownGb={winDownGb}
          winUpGb={winUpGb}
          recentLogs={recentLogs}
          recentDomains={recentDomains}
          onCloseClient={onCloseClient}
          onOpenTimeline={onOpenTimeline && activeClient.mac ? () => onOpenTimeline(activeClient.mac) : undefined}
          onOpenFlows={
            onOpenFlows
              ? (q) => {
                  onOpenFlows(q);
                }
              : undefined
          }
          onModalTabChange={setModalTab}
          onWindowChange={setTpWindow}
        />
      </div>
    );
  }

  return (
    <div role="tabpanel" aria-label={tr("网络终端")} className="flex min-h-0 flex-1 flex-col">
      <ClientListView
        source={source}
        onSourceChange={setSource}
        snap={snap}
        compact={compact}
        selectedClientId={selectedClientId}
        onOpenTimeline={onOpenTimeline}
        onSelectClient={onSelectClient}
      />
    </div>
  );
}
