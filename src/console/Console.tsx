import { useEffect, useState } from "react";
import {
  IconHome,
  IconLaptop,
  IconHistory,
  IconTopology,
  IconContainer,
  IconTheme,
  IconRefresh,
} from "../components/v5/KubaiIcons";
import { DockGlass } from "../components/v5/DockGlass";
import { CapsuleSeg } from "../components/v5/UniFiPrimitives";
import { useTheme } from "../hooks/useTheme";
import { useCompactLayout } from "../hooks/useCompactLayout";
import { tr } from "../i18n";
import { useCollector, type Live, type Traffic } from "../engine/collector";
import { fmtBytes } from "../lib/format";
import { Devices, Wan, Usage, Pair } from "./Traffic";
import {
  AccessPoint,
  Health,
  Rules,
  Network,
  Proxy,
  Containers,
  Topology,
} from "./Status";
import { Speed } from "./Speed";

const pages = [
  { id: "overview", label: tr("概览"), icon: IconHome },
  { id: "devices", label: tr("设备"), icon: IconLaptop },
  { id: "topology", label: tr("拓扑"), icon: IconTopology },
  { id: "history", label: tr("历史"), icon: IconHistory },
  { id: "services", label: tr("服务"), icon: IconContainer },
] as const;
type Page = (typeof pages)[number]["id"];
function pageFromHash(): Page | "speed" {
  return location.hash === "#speed"
    ? "speed"
    : (pages.find((p) => p.id === location.hash.slice(1))?.id ?? "overview");
}
function Nav({ page, phone }: { page: Page; phone: boolean }) {
  const [small, collapse] = useState(false);
  useEffect(() => {
    if (!phone) return;
    let last = window.scrollY,
      at = performance.now();
    const scroll = () => {
      const y = window.scrollY,
        now = performance.now();
      if (y < 12 || (last - y > 10 && last - y > (now - at) * 0.55))
        collapse(false);
      else if (y > 76 && y > last) collapse(true);
      last = y;
      at = now;
    };
    window.addEventListener("scroll", scroll, { passive: true });
    return () => window.removeEventListener("scroll", scroll);
  }, [phone]);
  return (
    <nav
      className={phone ? "u5-m-dock-wrap" : "hc-nav"}
      aria-label={tr("主导航")}
    >
      <div
        className={phone ? "u5-m-dock-pill" : "flex gap-1"}
        data-glass-host={phone ? "" : undefined}
        data-collapsed={small}
      >
        {phone && <DockGlass value={page} collapsed={small} />}
        {pages.map(({ id, label, icon: Icon }) => {
          const on = page === id;
          return (
            <a
              key={id}
              href={"#" + id}
              aria-current={on ? "page" : undefined}
              tabIndex={small && !on ? -1 : 0}
              aria-hidden={small && !on}
              onClick={(e) => {
                if (small) {
                  e.preventDefault();
                  collapse(false);
                }
              }}
              className={
                phone
                  ? "u5-m-dock-btn flex-col " + (on ? "on" : "")
                  : "u5-btn u5-btn-ghost"
              }
            >
              {phone && on && (
                <span data-glass-highlight="" className="u5-m-dock-highlight" />
              )}
              <Icon size={phone ? 19 : 16} variant={on ? "fill" : "outline"} />
              <span className="relative">{label}</span>
            </a>
          );
        })}
      </div>
    </nav>
  );
}

const windows = [
  { id: "60", label: tr("1 小时") },
  { id: "1440", label: tr("24 小时") },
  { id: "7d", label: tr("7 天") },
  { id: "30d", label: tr("30 天") },
  { id: "month", label: tr("月累计") },
] as const;
type WindowKey = (typeof windows)[number]["id"];
function History({ revision }: { revision: number }) {
  const [period, setPeriod] = useState<WindowKey>("7d");
  const [end, selectEnd] = useState("");
  const archive = period === "month";
  const daily = period.endsWith("d");
  const path = archive
    ? end || "current"
    : daily
      ? "history?days=" + period.slice(0, -1) + (end ? "&end=" + end : "")
      : "samples?minutes=" +
        period +
        (end ? "&end=" + Date.parse(end + "T23:59:59+08:00") / 1000 : "");
  const result = useCollector<Traffic>(
    "traffic/" + path,
    end ? 0 : 300000,
    revision,
  );
  const traffic = result?.data;
  const label = archive
    ? tr("月累计")
    : daily
      ? tr("每日流量")
      : period === "1440"
        ? tr("每小时流量")
        : tr("设备流量 / 5 分钟");
  return (
    <>
      <div className="hc-window">
        <CapsuleSeg
          value={period}
          options={windows}
          onChange={setPeriod}
          ariaLabel={tr("统计时段")}
        />
        <div className="flex items-center gap-2">
          <input
            className="u5-input"
            type="date"
            value={end}
            aria-label={tr("截止日期")}
            onChange={(e) => selectEnd(e.target.value)}
          />
          <button
            className="u5-btn u5-btn-ghost"
            disabled={!end}
            onClick={() => selectEnd("")}
          >
            {tr("最新")}
          </button>
        </div>
      </div>
      {archive ? (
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
  );
}

export function Console() {
  const { toggleTheme } = useTheme();
  const phone = useCompactLayout();
  const [page, select] = useState(pageFromHash);
  const [revision, refresh] = useState(0);
  useEffect(() => {
    const sync = () => {
      select(pageFromHash());
      window.scrollTo(0, 0);
    };
    window.addEventListener("hashchange", sync);
    return () => window.removeEventListener("hashchange", sync);
  }, []);
  const state = useCollector<Live>(
    page === "history" || page === "speed" ? "" : "telemetry",
    5000,
    revision,
  );
  const live = state?.data;
  const overview = page === "overview";
  const usage = useCollector<Traffic>(
    overview || page === "devices" ? "traffic/samples?minutes=60" : "",
    60000,
    revision,
  );
  const daily = useCollector<Traffic>(
    overview ? "traffic/history?days=7" : "",
    300000,
    revision,
  );
  const controls = (
    <>
      <button
        type="button"
        className="u5-btn u5-btn-ghost u5-btn-icon"
        aria-label={tr("刷新数据")}
        onClick={() => refresh((v) => v + 1)}
      >
        <IconRefresh size={16} />
      </button>
      <button
        type="button"
        className="u5-btn u5-btn-ghost u5-btn-icon"
        aria-label={tr("切换明暗主题")}
        onClick={toggleTheme}
      >
        <IconTheme size={16} />
      </button>
    </>
  );
  if (page === "speed")
    return (
      <div className="hc">
        <main>
          <Speed />
        </main>
      </div>
    );
  return (
    <div className="hc">
      <div className="hc-top">
        <div>
          {phone ? (
            <h1>{pages.find((p) => p.id === page)?.label}</h1>
          ) : (
            <Nav page={page} phone={false} />
          )}
          {controls}
        </div>
      </div>
      <main>
        {state?.failed && <div role="alert">{tr("实时数据不可用")}</div>}
        {overview && (
          <>
            <div className="hc-grid">
              <Wan live={live} />
              <Usage
                title={tr("每日流量")}
                traffic={daily?.data}
                failed={daily?.failed}
              />
            </div>
            <div className="hc-grid">
              <Devices
                title={tr("近 1 小时上传排行")}
                traffic={usage?.data}
                failed={usage?.failed}
                short
              >
                <a className="u5-btn u5-btn-ghost" href="#devices">
                  {tr("全部设备")}
                </a>
              </Devices>
              <Health live={live} />
            </div>
          </>
        )}
        {page === "devices" && (
          <>
            <Usage
              title={tr("近 1 小时 / 5 分钟")}
              traffic={usage?.data}
              failed={usage?.failed}
            />
            <Devices
              title={tr("设备流量")}
              live
              clients={live?.clients}
              traffic={usage?.data}
              failed={usage?.failed}
            />
          </>
        )}
        {page === "topology" && <Topology live={live} />}
        {page === "history" && <History revision={revision} />}
        {page === "services" && (
          <>
            <AccessPoint live={live} />
            <div className="hc-grid">
              <div className="hc-stack">
                <Proxy live={live} />
                <Network live={live} />
              </div>
              <div className="hc-stack">
                <Containers live={live} />
                <Rules live={live} />
              </div>
            </div>
          </>
        )}
      </main>
      {phone && <Nav key={page} page={page} phone />}
    </div>
  );
}
