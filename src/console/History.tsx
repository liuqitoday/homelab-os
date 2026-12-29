import { useContext, useState } from "react";
import { CapsuleSeg } from "../components/v5/UniFiPrimitives";
import { LiveRefresh } from "../engine/visiblePolling";
import { tr } from "../i18n";
import { useCollector, type Traffic } from "../engine/collector";
import { fmtBytes } from "../lib/format";
import { Devices, Usage, Pair } from "./Traffic";
import "./console.css";

const windows = [
  { id: "60", label: tr("1 小时") },
  { id: "1440", label: tr("24 小时") },
  { id: "7d", label: tr("7 天") },
  { id: "30d", label: tr("30 天") },
  { id: "month", label: tr("月累计") },
  { id: "range", label: tr("自定义") },
] as const;
type WindowKey = (typeof windows)[number]["id"];
export function History({
  revision = 0,
  mac = "",
}: {
  revision?: number;
  mac?: string;
}) {
  const live = useContext(LiveRefresh);
  const [period, setPeriod] = useState<WindowKey>("7d");
  const [end, selectEnd] = useState("");
  const [start, selectStart] = useState("");
  const range = period === "range";
  const days = (Date.parse(end) - Date.parse(start)) / 86400000 + 1;
  const validDates =
    start.length === 10 && end.length === 10 && Number.isFinite(days);
  const invalid = range && (!validDates || days < 1 || days > 366);
  const archive = period === "month";
  const daily = range || period.endsWith("d");
  const path = range
    ? "history?start=" + start + "&end=" + end
    : archive
      ? end || "current"
      : daily
        ? "history?days=" + period.slice(0, -1) + (end ? "&end=" + end : "")
        : "samples?minutes=" +
          period +
          (end
            ? "&end=" + (Date.parse(end + "T00:00:00+08:00") / 1000 + 86400)
            : "");
  const result = useCollector<Traffic>(
    invalid ? "" : "traffic/" + path,
    end || !live ? 0 : 300000,
    revision,
  );
  const data = result?.data;
  const traffic =
    mac && data
      ? {
          ...data,
          devices: data.devices.filter(
            (d) => d.mac.toUpperCase() === mac.toUpperCase(),
          ),
        }
      : data;
  const label = archive
    ? tr("月累计")
    : daily
      ? tr("每日流量")
      : period === "1440"
        ? tr("每小时流量")
        : tr("近 1 小时流量");
  return (
    <>
      <div className="hc-window">
        <CapsuleSeg
          value={period}
          options={windows}
          onChange={(key) => {
            if (key === "range") {
              const last =
                (end.length === 10 && end) ||
                new Date(Date.now() + 8 * 3600000).toISOString().slice(0, 10);
              selectEnd(last);
              selectStart(
                new Date(
                  Math.max(
                    Date.parse("0001-01-01"),
                    Date.parse(last) - 6 * 86400000,
                  ),
                )
                  .toISOString()
                  .slice(0, 10),
              );
            }
            setPeriod(key);
          }}
          ariaLabel={tr("统计时段")}
        />
        <div className={range ? "hc-dates hc-range" : "hc-dates"}>
          {range && (
            <>
              <input
                className="u5-input"
                type="date"
                max="9999-12-31"
                value={start}
                aria-label={tr("开始日期")}
                onChange={(e) => selectStart(e.target.value)}
              />
              <span>{tr("至")}</span>
            </>
          )}
          <input
            className="u5-input"
            type="date"
            max="9999-12-31"
            value={end}
            aria-label={tr("截止日期")}
            onChange={(e) => selectEnd(e.target.value)}
          />
          <button
            className="u5-btn u5-btn-ghost"
            disabled={!end}
            onClick={() => {
              selectEnd("");
              if (range) setPeriod("7d");
            }}
          >
            {tr("最新")}
          </button>
        </div>
      </div>
      {invalid ? (
        <div className="hc-empty" role="status">
          {!validDates
            ? tr("请选择起止日期")
            : days < 1
              ? tr("开始日期不能晚于截止日期")
              : tr("最多选择 366 天")}
        </div>
      ) : (
        <>
          {mac ? null : archive ? (
            <section className="u5-m-card hc-chart">
              <header>
                <h2>{label}</h2>
                <small>{traffic?.date || "—"}</small>
              </header>
              <Pair up={fmtBytes(traffic?.tx)} down={fmtBytes(traffic?.rx)} />
              <footer>{tr("含 DROP 尝试流量")}</footer>
            </section>
          ) : (
            <Usage
              key={path}
              title={label}
              traffic={traffic}
              failed={result?.failed}
            />
          )}
          <Devices
            title={tr("设备流量")}
            traffic={traffic}
            failed={result?.failed}
          />
        </>
      )}
    </>
  );
}
