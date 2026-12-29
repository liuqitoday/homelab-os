import { useLayoutEffect, useRef, useState } from "react";
import { HardwareGlyph } from "../components/HardwareGlyph";
import {
  IconArrowUp,
  IconArrowDown,
  IconSearch,
} from "../components/v5/KubaiIcons";
import {
  CapsuleSeg,
  OutlineSeg,
  DualAreaChart,
} from "../components/v5/UniFiPrimitives";
import { useCompactLayout } from "../hooks/useCompactLayout";
import { inferDeviceKind } from "../engine/normalize/clientsAndPorts";
import {
  hourlyPoints,
  rowsFor,
  type Live,
  type Traffic,
  type Point,
  type Client,
} from "../engine/collector";
import { fmtMbps, fmtBytes, formatClock } from "../lib/format";
import { tr } from "../i18n";

export function Pair({ up, down }: { up: string; down: string }) {
  return (
    <div className="hc-pair u5-mono">
      <span aria-label={tr("上传") + " " + up}>
        <IconArrowUp size={16} strokeWidth={2.6} />
        {up}
      </span>
      <span aria-label={tr("下载") + " " + down}>
        <IconArrowDown size={16} strokeWidth={2.6} />
        {down}
      </span>
    </div>
  );
}
export function Wan({ live }: { live?: Live }) {
  const plot = useRef<HTMLDivElement>(null);
  const [slots,setSlots] = useState(0);
  useLayoutEffect(()=>{
    const el=plot.current!;
    const sync=()=>setSlots(Math.max(12,Math.floor((Math.round(el.getBoundingClientRect().width)+1)/3)));
    sync();
    const observer=new ResizeObserver(sync);
    observer.observe(el);
    return ()=>observer.disconnect();
  },[]);
  const recent=live?.series.slice(-slots)??[];
  // Align tooltip timestamps with the exact two-pixel bars, including gaps.
  const series=Array.from({length:slots},(_,i)=>recent[i+recent.length-slots]??null);
  return (
    <section className="u5-m-card hc-chart">
      <header>
        <h2>{tr("实时网速")}</h2>
        <small>WAN / 5 s</small>
      </header>
      <Pair up={fmtMbps(live?.wan?.up)} down={fmtMbps(live?.wan?.down)} />
      <div className="hc-plot" ref={plot}>
        {series.some(Boolean) ? (
          <DualAreaChart
            height={156}
            downSeries={series.map((p) => p?.down ?? -1)}
            upSeries={series.map((p) => p?.up ?? -1)}
            timeLabels={series.map((p) => (p ? formatClock(p.at * 1000) : ""))}
          />
        ) : (
          <small>{tr("暂无采样")}</small>
        )}
      </div>
      <footer>
        {[tr("网关延迟"), tr("外网延迟")].map((label, i) => {
          const ms = i ? live?.internetMs : live?.gatewayMs;
          return (
            <span key={label}>
              {label} <b>{ms == null ? "—" : ms.toFixed(1) + " ms"}</b>
            </span>
          );
        })}
      </footer>
    </section>
  );
}
const reasons: Record<string, string> = {
  missing: tr("缺档"),
  gap: tr("采样中断"),
  stale: tr("计数停滞"),
  reset: tr("计数回退"),
  partial: tr("跨越所选时段"),
  baseline: tr("建立基线"),
  incomplete: tr("部分采样"),
};
function caption(p: Point) {
  const label =
    p.date ??
    (p.measured != null && typeof p.start === "number"
      ? formatClock(p.start * 1000).slice(0, 5) +
        " – " +
        formatClock((p.stamp ?? 0) * 1000).slice(0, 5)
      : formatClock((p.stamp ?? 0) * 1000));
  return p.kind === "interval"
    ? p.start + " – " + label
    : label + (reasons[p.kind] ? "  " + reasons[p.kind] : "");
}
export function Usage({
  traffic,
  failed,
  title,
  actions,
}: {
  traffic?: Traffic;
  failed?: boolean;
  title: string;
  actions?: React.ReactNode;
}) {
  const [picked, pick] = useState<number>();
  const points = traffic ? hourlyPoints(traffic) : [];
  const max = Math.max(1, ...points.map((p) => (p.tx ?? 0) + (p.rx ?? 0)));
  const p = picked == null ? undefined : points[picked];
  const label =
    traffic?.date ||
    (traffic?.start ? traffic.start + " – " + traffic.end : "");
  const incomplete = points.some((v) => reasons[v.kind]);
  return (
    <section className="u5-m-card hc-chart">
      <header>
        <h2>{title}</h2>
        {actions || <small>{label}</small>}
      </header>
      <Pair
        up={fmtBytes(p ? p.tx : traffic?.tx)}
        down={fmtBytes(p ? p.rx : traffic?.rx)}
      />
      <div className="hc-plot" onMouseLeave={() => pick(undefined)}>
        {points.length ? (
          <div className="hc-bars">
            {points.map((v, i) => {
              const detail =
                caption(v) + " ↑ " + fmtBytes(v.tx) + " ↓ " + fmtBytes(v.rx);
              return (
                <button
                  type="button"
                  className="hc-sample"
                  aria-label={detail}
                  key={v.date ?? v.stamp}
                  title={detail}
                  aria-pressed={picked === i}
                  onFocus={() => pick(i)}
                  onBlur={() => pick(undefined)}
                  onMouseEnter={() => pick(i)}
                  onClick={() => pick(i)}
                >
                  {v.tx != null && v.rx != null ? (
                    <>
                      <span style={{ height: (100 * v.tx) / max + "%" }} />
                      <span style={{ height: (100 * v.rx) / max + "%" }} />
                    </>
                  ) : (
                    <i aria-hidden="true" />
                  )}
                </button>
              );
            })}
          </div>
        ) : (
          <small>
            {failed
              ? tr("数据不可用")
              : traffic
                ? tr("暂无采样")
                : tr("读取中…")}
          </small>
        )}
      </div>
      <footer>
        {p ? (
          <span>{caption(p)}</span>
        ) : (
          <>
            <span>{tr("含 DROP 尝试流量")}</span>
            <span>
              {incomplete ? tr("仅统计已测区间") : actions ? label : "nlbwmon"}
            </span>
          </>
        )}
      </footer>
    </section>
  );
}

function Radio({ client }: { client?: Client }) {
  if (!client?.wireless) return <small>—</small>;
  return (
    <div>
      <span>
        {client.band || "Wi-Fi"} /{" "}
        {client.signal == null ? "—" : client.signal + " dBm"}
      </span>
      <small className="block">
        AP TX {fmtMbps(client.tx)} / RX {fmtMbps(client.rx)}
      </small>
    </div>
  );
}
export function Devices({
  traffic,
  clients = [],
  title,
  short = false,
  live = false,
  children,
  failed = false,
}: {
  traffic?: Traffic;
  clients?: Client[];
  title: string;
  short?: boolean;
  live?: boolean;
  children?: React.ReactNode;
  failed?: boolean;
}) {
  const [query, search] = useState("");
  const [sort, order] = useState<"tx" | "rx" | "name">("tx");
  const [unknown, filter] = useState(false);
  const [showZero, setShowZero] = useState(false);
  const hasZero = !live && !short && traffic?.devices.some((d) => d.tx === 0 && d.rx === 0);
  const Seg = useCompactLayout() ? OutlineSeg : CapsuleSeg;
  const rows = rowsFor(traffic?.devices ?? [], clients)
    .filter(
      (d) =>
        (!hasZero || showZero || query.trim() || d.tx !== 0 || d.rx !== 0) &&
        (!unknown || !d.identified) &&
        [d.mac, d.name, d.client?.ip, ...d.ips].some((x) =>
          x?.toLowerCase().includes(query.trim().toLowerCase()),
        ),
    )
    .sort((a, b) =>
      sort === "name"
        ? a.name.localeCompare(b.name)
        : (b[sort] ?? -1) - (a[sort] ?? -1),
    );
  const displayed = short
    ? rows.filter((d) => d.tx != null && d.tx > 0).slice(0, 6)
    : rows;
  const maximum = Math.max(
    1,
    ...displayed.map((d) => Math.max(d.tx ?? 0, d.rx ?? 0)),
  );
  return (
    <section className="u5-m-card hc-devices">
      <header>
        <h2>{title}</h2>
        {children ?? <small>{traffic ? tr("{0} 条", rows.length) : "—"}</small>}
      </header>
      {!short && (
        <div className="hc-tools">
          <label className="u5-search">
            <IconSearch size={15} />
            <input
              type="search"
              aria-label={tr("搜索设备、IP 或 MAC")}
              placeholder={tr("搜索设备、IP 或 MAC")}
              value={query}
              onChange={(e) => search(e.target.value)}
            />
          </label>
          <Seg
            value={sort}
            onChange={order}
            ariaLabel={tr("设备排序")}
            options={[
              { id: "tx", label: tr("上传") },
              { id: "rx", label: tr("下载") },
              { id: "name", label: tr("名称") },
            ]}
          />
          <button
            className={
              "u5-btn " + (unknown ? "u5-btn-primary" : "u5-btn-secondary")
            }
            aria-pressed={unknown}
            onClick={() => filter(!unknown)}
          >
            {tr("未识别")}
          </button>
          {hasZero && (
            <button type="button" className={"u5-btn " + (showZero ? "u5-btn-primary" : "u5-btn-secondary")}
              aria-pressed={showZero} onClick={() => setShowZero(!showZero)}>
              {tr("含零流量")}
            </button>
          )}
        </div>
      )}
      {failed && <small role="status">{tr("流量数据不可用")}</small>}
      {displayed.length === 0 ? (
        <div className="hc-empty">
          {traffic
            ? query || unknown
              ? tr("没有匹配设备")
              : hasZero ? tr("暂无非零流量") : tr("暂无采样")
            : failed
              ? "—"
              : tr("读取中…")}
        </div>
      ) : (
        <ul>
          {displayed.map((d) => {
            const ips = Array.from(new Set([d.client?.ip, ...d.ips])).filter(
              (x) => x && x !== d.name,
            );
            return (
              <li
                className={"hc-device" + (live ? " hc-device-live" : "")}
                key={d.id}
              >
                <HardwareGlyph
                  kind={inferDeviceKind(
                    d.name,
                    d.client?.hostname,
                    d.mac,
                    d.ips[0],
                  )}
                  size="sm"
                />
                <div className="hc-identity">
                  <div className="flex min-w-0 items-center gap-1">
                    <b className="truncate" title={d.name}>
                      {d.name}
                    </b>
                    {d.client?.online && (
                      <i
                        className="hc-online"
                        title={tr("在线")}
                        aria-label={tr("在线")}
                      />
                    )}
                    {!d.identified && (
                      <span className="u5-badge shrink-0 bg-[var(--u5-warn-soft)] text-[var(--u5-warn)]">
                        {tr("未识别")}
                      </span>
                    )}
                  </div>
                  <small
                    className="block truncate"
                    title={[d.mac, ...ips].join(" / ")}
                  >
                    {ips[0] || (d.mac !== d.name ? d.mac : "")}
                  </small>
                </div>
                {live && <Radio client={d.client} />}
                <div className="hc-volume">
                  <Pair up={fmtBytes(d.tx)} down={fmtBytes(d.rx)} />
                  <div className="hc-comparison">
                    {[d.tx, d.rx].map((v, i) => (
                      <div key={i}>
                        <span
                          style={{ width: (100 * (v ?? 0)) / maximum + "%" }}
                        />
                      </div>
                    ))}
                  </div>
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
