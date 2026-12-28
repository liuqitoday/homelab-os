import { tr } from "../../i18n/index.ts";
import type { DockerContainer } from "../../types/network";
import { ContainerLogo } from "../../components/ContainerLogo";
import { CenteredModal, ModalHeader } from "../../components/v5/UniFiPrimitives";
import { IconExternalLink as ExternalLink } from "../../components/v5/KubaiIcons";
import { dockerStatusLabel, formatDockerUptime } from "./DockerContainerList";

export interface DockerContainerDetailProps {
  active: DockerContainer | null;
  compact: boolean;
  onClose: () => void;
}

export function DockerContainerDetail({ active, compact, onClose }: DockerContainerDetailProps) {
  return (
    <CenteredModal open={Boolean(active)} onClose={onClose} maxWidth={780}>
      {active && (() => {
        const memLabel =
          typeof active.memMb === "number"
            ? active.memMb >= 1024
              ? `${(active.memMb / 1024).toFixed(2)} GB`
              : `${Math.round(active.memMb)} MB`
            : "—";
        const memLimitLabel =
          typeof active.memLimitMb === "number" && active.memLimitMb > 0
            ? active.memLimitMb >= 1024
              ? `${(active.memLimitMb / 1024).toFixed(1)} GB`
              : `${Math.round(active.memLimitMb)} MB`
            : "—";
        return (
          <>
            <ModalHeader
              icon={<ContainerLogo name={active.name} image={active.image} size={34} />}
              title={active.name}
              subtitle={
                <span className="block whitespace-normal [overflow-wrap:anywhere]">
                  {active.image || "—"}  {active.ports || active.network || "—"}
                </span>
              }
              badge={
                <span
                  className={`u5-badge ${
                    active.status === "running"
                      ? "bg-[var(--u5-ok-soft)] text-[var(--u5-ok)]"
                      : "bg-[var(--u5-subtle)] text-[var(--u5-ink-3)]"
                  }`}
                >
                  {dockerStatusLabel(active.status)}
                </span>
              }
              actions={
                active.webUrl ? (
                  <a
                    href={active.webUrl}
                    target="_blank"
                    rel="noreferrer"
                    className="u5-btn u5-btn-secondary"
                  >
                    <ExternalLink size={12} />
                    {tr("访问##打开")}
                  </a>
                ) : undefined
              }
              onClose={onClose}
            />

            <div className={`overflow-y-auto px-5 pb-5 ${compact ? "max-h-[min(620px,76vh)]" : "max-h-[min(620px,72vh)]"}`}>
              <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
                <div className="u5-tile-soft p-3">
                  <div className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("CPU 占用")}</div>
                  <div className="u5-mono mt-1 text-[length:var(--u5-fs-lg)] font-semibold text-[var(--u5-ink)]">
                    {active.status === "running" && typeof active.cpuPct === "number" ? `${active.cpuPct.toFixed(1)}%` : "—"}
                  </div>
                </div>
                <div className="u5-tile-soft p-3">
                  <div className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("内存 / 上限")}</div>
                  <div className="u5-mono mt-1 text-[length:var(--u5-fs-lg)] font-semibold text-[var(--u5-ink)]">
                    {active.status === "running" ? memLabel : "—"}
                  </div>
                  <div className="u5-mono text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("上限 {0}", memLimitLabel)}</div>
                </div>
                <div className="u5-tile-soft p-3">
                  <div className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("网络 / 端口")}</div>
                  <div
                    className="u5-mono mt-1 truncate text-[length:var(--u5-fs-base)] font-semibold text-[var(--u5-ink)]"
                    title={active.ports || active.network}
                  >
                    {active.network || "—"}
                  </div>
                  <div className="u5-mono truncate text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]" title={active.ports}>
                    {active.ports || "—"}
                  </div>
                </div>
                <div className="u5-tile-soft p-3">
                  <div className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("运行时长")}</div>
                  <div
                    className="u5-mono mt-1 truncate text-[length:var(--u5-fs-base)] font-semibold text-[var(--u5-ink)]"
                    title={active.uptime}
                  >
                    {formatDockerUptime(active.uptime)}
                  </div>
                  <div className="u5-mono [overflow-wrap:anywhere] text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">
                    {active.role || active.stack || tr("Docker 容器")}
                  </div>
                </div>
              </div>

              <section className="mt-4 border-t border-[var(--u5-hairline)] pt-4">
                <div className="mb-2 text-[length:var(--u5-fs-sm)] font-semibold text-[var(--u5-ink)]">{tr("配置与挂载")}</div>
                <dl className="grid grid-cols-[88px_minmax(0,1fr)] gap-y-2 text-[length:var(--u5-fs-sm)]">
                  <dt className="text-[var(--u5-ink-3)]">{tr("镜像版本")}</dt>
                  <dd className="u5-mono break-all text-[var(--u5-ink)]">{active.image || "—"}</dd>
                  <dt className="text-[var(--u5-ink-3)]">{tr("网络模式")}</dt>
                  <dd className="u5-mono text-[var(--u5-ink)]">{active.network || "—"}</dd>
                  <dt className="text-[var(--u5-ink-3)]">{tr("端口映射")}</dt>
                  <dd className="u5-mono break-all text-[var(--u5-ink)]">{active.ports || "—"}</dd>
                  <dt className="text-[var(--u5-ink-3)]">{tr("容器角色")}</dt>
                  <dd className="[overflow-wrap:anywhere] text-[var(--u5-ink)]">{active.role || active.stack || "—"}</dd>
                  <dt className="text-[var(--u5-ink-3)]">{tr("容器 ID")}</dt>
                  <dd className="u5-mono break-all text-[var(--u5-ink)]">{active.id}</dd>
                </dl>

                {active.volumes && active.volumes.length > 0 && (
                  <div className="mt-4 border-t border-[var(--u5-hairline)] pt-3">
                    <div className="mb-1.5 text-[length:var(--u5-fs-sm)] font-semibold text-[var(--u5-ink-2)]">
                      {tr("挂载卷 ({0})", active.volumes.length)}
                    </div>
                    <div className="flex flex-col gap-1">
                      {active.volumes.map((v) => (
                        <div
                          key={v}
                          className="u5-mono break-all rounded-[var(--u5-r-xs)] bg-[var(--u5-subtle)] px-2.5 py-1 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink)]"
                        >
                          {v}
                        </div>
                      ))}
                    </div>
                  </div>
                )}
              </section>
            </div>
          </>
        );
      })()}
    </CenteredModal>
  );
}
