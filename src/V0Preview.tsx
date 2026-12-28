import "./index.css";
import { useEffect, useMemo, useState } from "react";
import { HardwareGlyph } from "./components/HardwareGlyph";
import { inferDeviceKind } from "./engine/normalize/clientsAndPorts";
import { CapsuleSeg } from "./components/v5/UniFiPrimitives";
import { IconArrowDown, IconArrowUp, IconHome, IconRefresh, IconSearch } from "./components/v5/KubaiIcons";
import { useTheme } from "./hooks/useTheme";
import { httpRaw } from "./lib/http";
import { tr } from "./i18n";

type DeviceRow = { id: string; mac: string; ips: string[]; name: string; tx: number; rx: number; conns: number; identified: boolean };
type PreviewPayload = { archiveDate: string; monthlySnapshot: boolean; deviceCount: number; unknownCount: number; devices: DeviceRow[] };
type SortKey = "tx" | "rx" | "name";

const rangeOptions = [
  { id: "tx", label: tr("上传") },
  { id: "rx", label: tr("下载") },
  { id: "name", label: tr("名称") },
] as const;

function formatBytes(bytes: number) {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"] as const;
  let value = Math.max(0, bytes);
  let index = 0;
  while (value >= 1024 && index < units.length - 1) {
    value /= 1024;
    index += 1;
  }
  return `${value.toLocaleString("zh-CN", { maximumFractionDigits: index ? 2 : 0 })} ${units[index]}`;
}

function Metric({ title, value, direction }: { title: string; value: number | null; direction: "up" | "down" }) {
  const Arrow = direction === "up" ? IconArrowUp : IconArrowDown;
  return (
    <div className="min-w-0 px-4 py-3 first:pl-0">
      <div className="flex items-center justify-center gap-1.5 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
        <Arrow size={14} className={direction === "up" ? "text-[var(--u5-blue)]" : "text-[var(--rate-down)]"} />
        <span>{title}</span>
      </div>
      <div className="u5-mono mt-1 truncate text-center text-[length:var(--u5-fs-lg)] font-semibold tracking-tight text-[var(--u5-ink)]">
        {value === null ? "—" : formatBytes(value)}
      </div>
    </div>
  );
}

function DeviceRowView({ device, maximum }: { device: DeviceRow; maximum: number }) {
  const kind = inferDeviceKind(device.name, "", device.mac, device.ips[0] || "");
  const volume = device.tx + device.rx;
  const width = maximum > 0 ? Math.max(2, Math.round((volume / maximum) * 100)) : 0;
  return (
    <li className="grid min-w-0 grid-cols-[36px_minmax(0,1fr)] items-center gap-3 border-t border-[var(--u5-hairline)] py-3 first:border-t-0 sm:grid-cols-[40px_minmax(0,1fr)_minmax(180px,240px)]">
      <HardwareGlyph kind={kind} size="sm" />
      <div className="min-w-0">
        <div className="flex min-w-0 items-center gap-2">
          <div className="min-w-0 flex-1 truncate text-[length:var(--u5-fs-base)] font-medium text-[var(--u5-ink)]">{device.name || device.ips[0] || device.mac}</div>
          {!device.identified && <span className="u5-badge shrink-0 bg-[var(--u5-hover)] text-[var(--u5-ink-3)]">{tr("未识别")}</span>}
        </div>
        <div className="u5-mono mt-0.5 truncate text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">
          {device.ips.slice(0, 2).join(" / ") || device.mac || "—"}
        </div>
        <div className="mt-1.5 grid min-w-0 grid-cols-2 gap-2 sm:hidden">
          <span className="u5-mono truncate text-[length:var(--u5-fs-xs)] text-[var(--u5-blue)]">↑ {formatBytes(device.tx)}</span>
          <span className="u5-mono truncate text-[length:var(--u5-fs-xs)] text-[var(--rate-down)]">↓ {formatBytes(device.rx)}</span>
        </div>
        <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-[var(--u5-hover)] sm:hidden">
          <div className="h-full rounded-full bg-[var(--u5-blue)]" style={{ width: `${width}%` }} />
        </div>
      </div>
      <div className="hidden min-w-0 items-center gap-3 sm:grid sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
        <div className="min-w-0"><div className="u5-mono truncate text-right text-[length:var(--u5-fs-sm)] text-[var(--u5-blue)]">{formatBytes(device.tx)}</div><div className="mt-1 ml-auto h-1 rounded-full bg-[var(--u5-blue)]" style={{ width: `${Math.max(2, Math.round((device.tx / Math.max(device.tx, device.rx, 1)) * 100))}%` }} /></div>
        <div className="min-w-0"><div className="u5-mono truncate text-right text-[length:var(--u5-fs-sm)] text-[var(--rate-down)]">{formatBytes(device.rx)}</div><div className="mt-1 ml-auto h-1 rounded-full bg-[var(--rate-down)]" style={{ width: `${Math.max(2, Math.round((device.rx / Math.max(device.tx, device.rx, 1)) * 100))}%` }} /></div>
      </div>
    </li>
  );
}

export default function V0Preview() {
  const { dark, toggleTheme } = useTheme();
  const [payload, setPayload] = useState<PreviewPayload | null>(null);
  const [error, setError] = useState("");
  const [query, setQuery] = useState("");
  const [sort, setSort] = useState<SortKey>("tx");
  const [manualUpdatedAt, setManualUpdatedAt] = useState("");

  useEffect(() => {
    const controller = new AbortController();
    httpRaw("/preview-data.json", { cache: "no-store", signal: controller.signal })
      .then(async (response) => {
        const contentType = response.headers.get("content-type") || "";
        if (!response.ok || !contentType.includes("application/json")) throw new Error(tr("还没有导入真实流量归档"));
        const value: unknown = await response.json();
        if (!value || typeof value !== "object" || !Array.isArray((value as PreviewPayload).devices)) throw new Error(tr("归档数据格式无效"));
        return value as PreviewPayload;
      })
      .then((value) => { setPayload(value); setError(""); })
      .catch((reason: unknown) => {
        if (!controller.signal.aborted) setError(reason instanceof Error && reason.message === tr("归档数据格式无效") ? reason.message : tr("还没有导入真实流量归档"));
      });
    return () => controller.abort();
  }, [manualUpdatedAt]);

  const filtered = useMemo(() => {
    const q = query.trim().toLocaleLowerCase();
    return [...(payload?.devices || [])]
      .filter((device) => !q || [device.name, device.mac, ...device.ips].some((item) => item.toLocaleLowerCase().includes(q)))
      .sort((a, b) => (sort === "name" ? a.name.localeCompare(b.name, "zh-CN") : b[sort] - a[sort]) || b.tx + b.rx - a.tx - a.rx);
  }, [payload, query, sort]);

  const totals = useMemo(() => (payload?.devices || []).reduce((result, device) => ({ tx: result.tx + device.tx, rx: result.rx + device.rx }), { tx: 0, rx: 0 }), [payload]);
  const maximum = Math.max(1, ...filtered.map((device) => device.tx + device.rx));

  return (
    <main className="min-h-dvh bg-[var(--u5-m-bg)] pb-[max(24px,env(safe-area-inset-bottom))] text-[var(--u5-ink)] md:bg-[var(--u5-canvas)]">
      <header className="border-b border-[var(--u5-hairline)] bg-[var(--u5-surface)]">
        <div className="mx-auto flex min-h-14 max-w-[1120px] items-center justify-between gap-3 px-[14px] md:px-5">
          <div className="flex min-w-0 items-center gap-2.5">
            <IconHome size={19} className="shrink-0 text-[var(--u5-blue)]" />
            <span className="truncate text-[length:var(--u5-fs-md)] font-semibold">{tr("家庭网络")}</span>
            <span className="hidden text-[var(--u5-ink-3)] sm:inline">/</span>
            <span className="hidden truncate text-[length:var(--u5-fs-base)] text-[var(--u5-ink-2)] sm:inline">{tr("设备流量")}</span>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <span className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{payload?.archiveDate || "—"}</span>
            <button type="button" className="u5-btn u5-btn-ghost u5-btn-icon" onClick={() => setManualUpdatedAt(new Date().toISOString())} aria-label={tr("刷新数据")} title={tr("刷新数据")}>
              <IconRefresh size={15} />
            </button>
            <button type="button" className="u5-btn u5-btn-ghost u5-btn-icon" onClick={toggleTheme} aria-label={dark ? tr("浅色主题") : tr("深色主题")} title={dark ? tr("浅色主题") : tr("深色主题")}>
              {dark ? tr("浅色") : tr("深色")}
            </button>
          </div>
        </div>
      </header>

      <div className="mx-auto grid w-full max-w-[1120px] gap-3 px-[14px] pt-4 md:gap-4 md:px-5 md:pt-5">
        <section className="u5-m-card border border-[var(--u5-hairline)] bg-[var(--u5-surface)] p-4 md:p-5" aria-labelledby="traffic-title">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0">
              <h1 id="traffic-title" className="text-[length:var(--u5-fs-md)] font-semibold">{tr("流量总览")}</h1>
              <p className="mt-1 text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("nlbwmon 月累计，含 DROP 尝试流量")}</p>
            </div>
          </div>
          {error && <div role="status" className="mt-3 rounded-[var(--u5-r-ctrl)] bg-[var(--u5-hover)] px-3 py-2 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">{error}{tr("，运行导入脚本后刷新")}</div>}
          <div className="mt-3 grid grid-cols-2 divide-x divide-[var(--u5-hairline)] border-y border-[var(--u5-hairline)] py-1 sm:grid-cols-3">
            <Metric title={tr("上传")} value={payload ? totals.tx : null} direction="up" />
            <Metric title={tr("下载")} value={payload ? totals.rx : null} direction="down" />
            <div className="col-span-2 flex flex-col items-center justify-center px-4 py-2 sm:col-span-1">
              <span className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("身份记录")}</span>
              <span className="u5-mono mt-0.5 text-[length:var(--u5-fs-md)] font-semibold">{payload?.deviceCount ?? "—"}</span>
              {payload && <span className="mt-0.5 text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("未识别")} {payload.unknownCount}</span>}
            </div>
          </div>
        </section>

        <section className="u5-m-card min-w-0 border border-[var(--u5-hairline)] bg-[var(--u5-surface)] p-4 md:p-5" aria-labelledby="devices-title">
          <div className="flex min-w-0 flex-wrap items-center justify-between gap-3">
            <div className="min-w-0">
              <h2 id="devices-title" className="text-[length:var(--u5-fs-md)] font-semibold">{tr("设备流量")}</h2>
            </div>
            <span className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{filtered.length} {tr("条")}</span>
          </div>
          <div className="mt-3 flex min-w-0 flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
            <label className="u5-search flex min-w-0 items-center gap-2 sm:w-[min(100%,360px)]">
              <IconSearch size={15} className="shrink-0 text-[var(--u5-ink-3)]" />
              <input className="min-w-0 flex-1 bg-transparent text-[length:var(--u5-fs-sm)] outline-none placeholder:text-[var(--u5-ink-3)]" type="search" value={query} onChange={(event) => setQuery(event.target.value)} placeholder={tr("搜索设备、IP 或 MAC")} aria-label={tr("搜索设备、IP 或 MAC")} />
            </label>
            <CapsuleSeg value={sort} options={rangeOptions} onChange={setSort} ariaLabel={tr("设备排序")} className="w-full sm:w-auto" />
          </div>
          {filtered.length ? (
            <ul className="mt-2 list-none p-0">{filtered.map((device) => <DeviceRowView key={device.id} device={device} maximum={maximum} />)}</ul>
          ) : (
            <div className="py-10 text-center text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">{payload ? tr("没有匹配设备") : error ? tr("等待导入真实归档") : tr("读取中")}</div>
          )}
        </section>
      </div>
    </main>
  );
}
