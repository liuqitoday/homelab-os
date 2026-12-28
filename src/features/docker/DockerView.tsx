import { tr } from "../../i18n/index.ts";
import { useMemo, useState } from "react";
import type { NetworkSnapshot } from "../../types/network";
import { useCompactLayout } from "../../hooks/useCompactLayout";
import { hasDockerObservation } from "../../engine/liveAdapter";
import { shallowEqual, useTelemetrySlice, type TelemetryState } from "../../store/telemetryStore";
import { IconSearch as Search } from "../../components/v5/KubaiIcons";
import { CapsuleSeg, MobileGlassHeader, OutlineSeg } from "../../components/v5/UniFiPrimitives";
import { ServerSummary } from "./ServerSummary";
import { DockerContainerList, isDockerStoppedStatus } from "./DockerContainerList";
import { DockerContainerDetail } from "./DockerContainerDetail";

const selectDocker = (s: TelemetryState) => ({
  server: s.snap.server,
  containers: s.snap.docker,
  available: s.snap.dockerAvailable,
});

export interface DockerV5Props {
  snap?: NetworkSnapshot;
  tab?: string;
  onSelectTab?: (tab: string) => void;
}

export function DockerV5({ snap, tab = "containers", onSelectTab }: DockerV5Props) {
  const storeDocker = useTelemetrySlice(selectDocker, shallowEqual);
  const docker = snap ? snap.docker : storeDocker.containers;
  const dockerAvailable = hasDockerObservation(snap ? snap.dockerAvailable : storeDocker.available, docker);
  const compact = useCompactLayout();
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<"all" | "running" | "stopped">("all");
  const [selectedId, setSelectedId] = useState<string | null>(null);

  const running = docker.filter((c) => c.status === "running");
  const runningCount = running.length;
  const cpuKnown = running.length > 0 && running.every((c) => typeof c.cpuPct === "number");
  const memKnown = running.length > 0 && running.every((c) => typeof c.memMb === "number");
  const totalCpu = cpuKnown ? running.reduce((sum, c) => sum + (c.cpuPct ?? 0), 0) : undefined;
  const totalMemMb = memKnown ? running.reduce((sum, c) => sum + (c.memMb ?? 0), 0) : undefined;

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return docker.filter((c) => {
      if (filter === "running" && c.status !== "running") return false;
      if (filter === "stopped" && !isDockerStoppedStatus(c.status)) return false;
      if (q) {
        const hay = `${c.name} ${c.image} ${c.stack} ${c.role} ${c.ports}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [docker, query, filter]);

  const active = useMemo(
    () => (selectedId ? (docker.find((c) => c.id === selectedId) ?? null) : null),
    [selectedId, docker],
  );

  return (
    <div className="u5-pane-scroll mx-auto flex min-h-0 w-full max-w-[1440px] flex-1 flex-col gap-3.5 px-[14px] py-3 md:gap-5 md:p-5">
      {compact && (
        <MobileGlassHeader
          title={tr("服务器")}
          right={
            <button
              type="button"
              onClick={() => window.dispatchEvent(new CustomEvent("homelab:open-search"))}
              aria-label={tr("全局搜索")}
              className="u5-glass-btn"
            >
              <Search size={17} strokeWidth={1.9} />
            </button>
          }
        />
      )}

      {compact && onSelectTab && (
        <OutlineSeg
          ariaLabel={tr("服务器")}
          value={tab}
          onChange={onSelectTab}
          options={[
            { id: "main", label: tr("概览") },
            { id: "containers", label: tr("容器") },
            { id: "storage", label: tr("存储") },
          ]}
        />
      )}
      {tab !== "containers" && (
        <ServerSummary status={snap ? snap.server : storeDocker.server} storage={tab === "storage"} />
      )}
      {tab !== "storage" &&
        (!dockerAvailable ? (
          <div role="status" className="u5-m-card p-5 text-center text-[var(--u5-ink-2)]">
            {tr("容器数据不可用")}
          </div>
        ) : (
          <>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex flex-wrap items-center gap-3 sm:gap-4">
                {!compact && tab === "main" && (
                  <span className="u5-sec-title whitespace-nowrap">{tr("容器服务")}</span>
                )}
                <span
                  className={`u5-mono whitespace-nowrap text-[length:var(--u5-fs-sm)] font-medium ${
                    runningCount > 0 && runningCount === docker.length
                      ? "text-[var(--u5-ok)]"
                      : "text-[var(--u5-ink-2)]"
                  }`}
                >
                  {tr("{0}/{1} 运行中", runningCount, docker.length)}
                </span>
                <span className="u5-mono whitespace-nowrap text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">
                  CPU {totalCpu === undefined ? "—" : `${totalCpu.toFixed(1)}%`}
                </span>
                <span className="u5-mono whitespace-nowrap text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">
                  {tr(
                    "内存 {0}",
                    totalMemMb === undefined
                      ? "—"
                      : totalMemMb >= 1024
                        ? `${(totalMemMb / 1024).toFixed(2)} GB`
                        : `${Math.round(totalMemMb)} MB`,
                  )}
                </span>
              </div>

              {tab === "containers" ? (
                <div className="flex w-full flex-col gap-2 sm:w-auto sm:flex-row sm:flex-wrap sm:items-center">
                  {compact ? (
                    <OutlineSeg
                      ariaLabel={tr("容器状态筛选")}
                      value={filter}
                      onChange={setFilter}
                      options={[
                        { id: "all", label: tr("全部") },
                        { id: "running", label: tr("运行中") },
                        { id: "stopped", label: tr("已停止") },
                      ]}
                    />
                  ) : (
                    <CapsuleSeg
                      value={filter}
                      onChange={setFilter}
                      options={[
                        { id: "all", label: tr("全部") },
                        { id: "running", label: tr("运行中") },
                        { id: "stopped", label: tr("已停止") },
                      ]}
                    />
                  )}
                  <div className={compact ? "u5-search u5-search-raised w-full" : "u5-search w-full sm:w-[220px]"}>
                    <Search size={compact ? 15 : 13.5} className="shrink-0 text-[var(--u5-ink-3)]" />
                    <input
                      type="search"
                      value={query}
                      onChange={(e) => setQuery(e.target.value)}
                      placeholder={tr("搜索容器 / 镜像")}
                      aria-label={tr("搜索容器")}
                      className={
                        compact
                          ? "w-full bg-transparent text-[length:var(--u5-fs-lg)] text-[var(--u5-ink)] outline-none placeholder:text-[var(--u5-ink-3)]"
                          : undefined
                      }
                    />
                  </div>
                </div>
              ) : (
                <button className="u5-btn u5-btn-ghost" type="button" onClick={() => onSelectTab?.("containers")}>
                  {tr("全部容器")}
                </button>
              )}
            </div>

            <DockerContainerList
              compact={compact}
              containers={
                tab === "main"
                  ? [...docker]
                      .sort(
                        (a, b) =>
                          Number(a.status === "running") - Number(b.status === "running") ||
                          (b.memMb ?? -1) - (a.memMb ?? -1),
                      )
                      .slice(0, 5)
                  : filtered
              }
              onSelect={setSelectedId}
            />
          </>
        ))}
      <DockerContainerDetail active={active} compact={compact} onClose={() => setSelectedId(null)} />
    </div>
  );
}
