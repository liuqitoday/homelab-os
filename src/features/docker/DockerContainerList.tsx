import { tr } from "../../i18n/index.ts";
import type { DockerContainer, DockerContainerStatus } from "../../types/network";
import { fmtMbps } from "../../lib/format";
import { ContainerLogo } from "../../components/ContainerLogo";
import {
  IconExternalLink as ExternalLink,
} from "../../components/v5/KubaiIcons";

export function NetworkRates({ container }: { container: DockerContainer }) {
  const rate = (n?: number) => n == null ? "—" : n > 0 && n < 125 ? `${Math.ceil(n * 8)} bps` : fmtMbps(n * 8 / 1e6);
  return <span className="u5-mono inline-flex flex-wrap gap-x-2 md:flex-col text-[length:var(--u5-fs-xs)]">
    <span className="whitespace-nowrap text-[var(--rate-up)]">↑ {rate(container.upBps)}</span>
    <span className="whitespace-nowrap text-[var(--rate-down)]">↓ {rate(container.downBps)}</span>
  </span>;
}

export function formatDockerUptime(raw?: string): string {
  if (!raw) return "—";
  const cleaned = raw
    .trim()
    .replace(/\s*\((?:healthy|unhealthy|health:\s*starting)\)\s*$/i, "")
    .trim();
  if (!cleaned) return "—";

  const upMatch = cleaned.match(/^Up\s+(?:About\s+)?(?:a|an|(\d+))\s+(second|minute|hour|day|week|month|year)s?$/i);
  if (upMatch) {
    const n = upMatch[1] ? Number(upMatch[1]) : 1;
    const unitMap: Record<string, string> = {
      second: tr("秒"),
      minute: tr("分钟"),
      hour: tr("小时"),
      day: tr("天"),
      week: tr("周"),
      month: tr("个月"),
      year: tr("年"),
    };
    const unit = unitMap[upMatch[2].toLowerCase()] ?? upMatch[2];
    return `${n} ${unit}`;
  }
  if (/^Up\s+Less than a second$/i.test(cleaned)) return tr("刚刚");

  const exitMatch = cleaned.match(/^Exited\s+\(\d+\)\s+(?:About\s+)?(?:a|an|(\d+))\s+(second|minute|hour|day|week|month|year)s?\s+ago$/i);
  if (exitMatch) {
    const n = exitMatch[1] ? Number(exitMatch[1]) : 1;
    const unitMap: Record<string, string> = {
      second: tr("秒"),
      minute: tr("分钟"),
      hour: tr("小时"),
      day: tr("天"),
      week: tr("周"),
      month: tr("个月"),
      year: tr("年"),
    };
    const unit = unitMap[exitMatch[2].toLowerCase()] ?? exitMatch[2];
    return tr("已退出 {0} {1}前", n, unit);
  }
  if (/^Restarting\b/i.test(cleaned)) return tr("重启中");
  if (/^Created$/i.test(cleaned)) return tr("未启动");
  return cleaned;
}

export function dockerStatusLabel(status: DockerContainerStatus): string {
  switch (status) {
    case "running":
      return tr("运行中");
    case "restarting":
      return tr("重启中");
    case "paused":
      return tr("已暂停");
    case "created":
      return tr("未启动");
    case "stopped":
    case "exited":
    case "dead":
      return tr("已停止");
    default:
      return tr("状态未知");
  }
}

export function isDockerStoppedStatus(status: DockerContainerStatus): boolean {
  return status === "stopped" || status === "exited" || status === "dead";
}

function dockerStatusDotClass(status: DockerContainerStatus): string {
  if (status === "running") return "bg-[var(--u5-ok)]";
  if (status === "restarting" || status === "paused") return "bg-[var(--u5-warn)]";
  return "bg-[var(--u5-ink-3)]";
}

export interface DockerContainerListProps {
  compact: boolean;
  containers: DockerContainer[];
  onSelect: (id: string) => void;
}

export function DockerContainerList({
  compact,
  containers,
  onSelect,
}: DockerContainerListProps) {
  if (compact) {
    return (
      <section className="u5-m-card flex flex-col divide-y divide-[var(--u5-border)]">
        {containers.length === 0 ? (
          <div className="py-10 text-center text-[length:var(--u5-fs-base)] text-[var(--u5-ink-3)]">{tr("未找到匹配的容器")}</div>
        ) : (
          containers.map((c) => {
            const running = c.status === "running";
            const statusLabel = dockerStatusLabel(c.status);
            const memText =
              running && typeof c.memMb === "number"
                ? c.memMb >= 1024
                  ? `${(c.memMb / 1024).toFixed(2)} GB`
                  : `${Math.round(c.memMb)} MB`
                : "—";
            return (
              <div key={c.id} className="flex items-center gap-1 pr-2">
                <button
                  type="button"
                  onClick={() => onSelect(c.id)}
                  className="flex min-w-0 flex-1 items-center justify-between gap-2 px-3 py-3 text-left active:bg-[var(--u5-hover)]"
                >
                  <div className="flex min-w-0 flex-1 items-center gap-3">
                    <div className="relative shrink-0">
                      <ContainerLogo name={c.name} image={c.image} size={32} />
                      <span
                        aria-label={statusLabel}
                        className={`absolute -right-0.5 -bottom-0.5 h-2.5 w-2.5 rounded-full border-2 border-[var(--u5-surface)] ${dockerStatusDotClass(c.status)}`}
                      />
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-1.5">
                        <span className="truncate text-[length:var(--u5-fs-base)] font-semibold text-[var(--u5-ink)]">{c.name}</span>
                        {!running && (
                          <span className="u5-badge bg-[var(--u5-subtle)] text-[var(--u5-ink-3)]">
                            {statusLabel}
                          </span>
                        )}
                      </div>
                      <div className="u5-mono mt-0.5 truncate text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{c.image}</div>
                      <NetworkRates container={c} />
                    </div>
                  </div>
                  <div className="u5-mono flex shrink-0 flex-col items-end gap-0.5 text-[length:var(--u5-fs-sm)]">
                    <span className="font-medium text-[var(--u5-ink)]">
                      {running && typeof c.cpuPct === "number" ? `${c.cpuPct.toFixed(1)}%` : "—"}
                    </span>
                    <span className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{memText}</span>
                  </div>
                </button>
                {c.webUrl && (
                  <a
                    href={c.webUrl}
                    target="_blank"
                    rel="noreferrer"
                    title={tr("打开 Web 管理页")}
                    aria-label={tr("打开 {0}", c.name)}
                    className="u5-btn u5-btn-ghost u5-btn-icon shrink-0"
                  >
                    <ExternalLink size={15} />
                  </a>
                )}
              </div>
            );
          })
        )}
      </section>
    );
  }

  return (
    <div className="u5-m-card min-w-0">
      <table className="u5-table u5-containers w-full table-fixed">
        <colgroup>
          <col style={{ width: "26%" }} />
          <col style={{ width: "10%" }} />
          <col style={{ width: "8%" }} />
          <col style={{ width: "10%" }} />
          <col style={{ width: "18%" }} />
          <col style={{ width: "16%" }} />
          <col style={{ width: "12%" }} />
        </colgroup>
        <thead>
          <tr>
            <th>{tr("名称")}</th>
            <th>{tr("状态")}</th>
            <th className="text-right">CPU</th>
            <th className="text-right">{tr("内存")}</th>
            <th>{tr("实时网速")}</th>
            <th>{tr("运行时间")}</th>
            <th className="text-right">{tr("入口")}</th>
          </tr>
        </thead>
        <tbody>
          {containers.length === 0 ? (
            <tr>
              <td colSpan={7} className="py-10 text-center text-[var(--u5-ink-3)]">
                {tr("未找到匹配的容器")}
              </td>
            </tr>
          ) : (
            containers.map((c) => {
              const running = c.status === "running";
              const statusLabel = dockerStatusLabel(c.status);
              return (
                <tr key={c.id} onClick={() => onSelect(c.id)} className="cursor-pointer">
                  <td>
                    <div className="flex min-w-0 items-center gap-3">
                      <ContainerLogo name={c.name} image={c.image} size={30} />
                      <div className="min-w-0 flex-1">
                        <button type="button" className="block max-w-full truncate text-left font-medium text-[var(--u5-ink)]" title={c.name}>{c.name}</button>
                        <div
                          className="u5-mono block max-w-full truncate text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]"
                          title={c.image}
                        >
                          {c.image}
                        </div>
                      </div>
                    </div>
                  </td>
                  <td>
                    <span
                      className={`u5-badge ${
                        running
                          ? "bg-[var(--u5-ok-soft)] text-[var(--u5-ok)]"
                          : "bg-[var(--u5-subtle)] text-[var(--u5-ink-3)]"
                      }`}
                    >
                      {statusLabel}
                    </span>
                  </td>
                  <td className="u5-mono whitespace-nowrap text-right">
                    {running && typeof c.cpuPct === "number" ? `${c.cpuPct.toFixed(1)}%` : "—"}
                  </td>
                  <td className="u5-mono whitespace-nowrap text-right">
                    {running && typeof c.memMb === "number"
                      ? c.memMb >= 1024
                        ? `${(c.memMb / 1024).toFixed(2)} GB`
                        : `${Math.round(c.memMb)} MB`
                      : "—"}
                  </td>
                  <td><NetworkRates container={c} /></td>
                  <td className="u5-mono whitespace-nowrap text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]" title={c.uptime}>
                    {formatDockerUptime(c.uptime)}
                  </td>
                  <td className="text-right">
                    <div className="inline-flex items-center justify-end" onClick={(e) => e.stopPropagation()}>
                      {c.webUrl ? (
                        <a
                          href={c.webUrl}
                          target="_blank"
                          rel="noreferrer"
                          title={tr("打开 Web 管理页")}
                          aria-label={tr("打开 {0}", c.name)}
                          className="u5-btn u5-btn-ghost u5-btn-icon"
                        >
                          <ExternalLink size={13} />
                        </a>
                      ) : (
                        <span aria-hidden="true" className="inline-block h-7 w-7 shrink-0" />
                      )}
                    </div>
                  </td>
                </tr>
              );
            })
          )}
        </tbody>
      </table>
    </div>
  );
}
