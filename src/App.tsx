import { isConsoleEntry } from "./lib/appBase";
import { tr } from "./i18n/index.ts";
import { Suspense, lazy, memo, useCallback, useEffect, useState, type ReactNode } from "react";
import { LiveRefresh } from "./engine/visiblePolling";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { StatusPulseDot } from "./components/ui/Primitives";
import { N150Defs } from "./components/N150Defs";
import type { SearchTarget } from "./components/GlobalSearch";
import { UniFiShell, type TopTabItem, type V5Module } from "./components/v5/UniFiShell";
import { AuthGate } from "./components/v5/AuthGate";
import { CapsuleSeg, OutlineSeg } from "./components/v5/UniFiPrimitives";
import type { ProxySubTab } from "./components/v5/ProxyV5";
import type { SpeedMode } from "./components/v5/SpeedV5";
import type { ConsoleDestination } from "./components/v5/MobileConsoleV6";
import { useCompactLayout } from "./hooks/useCompactLayout";
import { useAuth } from "./hooks/useAuth";
import { useTheme } from "./hooks/useTheme";
import { useRouter, type AppRoute } from "./hooks/useRouter";
import { telemetryStore, useTelemetryControl } from "./store/telemetryStore";

// Route-level code splitting for every heavy console module
const loadOverview = () => import("./components/v5/OverviewV5");
const PortHistory = lazy(() => import("./features/topology/PortHistory").then((m) => ({ default: m.PortHistory })));
const loadTopology = () => import("./components/v5/TopologyV5");
const loadClients = () => import("./components/v5/ClientsV5");
const loadTimeline = () => import("./features/timeline/TimelineView");
const loadProxy = () => import("./components/v5/ProxyV5");
const loadConsole = () => import("./components/v5/MobileConsoleV6");
const loadSpeed = () => import("./components/v5/SpeedV5");
const loadDocker = () => import("./features/docker/DockerView");

const MODULE_PRELOADERS = {
  overview: loadOverview,
  topology: loadTopology,
  clients: loadClients,
  timeline: loadTimeline,
  proxy: loadProxy,
  console: loadConsole,
  speed: loadSpeed,
  docker: loadDocker,
} satisfies Partial<Record<V5Module, () => Promise<unknown>>>;

const OverviewV5 = lazy(() => loadOverview().then((m) => ({ default: m.OverviewV5 })));
const TopologyV5 = lazy(() => loadTopology().then((m) => ({ default: m.TopologyV5 })));
const ClientsV5 = lazy(() => loadClients().then((m) => ({ default: m.ClientsV5 })));
const TrafficHistory = lazy(() => import("./console/History").then((m) => ({ default: m.History })));
const TimelineView = lazy(() => loadTimeline().then((m) => ({ default: m.TimelineView })));
const ProxyV5 = lazy(() => loadProxy().then((m) => ({ default: m.ProxyV5 })));
const MobileConsoleV6 = lazy(() => loadConsole().then((m) => ({ default: m.MobileConsoleV6 })));
const SpeedV5 = lazy(() => loadSpeed().then((m) => ({ default: m.SpeedV5 })));
const DockerV5 = lazy(() => loadDocker().then((m) => ({ default: m.DockerV5 })));

const MODULE_TABS = {
  overview: [{ id: "dashboard", label: tr("网络概览") }],
  topology: [
    { id: "flow", label: tr("拓扑图") },
    { id: "ports", label: tr("端口历史") },
    { id: "events", label: tr("事件回看") },
  ],
  clients: [{ id: "list", label: tr("网络终端") }],
  timeline: [{ id: "main", label: tr("时光机") }],
  proxy: [
    { id: "overview", label: tr("全球流向") },
    { id: "policy", label: tr("分流策略") },
    { id: "flows", label: tr("实时连接") },
  ],
  console: [{ id: "main", label: tr("控制台") }],
  speed: [{ id: "main", label: tr("即时测速") }],
  docker: [
    { id: "main", label: tr("服务器概览") },
    { id: "containers", label: tr("容器") },
    { id: "storage", label: tr("存储") },
  ],
} satisfies Partial<Record<V5Module, TopTabItem[]>>;

function tabsFor(module: V5Module): TopTabItem[] {
  return MODULE_TABS[module as keyof typeof MODULE_TABS] ?? MODULE_TABS.overview;
}

const SPEED_MODE_OPTIONS: Array<{ id: SpeedMode; label: string }> = [
  { id: "wan", label: tr("外网") },
  { id: "lan", label: tr("内网") },
  { id: "proxy", label: tr("代理") },
];

interface ActiveModuleViewProps {
  route: AppRoute;
  liveActive: boolean;
  flowInitialQuery: string;
  speedMode: SpeedMode;
  speedModes: ReactNode;
  onNavigate: (next: Partial<AppRoute>) => void;
  onSelectModule: (mod: V5Module, tab?: string) => void;
  onSelectTab: (tab: string) => void;
  onOpenClient: (id: string) => void;
  onCloseClient: () => void;
  onOpenTimeline: (mac?: string) => void;
  onSetFlowInitialQuery: (q: string) => void;
  onMobileConsoleNav: (dest: ConsoleDestination) => void;
  onSpeedRunningChange: (running: boolean) => void;
}

const ActiveModuleView = memo(function ActiveModuleView({
  route,
  liveActive,
  flowInitialQuery,
  speedMode,
  speedModes,
  onNavigate,
  onSelectModule,
  onSelectTab,
  onOpenClient,
  onCloseClient,
  onOpenTimeline,
  onSetFlowInitialQuery,
  onMobileConsoleNav,
  onSpeedRunningChange,
}: ActiveModuleViewProps) {
  const activeModule = route.module;

  switch (activeModule) {
    case "overview":
      return (
        <OverviewV5
          onOpenClients={() => onSelectModule("clients")}
          onOpenClientDetail={onOpenClient}
          onOpenTopology={() => onSelectModule("topology", "flow")}
          onOpenProxy={() => onSelectModule("proxy")}
          onOpenDocker={() => onSelectModule("docker")}
          onOpenEvents={() => onOpenTimeline()}
        />
      );
    case "topology":
      return (
        <>
          <div className="mx-[14px] mt-3 md:hidden">
            <OutlineSeg value={route.tab} options={MODULE_TABS.topology} onChange={onSelectTab} className="w-full [&>button]:flex-1" />
          </div>
          {route.tab === "ports" ? <PortHistory /> : route.tab === "events" ? (
            <TimelineView mac={route.policyMac} onSelectMac={(mac) => onNavigate({ policyMac: mac ?? "" })}
              onSelectClient={onOpenClient} onBack={() => onSelectTab("flow")} topology />
          ) : <TopologyV5 onSelectClient={onOpenClient} />}
        </>
      );
    case "clients":
      return (
        <ClientsV5
          live={liveActive}
          selectedClientId={route.clientId}
          onSelectClient={onOpenClient}
          onCloseClient={onCloseClient}
          onOpenTimeline={onOpenTimeline}
          onOpenFlows={(clientQuery?: string) => {
            onSetFlowInitialQuery(clientQuery ?? "");
            onNavigate({ module: "proxy", tab: "flows", clientId: null });
          }}
        />
      );
    case "timeline":
      if (isConsoleEntry()) {
        return (
          <div className="hc hc-panel hc-stack u5-pane-scroll flex-1 p-[14px] md:p-5">
            <TrafficHistory mac={route.policyMac} />
          </div>
        );
      }
      return (
        <TimelineView
          mac={route.policyMac}
          onSelectMac={onOpenTimeline}
          onSelectClient={onOpenClient}
          onBack={() => onSelectModule("console")}
        />
      );
    case "proxy":
      return (
        <ProxyV5
          subTab={route.tab as ProxySubTab}
          initialFlowQuery={flowInitialQuery}
          onSubTabChange={(t) => onSelectTab(t)}
        />
      );
    case "console":
      return <MobileConsoleV6 onNavigate={onMobileConsoleNav} />;
    case "speed":
      return (
        <SpeedV5
          mode={speedMode}
          modePicker={speedModes}
          onRunningChange={onSpeedRunningChange}
        />
      );
    case "docker":
      return <DockerV5 tab={route.tab} onSelectTab={onSelectTab} />;
    default:
      return null;
  }
});

export function App() {
  const compact = useCompactLayout();
  const { authState, unlock, retry } = useAuth(true);
  const { route, routeKey, navigate, selectModule, selectTab, openClient, closeClient, openTimeline } = useRouter();
  const { liveReady, liveOffline, live, pausedForSpeed, freshness } = useTelemetryControl();
  const [flowInitialQuery, setFlowInitialQuery] = useState("");

  const activeModule = route.module;
  const { dark, toggleTheme } = useTheme();

  const needsFullTelemetry = activeModule === "proxy" || activeModule === "clients";
  useEffect(() => {
    telemetryStore.setNeedsFull(needsFullTelemetry);
  }, [needsFullTelemetry]);

  useEffect(() => {
    return telemetryStore.startPolling(authState === "authenticated" && live && !pausedForSpeed);
  }, [authState, live, pausedForSpeed]);

  useEffect(() => {
    if (authState !== "authenticated") return;
    const preload = async () => {
      try {
        await MODULE_PRELOADERS[activeModule as keyof typeof MODULE_PRELOADERS]?.();
      } catch (err) {
        void err;
      }
    };
    void preload();
  }, [authState, activeModule]);

  const goToSearchTarget = useCallback(
    (target: SearchTarget) => {
      if (target.kind === "device") {
        openClient(target.clientId);
        return;
      }
      selectModule(target.module, target.tab);
    },
    [openClient, selectModule],
  );

  const handleMobileConsoleNav = useCallback(
    (dest: ConsoleDestination) => {
      if (dest === "topology") selectModule("topology", "flow");
      else if (dest === "clients") selectModule("clients", "list");
      else selectModule(dest);
    },
    [selectModule],
  );

  const handleSpeedRunningChange = useCallback((running: boolean) => {
    telemetryStore.setPausedForSpeed(running);
  }, []);

  const speedMode = (route.module === "speed" ? route.tab : "wan") as SpeedMode;
  const speedModes =
    activeModule === "speed" &&
    (compact ? (
      <OutlineSeg<SpeedMode>
        ariaLabel={tr("测速模式")}
        className="u5-speed-modes"
        value={speedMode}
        onChange={(m) => selectTab(m)}
        options={SPEED_MODE_OPTIONS}
      />
    ) : (
      <CapsuleSeg<SpeedMode>
        className="u5-speed-modes"
        value={speedMode}
        onChange={(m) => selectTab(m)}
        options={SPEED_MODE_OPTIONS}
      />
    ));

  if (authState === "checking") {
    return <div className="min-h-dvh w-full bg-[var(--u5-canvas)]" />;
  }
  if (authState === "locked") {
    return <AuthGate onUnlocked={unlock} />;
  }
  if (authState === "offline") {
    return (
      <div className="flex min-h-dvh w-full flex-col items-center justify-center gap-3 bg-[var(--u5-canvas)] px-6 text-center text-[var(--u5-ink)]">
        <div className="text-[length:var(--u5-fs-md)] font-semibold">{tr("无法连接网关")}</div>
        <button type="button" onClick={retry} className="u5-btn u5-btn-primary">
          {tr("重试连接")}
        </button>
      </div>
    );
  }

  const liveActive = live && !liveOffline && !pausedForSpeed;
  const activeTabs = tabsFor(activeModule);

  return (
    <>
      <N150Defs />
      <UniFiShell
        activeModule={activeModule}
        onSelectModule={(mod) => selectModule(mod)}
        tabs={activeTabs}
        activeTab={activeTabs.length === 1 ? activeTabs[0].id : route.tab}
        onSelectTab={(tab) => selectTab(tab)}
        live={live}
        liveOffline={liveOffline}
        freshness={freshness}
        pausedForSpeed={pausedForSpeed}
        onToggleLive={telemetryStore.toggleLive}
        dark={dark}
        onToggleTheme={toggleTheme}
        onSearchGo={goToSearchTarget}
      >
        {!liveReady ? (
          <div className="flex min-h-[60vh] flex-col items-center justify-center gap-2 p-8 text-[length:var(--u5-fs-base)] text-[var(--u5-ink-3)]">
            <StatusPulseDot tone={liveOffline ? "amber" : "green"} pulse={!liveOffline} />
            <span>{liveOffline ? tr("无法连接主路由，正在重试…") : tr("正在读取实时遥测…")}</span>
          </div>
        ) : (
          <LiveRefresh.Provider value={liveActive}>
            <ErrorBoundary key={activeModule} resetKey={routeKey}>
              <Suspense
                fallback={
                  <div className="flex min-h-[40vh] items-center justify-center text-[length:var(--u5-fs-base)] text-[var(--u5-ink-3)]">
                    {tr("加载中…")}
                  </div>
                }
              >
                <div
                  role="tabpanel"
                  aria-label={activeTabs.find((t) => t.id === route.tab)?.label ?? activeTabs[0].label}
                  className="flex min-h-0 min-w-0 flex-1 flex-col"
                >
                  <ActiveModuleView
                    route={route}
                    liveActive={liveActive}
                    flowInitialQuery={flowInitialQuery}
                    speedMode={speedMode}
                    speedModes={speedModes}
                    onNavigate={navigate}
                    onSelectModule={selectModule}
                    onSelectTab={selectTab}
                    onOpenClient={openClient}
                    onCloseClient={closeClient}
                    onOpenTimeline={openTimeline}
                    onSetFlowInitialQuery={setFlowInitialQuery}
                    onMobileConsoleNav={handleMobileConsoleNav}
                    onSpeedRunningChange={handleSpeedRunningChange}
                  />
                </div>
              </Suspense>
            </ErrorBoundary>
          </LiveRefresh.Provider>
        )}
      </UniFiShell>
    </>
  );
}

export default App;
