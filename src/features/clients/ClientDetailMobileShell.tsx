import { tr } from "../../i18n/index.ts";
import {
  IconExternalLink as ExternalLink,
  IconHistory as History,
  IconRadio as Radio,
  IconWifi as Wifi,
} from "../../components/v5/KubaiIcons";
import type { ClientDevice } from "../../types/network";
import { HardwareGlyph } from "../../components/HardwareGlyph";
import type { ClientModalTab } from "../../components/v5/ClientDetailLogsPanel";
import type { AuditWindow } from "./useClientLogs";
import { MobileGlassHeader, OutlineSeg, fmtCompactRate, fmtGb } from "../../components/v5/UniFiPrimitives";
import { isValidNum } from "../../lib/format";
import { wifiSignalTextClass } from "../../lib/signalTone";
import { CLIENT_WINDOW_OPTIONS } from "./useClientsHistory";

interface ClientDetailMobileShellProps {
  client: ClientDevice;
  bandLabel: string;
  modalTab: ClientModalTab;
  tpWindow: AuditWindow;
  onCloseClient: () => void;
  onOpenFlows?: (query?: string) => void;
  onOpenTimeline?: () => void;
  onModalTabChange: (tab: ClientModalTab) => void;
  onWindowChange: (win: AuditWindow) => void;
}

export function ClientDetailMobileShell({
  client,
  bandLabel,
  modalTab,
  tpWindow,
  onCloseClient,
  onOpenFlows,
  onOpenTimeline,
  onModalTabChange,
  onWindowChange,
}: ClientDetailMobileShellProps) {
  const hasTotal = isValidNum(client.totalRxGb) || isValidNum(client.totalTxGb);
  const totalVal = hasTotal
    ? (isValidNum(client.totalRxGb) ? client.totalRxGb : 0) + (isValidNum(client.totalTxGb) ? client.totalTxGb : 0)
    : undefined;

  return (
    <>
      <div className="flex min-w-0 flex-col gap-3">
        <MobileGlassHeader
          onBack={onCloseClient}
          backLabel={tr("返回终端列表")}
          right={
            onOpenFlows || onOpenTimeline ? (
              <div className="u5-glass-pill">
                {onOpenTimeline && (
                  <button type="button" onClick={onOpenTimeline} aria-label={tr("查看时间线")} title={tr("查看时间线")}>
                    <History size={16.5} strokeWidth={1.9} />
                  </button>
                )}
                {onOpenFlows && (
                  <button type="button" onClick={() => onOpenFlows(client.ip || client.alias || client.name)} aria-label={tr("查看连接流")} title={tr("查看连接流")}>
                    <ExternalLink size={16} strokeWidth={1.9} />
                  </button>
                )}
              </div>
            ) : undefined
          }
        />

        <div className="flex items-center gap-3 px-1">
          <div className="flex h-12 w-12 shrink-0 items-center justify-center rounded-[var(--u5-r-panel)] bg-[var(--u5-surface)] shadow-[0_1px_3px_rgba(15,23,42,0.05)] dark:shadow-none">
            <HardwareGlyph kind={client.kind} size="md" />
          </div>
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-2">
              <span className="truncate text-[length:var(--u5-fs-lg)] font-semibold tracking-[-0.015em] text-[var(--u5-ink)]">
                {client.alias || client.name}
              </span>
              {client.fixedIp && (
                <span className="u5-badge bg-[var(--u5-blue-soft)] text-[var(--u5-blue)]">
                  {tr("固定 IP")}
                </span>
              )}
            </div>
            <div className="mt-0.5 flex items-center gap-2 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">
              <span className="truncate">{client.model || client.hostname || bandLabel}</span>
              <span
                className={`shrink-0 text-[length:var(--u5-fs-sm)] font-medium ${
                  client.online ? "text-[var(--u5-ok)]" : "text-[var(--u5-ink-3)]"
                }`}
              >
                {client.presenceUnknown ? tr("未知") : client.online ? tr("在线") : tr("离线")}
              </span>
            </div>
          </div>
        </div>

        <section className="u5-m-card flex flex-col gap-3 p-4">
          <div className="flex flex-col gap-2 text-[length:var(--u5-fs-base)]">
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex min-w-0 items-center gap-1.5 font-medium text-[var(--u5-blue)]">
                <Radio size={14} className="shrink-0" />
                <span className="truncate">{client.uplinkLabel || tr("主路由")}</span>
              </span>
              <span className="inline-flex shrink-0 items-center gap-1.5 font-medium text-[var(--u5-blue)]">
                {client.band !== "wired" && <Wifi size={14} />}
                <span>{client.band === "wired" ? tr("有线直连") : client.ssid || bandLabel}</span>
              </span>
            </div>

            <div className="u5-mono flex items-center justify-between gap-2 text-[length:var(--u5-fs-sm)]">
              <span className="text-[var(--u5-ink)]">{client.ip || "—"}</span>
              <span className="truncate text-[var(--u5-ink-2)]">{client.mac || "—"}</span>
            </div>

            {(!client.rates || client.experiencePct != null) && <div className="u5-mono flex items-center justify-between gap-2 text-[length:var(--u5-fs-sm)]">
              {!client.rates && <span className="flex items-center gap-3 font-medium">
                <span className="text-[var(--rate-up)]">↑ {fmtCompactRate(client.txMbps)}</span>
                <span className="text-[var(--rate-down)]">↓ {fmtCompactRate(client.rxMbps)}</span>
              </span>}
              <span className="text-[var(--u5-ink-2)]">
                {client.experiencePct != null ? tr("质量 {0}%", client.experiencePct) : bandLabel}
              </span>
            </div>}

            <div className="u5-mono flex items-center justify-between gap-2 text-[length:var(--u5-fs-sm)]">
              <span className="text-[var(--u5-ink-2)]">
                {bandLabel.replace(/^(2\.4|5)G$/, "$1 GHz")}
                {typeof client.linkSpeedMbps === "number" && client.linkSpeedMbps > 0
                  ? client.band === "wired"
                    ? ` (${client.linkSpeedMbps >= 1000 ? `${client.linkSpeedMbps / 1000} GbE` : `${Math.round(client.linkSpeedMbps)} Mbps`})`
                    : ` (${Math.round(client.linkSpeedMbps)} Mbps)`
                  : ""}
              </span>
              {client.band !== "wired" && typeof client.signalDbm === "number" && client.signalDbm < 0 ? (
                <span className={`inline-flex items-center gap-1.5 font-semibold ${wifiSignalTextClass(client.signalDbm)}`}>
                  <span>{client.signalDbm} dBm</span>
                  <span className="h-2 w-2 rounded-full bg-current opacity-85" />
                </span>
              ) : (
                <span className="u5-mono text-[var(--u5-ink-2)]">
                  {client.online ? tr("累计 {0}", fmtGb(totalVal)) : client.presenceUnknown ? tr("未知") : tr("已离线")}
                </span>
              )}
            </div>
          </div>

        </section>
      </div>

      <div className="flex flex-col gap-2.5">
        <OutlineSeg<ClientModalTab>
          ariaLabel={tr("设备详情与日志切换")}
          value={modalTab}
          onChange={onModalTabChange}
          options={[
            { id: "overview", label: tr("概览") },
            { id: "timeline", label: tr("访问") },
            { id: "events", label: tr("日志") },
            { id: "live", label: "DNS" },
          ]}
        />
        {modalTab !== "live" && (
          <OutlineSeg<AuditWindow>
            ariaLabel={tr("时间范围")}
            value={tpWindow}
            onChange={onWindowChange}
            options={CLIENT_WINDOW_OPTIONS}
          />
        )}
      </div>
    </>
  );
}
