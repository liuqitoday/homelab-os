import { useContext, useEffect, useState } from "react";
import { fetchLivePortHistory, type LivePortHistoryPoint, type LivePortHistoryResponse } from "../../engine/api/telemetryApi";
import { LiveRefresh, pollVisible } from "../../engine/visiblePolling";
import { DualAreaChart } from "../../components/v5/UniFiPrimitives";
import { useTelemetrySlice } from "../../store/telemetryStore";
import { fmtBytes } from "../../lib/format";
import { tr } from "../../i18n";

export function portMbps(p: LivePortHistoryPoint, key: "rxBytes" | "txBytes", step: number) {
  const bytes = p[key];
  const duration = p.durationSec ?? step;
  return bytes == null || duration <= 0 ? -1 : (bytes * 8) / 1e6 / duration;
}

export function PortHistory() {
  const ports = useTelemetrySlice((s) => s.snap.ports);
  const [report, setReport] = useState<LivePortHistoryResponse | null>();
  const live = useContext(LiveRefresh);
  useEffect(() => {
    let controller: AbortController | undefined;
    const stop = pollVisible(async () => {
      const current = new AbortController();
      controller = current;
      const data = await fetchLivePortHistory(current.signal);
      if (!current.signal.aborted) setReport(data);
    }, () => controller?.abort(), 60000, live);
    return () => { controller?.abort(); stop(); };
  }, [live]);
  return (
    <div className="u5-pane-scroll grid content-start gap-4 p-[14px] md:p-5 xl:grid-cols-2">
      {!report?.ports.length && <div role="status" className="py-12 text-center text-[var(--u5-ink-3)] xl:col-span-2">
        {report === undefined ? tr("读取中…") : tr("暂无端口采样")}
      </div>}
      {report?.ports.map((p) => {
        const port = ports.find((v) => v.id.toLowerCase() === p.id.toLowerCase());
        const lan = port?.role === "LAN";
        const up = lan ? "rxBytes" : "txBytes";
        const down = lan ? "txBytes" : "rxBytes";
        return (
          <section key={p.id} className="u5-m-card min-w-0 p-4">
            <header className="flex items-center justify-between text-[length:var(--u5-fs-md)]">
              <h2 className="font-semibold">{port?.label || p.id}</h2>
              <span className="text-[var(--u5-ink-3)]">{tr("近 24 小时已测流量")}</span>
            </header>
            <div className="u5-mono my-4 grid grid-cols-2 text-center font-semibold">
              <span className="text-[var(--rate-up)]">↑ {fmtBytes(lan ? p.totalRxBytes : p.totalTxBytes)}</span>
              <span className="text-[var(--rate-down)]">↓ {fmtBytes(lan ? p.totalTxBytes : p.totalRxBytes)}</span>
            </div>
            <DualAreaChart height={200} stretch
              downSeries={p.points.map((v) => portMbps(v, down, report.stepSec))}
              upSeries={p.points.map((v) => portMbps(v, up, report.stepSec))}
              timeLabels={p.points.map((v) => v.label)}
              xLabels={[p.points[0]?.label, p.points[Math.floor(p.points.length / 2)]?.label, p.points.at(-1)?.label ?? ""]}
            />
          </section>
        );
      })}
    </div>
  );
}
