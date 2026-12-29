import { tr } from "../../i18n/index.ts";
import { clientRate, compareClients, formatClientRate, rateWindow, type ClientSort, type RateSource } from "./clientRates";
import { useMemo, useState } from "react";
import {
  IconSettings,
  IconArrowDown,
  IconArrowUp,
  IconChevronRight as ChevronRight,
  IconTimeMachine as TimeMachine,
  IconSearch as Search,
} from "../../components/v5/KubaiIcons";
import type { ApRadioNode, ClientDevice, NetworkSnapshot } from "../../types/network";
import { HardwareGlyph } from "../../components/HardwareGlyph";
import { wifiSignalTextClass } from "../../lib/signalTone";
import { CapsuleSeg, InlineSparkline, MobileGlassHeader, OutlineSeg, SignalBars, fmtCompactRate, fmtGb } from "../../components/v5/UniFiPrimitives";

interface ClientListViewProps {
  snap: NetworkSnapshot;
  compact: boolean;
  source: RateSource;
  onSourceChange: (source: RateSource) => void;
  selectedClientId: string | null;
  onOpenTimeline?: () => void;
  onSelectClient: (id: string) => void;
}

function resolveClientUplink(c: ClientDevice, apNodes: ApRadioNode[]): string | undefined {
  if (c.uplinkLabel) return c.uplinkLabel;
  if (c.uplinkNodeId) {
    const matched = apNodes.find((a) => a.id === c.uplinkNodeId);
    if (matched?.name) return matched.name;
    if (c.uplinkNodeId === "router") return tr("主路由");
    return c.uplinkNodeId;
  }
  return undefined;
}

function shortenApName(raw?: string): string {
  if (!raw) return "";
  let s = raw.trim();
  const noParen = s.replace(/\s*[（(][^）)]*[）)]\s*$/, "").trim();
  if (noParen) s = noParen;
  const stripped = s
    .replace(/(?:[\s/_-]+(?:(?:wifi|wi-fi)\s*\d+|mesh|pro|max|plus|ultra|lite|router|ap|[a-z]{1,3}\d{2,5}[a-z0-9-]*))+$/i, "")
    .trim();
  return stripped || s;
}

function buildDesktopSubtitle(c: ClientDevice, displayName: string): string {
  const norm = (v?: string) => (v ?? "").trim().toLowerCase();
  const dNorm = norm(displayName);
  const ipNorm = norm(c.ip);
  const hostRaw = (c.hostname ?? "").trim();
  const hostNorm = norm(hostRaw);
  const hostBase = hostNorm.replace(/\.(lan|local)$/i, "");
  const modelRaw = (c.model ?? "").trim();
  const modelNorm = norm(modelRaw);

  const parts: string[] = [];
  const hostValid =
    hostRaw.length > 0 &&
    hostNorm !== ipNorm &&
    hostNorm !== dNorm &&
    hostBase !== dNorm;
  if (hostValid) {
    parts.push(hostRaw);
  }

  const modelValid =
    modelRaw.length > 0 &&
    modelNorm !== ipNorm &&
    modelNorm !== dNorm &&
    !dNorm.includes(modelNorm) &&
    (!hostValid || (modelNorm !== hostNorm && !hostNorm.includes(modelNorm)));
  if (modelValid) {
    parts.push(modelRaw);
  }

  if (parts.length === 0 && c.mac && norm(c.mac) !== dNorm && norm(c.mac) !== ipNorm) {
    parts.push(c.mac);
  }
  return parts.join("  ");
}

function formatMobileBand(c: ClientDevice): string {
  if (c.band === "wired") return tr("有线");
  if (c.band === "5g") return "5G";
  if (c.band === "2.4g") return "2.4G";
  if (c.band === "iot") return "IoT";
  return c.band ? c.band.toUpperCase() : "";
}

function RatePair({ client, source }: { client: ClientDevice; source: RateSource }) {
  const rate = clientRate(client, source);
  return (
    <div className="u5-mono flex min-w-[76px] shrink-0 flex-col whitespace-nowrap text-[length:var(--u5-fs-sm)] leading-[1.4]">
      <span className="text-[var(--rate-up)]">↑ {formatClientRate(rate?.txMbps)}</span>
      <span className="text-[var(--rate-down)]">↓ {formatClientRate(rate?.rxMbps)}</span>
    </div>
  );
}

function ClientTableRow({
  client: c,
  source,
  showTotals,
  showPolicy,
  apNodes,
  isSelected,
  isPaused,
  onSelect,
}: {
  client: ClientDevice;
  source: RateSource;
  showTotals: boolean;
  showPolicy: boolean;
  apNodes: ApRadioNode[];
  isSelected: boolean;
  isPaused: boolean;
  onSelect: () => void;
}) {
  const displayName = c.alias || c.name;
  const subtitle = buildDesktopSubtitle(c, displayName);
  const uplinkText = resolveClientUplink(c, apNodes);
  const hasRx24 = typeof c.totalRxGb === "number" && Number.isFinite(c.totalRxGb);
  const hasTx24 = typeof c.totalTxGb === "number" && Number.isFinite(c.totalTxGb);
  const has24 = (hasRx24 && c.totalRxGb! > 0.0005) || (hasTx24 && c.totalTxGb! > 0.0005);
  const linkSpeed = c.linkSpeedMbps;

  return (
    <tr onClick={onSelect} className={`clickable ${isSelected ? "bg-[var(--u5-selected)]" : ""}`}>
      <td>
        <div className="flex min-w-0 items-center gap-2.5">
          <HardwareGlyph kind={c.kind} size="sm" />
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5 font-medium text-[var(--u5-ink)]">
              <span className={`truncate ${c.online ? "" : "text-[var(--u5-ink-3)]"}`}>{displayName}</span>
              <span
                className={`inline-block h-1.5 w-1.5 shrink-0 rounded-full ${
                  c.online ? "bg-[var(--u5-ok)]" : "bg-[var(--u5-border-strong)]"
                }`}
              />
              {isPaused && (
                <span className="u5-badge bg-[var(--u5-bad-soft)] text-[var(--u5-bad)]">
                  {tr("已暂停")}
                </span>
              )}
            </div>
            {subtitle && (
              <div className="u5-mono truncate text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">
                {subtitle}
              </div>
            )}
          </div>
        </div>
      </td>
      <td>
        <div className="u5-mono break-all font-medium text-[var(--u5-blue)]">{c.ip || "—"}</div>
        {c.fixedIp && <div className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("固定 IP")}</div>}
      </td>
      <td>
        <div className="truncate text-[var(--u5-ink)]">{uplinkText || "—"}</div>
        <div className="u5-mono truncate text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">
          {c.band === "wired"
            ? typeof linkSpeed === "number" && linkSpeed > 0
              ? tr("有线 {0}", linkSpeed >= 1000 ? `${linkSpeed / 1000}GbE` : `${linkSpeed}M`)
              : tr("有线直连")
            : c.ssid
              ? c.band && c.ssid.toLowerCase().includes(c.band.toLowerCase())
                ? c.ssid
                : c.band
                  ? `${c.ssid} ${c.band.toUpperCase()}`
                  : c.ssid
              : c.band
                ? c.band.toUpperCase()
                : "—"}
        </div>
        {c.band !== "wired" && linkSpeed != null && <div className="u5-mono text-[11px] text-[var(--u5-ink-3)]">{tr("协商速率 {0}", linkSpeed + " Mbps")}</div>}
      </td>
      <td className="u5-mono">
        {c.band === "wired" ? (
          <span className="text-[var(--u5-ink-2)]">{tr("有线")}</span>
        ) : typeof c.signalDbm === "number" && c.signalDbm < 0 ? (
          <span className={`inline-flex items-center font-medium ${wifiSignalTextClass(c.signalDbm)}`}>
            <SignalBars dbm={c.signalDbm} />
            {c.signalDbm} dBm
          </span>
        ) : (
          <span className="text-[var(--u5-ink-3)]">—</span>
        )}
      </td>
      {showPolicy && <td>
        <span
          className={`text-[length:var(--u5-fs-sm)] ${
            c.policy === "rule"
              ? "text-[var(--u5-ink-2)]"
              : c.policy === "direct"
                ? "text-[var(--u5-ok)]"
                : c.policy
                  ? "text-[var(--u5-blue)]"
                  : "text-[var(--u5-ink-3)]"
          }`}
        >
          {c.policy === "rule"
            ? tr("智能分流")
            : c.policy === "direct"
              ? tr("本地直连")
              : c.policy
                ? c.policy.toUpperCase()
                : "—"}
        </span>
      </td>}
      <td className="u5-mono text-[length:var(--u5-fs-sm)]">
        <div className="flex items-center gap-2">
          {!c.rates && c.online && (
            <div className="hidden xl:block">
              <InlineSparkline values={c.historyRx} upValues={c.historyTx ?? []} width={68} height={26} />
            </div>
          )}
          <RatePair client={c} source={source} />
        </div>
      </td>
      {showTotals && <td>
        {has24 ? (
          <div className="u5-mono flex flex-col items-end text-[length:var(--u5-fs-sm)] leading-[1.35]">
            <span className="text-[var(--u5-ink-2)]">
              <span className="mr-1 text-[var(--rate-up)]">↑</span>
              {fmtGb(c.totalTxGb)}
            </span>
            <span className="font-medium text-[var(--u5-ink)]">
              <span className="mr-1 font-normal text-[var(--rate-down)]">↓</span>
              {fmtGb(c.totalRxGb)}
            </span>
          </div>
        ) : (
          <div className="u5-mono text-right text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">—</div>
        )}
      </td>}
    </tr>
  );
}

function ClientMobileRow({
  client: c,
  source,
  apNodes,
  isPaused,
  onSelect,
}: {
  client: ClientDevice;
  source: RateSource;
  apNodes: ApRadioNode[];
  isPaused: boolean;
  onSelect: () => void;
}) {
  const displayName = c.alias || c.name;
  const uplinkText = resolveClientUplink(c, apNodes);
  const shortAp = shortenApName(uplinkText);
  const bandText = formatMobileBand(c);
  const signal = c.online && c.signalDbm != null && c.signalDbm < 0 ? c.signalDbm + " dBm" : "";
  const link = c.linkSpeedMbps != null ? c.linkSpeedMbps + " Mbps" : "";
  const mobileSub = [bandText, signal, shortAp].filter(Boolean).join(" / ") || c.mac || "—";

  return (
    <button
      type="button"
      onClick={onSelect}
      className="flex min-h-[58px] w-full items-center gap-2 px-3 py-2.5 text-left active:bg-[var(--u5-hover)]"
    >
      <div
        className={`flex h-9 w-9 shrink-0 items-center justify-center rounded-[var(--u5-r-ctrl)] bg-[var(--u5-subtle)] ${
          c.online ? "" : "opacity-55"
        }`}
      >
        <HardwareGlyph kind={c.kind} size="sm" />
      </div>
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-1.5 text-[length:var(--u5-fs-md)] font-medium text-[var(--u5-ink)]">
          <span className={`truncate ${c.online ? "" : "text-[var(--u5-ink-3)]"}`}>{displayName}</span>
          {isPaused && (
            <span className="u5-badge bg-[var(--u5-bad-soft)] text-[var(--u5-bad)]">
              {tr("已暂停")}
            </span>
          )}
        </div>
        <div className="mt-0.5 truncate text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
          {mobileSub}
          {link && <div>{tr("协商速率 {0}", link)}</div>}
        </div>
      </div>
      <div className="flex shrink-0 items-center gap-1.5">
        {!c.online && !c.rates ? (
          <span className="u5-mono text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
            {c.totalRxGb != null && c.totalTxGb != null ? fmtGb(c.totalRxGb + c.totalTxGb) : c.presenceUnknown ? tr("未知") : tr("离线")}
          </span>
        ) : <RatePair client={c} source={source} />}
        <ChevronRight size={15} className="text-[var(--u5-ink-3)]" />
      </div>
    </button>
  );
}

type ClientScope = "all" | "online" | "5g" | "2.4g" | "wired";

export function ClientListView({
  snap,
  compact,
  source,
  onSourceChange,
  selectedClientId,
  onOpenTimeline,
  onSelectClient,
}: ClientListViewProps) {
  const [scope, setScope] = useState<ClientScope>("all");
  const [query, setQuery] = useState("");
  const scopedRates = snap.clients.some((c) => c.rates);
  const [preferredSort, setSortBy] = useState<ClientSort>();
  const [sorting, setSorting] = useState(false);
  const [ascending, setAscending] = useState(false);
  const windowRate = snap.clients.find((c) => c.rates?.[source])?.rates?.[source];
  const showTotals = !scopedRates || snap.clients.some((c) => c.totalTxGb != null || c.totalRxGb != null);
  const sortBy = preferredSort && (preferredSort !== "traffic" || showTotals)
    ? preferredSort : scopedRates ? "rxMbps" : "traffic";
  const showPolicy = !scopedRates || snap.clients.some((c) => c.policy);
  const label = !scopedRates ? tr("实时速率") : source === "recent" ? tr("近期均速") : tr("OpenClash 实时");

  const counts = useMemo(() => {
    const all = snap.clients.length;
    const online = snap.clients.filter((c) => c.online).length;
    const g5 = snap.clients.filter((c) => c.online && c.band === "5g").length;
    const g24 = snap.clients.filter((c) => c.online && (c.band === "2.4g" || c.band === "iot")).length;
    const wired = snap.clients.filter((c) => c.online && c.band === "wired").length;
    return { all, online, g5, g24, wired };
  }, [snap.clients]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return snap.clients
      .filter((c) => {
        if (scope === "online" && !c.online) return false;
        if (scope === "5g" && c.band !== "5g") return false;
        if (scope === "2.4g" && c.band !== "2.4g" && c.band !== "iot") return false;
        if (scope === "wired" && c.band !== "wired") return false;
        if (q) {
          const hay = `${c.alias || ""} ${c.name} ${c.hostname} ${c.ip} ${c.mac} ${c.model}`.toLowerCase();
          if (!hay.includes(q)) return false;
        }
        return true;
      })
      .sort((a, b) => compareClients(a, b, sortBy, ascending, source));
  }, [snap.clients, scope, query, sortBy, ascending, source]);

  const isClientPaused = (c: ClientDevice) => Boolean(c.internetPaused);

  const onlineRows = filtered.filter((c) => c.online);
  const offlineRows = filtered.filter((c) => !c.online);

  return (
    <div className="mx-auto flex w-full max-w-[1440px] flex-col gap-3 px-[14px] py-4 md:px-5 md:py-5">
      <div className="flex flex-col gap-3 md:hidden">
        <MobileGlassHeader
          title={tr("网络终端")}
          right={onOpenTimeline ? (
            <div className="u5-glass-pill">
              <button type="button" onClick={() => onOpenTimeline()} aria-label={tr("时光机")} title={tr("时光机")}>
                <TimeMachine size={16.5} strokeWidth={1.9} />
              </button>
            </div>
          ) : undefined}
        />

        <div className="flex items-center gap-1.5">
          <div className="u5-search u5-search-raised min-w-0 flex-1">
            <Search size={15} className="shrink-0" />
            <input
                type="search"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder={tr("搜索设备 / IP / MAC")}
            />
          </div>

          {(
            [
              { id: "2.4g", label: "2.4G", count: counts.g24 },
            ] as const
          ).map((chip) => {
            const active = scope === chip.id;
            return (
              <button
                key={chip.id}
                type="button"
                aria-pressed={active}
                onClick={() => setScope(active ? "all" : chip.id)}
                className={`inline-flex h-[var(--u5-ctrl-h)] shrink-0 items-center gap-1 rounded-[var(--u5-r-ctrl)] border px-2.5 text-[length:var(--u5-fs-sm)] whitespace-nowrap transition ${
                  active
                    ? "border-[var(--u5-blue)] bg-[var(--u5-selected)] font-medium text-[var(--u5-blue)]"
                    : "border-[var(--u5-border)] bg-[var(--u5-surface)] font-medium text-[var(--u5-ink-2)] active:bg-[var(--u5-hover)]"
                }`}
              >
                <span>{chip.label}</span>
                <span className="u5-mono text-[length:var(--u5-fs-xs)] opacity-75">{chip.count}</span>
              </button>
            );
          })}
        </div>

        <OutlineSeg<ClientScope>
          ariaLabel={tr("终端筛选")}
          value={scope}
          onChange={setScope}
          options={[
            { id: "all", label: tr("全部 ({0})", counts.all) },
            { id: "online", label: tr("在线 ({0})", counts.online) },
            { id: "5g", label: `5G (${counts.g5})` },
            { id: "wired", label: tr("有线 ({0})", counts.wired) },
          ]}
        />
      </div>

      <div className="hidden flex-wrap items-center justify-between gap-3 md:flex">
        <div className="flex flex-wrap items-center gap-2">
          <CapsuleSeg
            value={scope}
            onChange={setScope}
            options={[
              { id: "all", label: tr("全部 {0}", counts.all) },
              { id: "online", label: tr("在线 {0}", counts.online) },
              { id: "5g", label: `5G ${counts.g5}` },
              { id: "2.4g", label: `2.4G ${counts.g24}` },
              { id: "wired", label: tr("有线 {0}", counts.wired) },
            ]}
          />

          <div className="u5-search w-[240px]">
            <Search size={13.5} />
            <input
              type="search"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={tr("搜索设备名称 / IP / MAC")}
            />
          </div>
        </div>

        <div className="u5-mono flex items-center gap-4 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">
          <span>
            {tr("全网上行")}{" "}<strong className="font-medium text-[var(--rate-up)]">{fmtCompactRate(snap.router.wan1UpMbps)}</strong>
          </span>
          <span>
            {tr("全网下行")}{" "}<strong className="font-medium text-[var(--rate-down)]">{fmtCompactRate(snap.router.wan1DownMbps)}</strong>
          </span>
        </div>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2">
        {scopedRates && (
          <CapsuleSeg<RateSource>
            ariaLabel={tr("速率来源")}
            value={source}
            onChange={onSourceChange}
            options={[
              { id: "recent", label: tr("近期均速") },
              { id: "openClash", label: tr("OpenClash 实时") },
            ]}
          />
        )}
        {compact && (
          <button type="button" className="u5-btn u5-btn-secondary u5-btn-icon" aria-label={tr("排序方式")}
            aria-expanded={sorting} onClick={() => setSorting(!sorting)}>
            <IconSettings size={16} />
          </button>
        )}
        {(!compact || sorting) && <div className="flex w-full items-center justify-end gap-1 md:w-auto">
          <select className="u5-input" aria-label={tr("设备排序")} value={sortBy}
            onChange={(e) => setSortBy(e.target.value as ClientSort)}>
            <option value="rxMbps">{tr("下载")}</option>
            <option value="txMbps">{tr("上传")}</option>
            <option value="rate">{tr("合计速率")}</option>
            {showTotals && <option value="traffic">{tr("累计流量")}</option>}
            <option value="name">{tr("名称")}</option>
          </select>
          <button type="button" className="u5-btn u5-btn-secondary u5-btn-icon" aria-label={ascending ? tr("降序") : tr("升序")} onClick={() => setAscending(!ascending)}>
            {ascending ? <IconArrowUp size={15} /> : <IconArrowDown size={15} />}
          </button>
        </div>}
        {scopedRates && (
          <div className="flex w-full flex-wrap items-center justify-between gap-1 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)] md:order-[-1] md:w-auto md:gap-3">
            <span>{source === "recent" ? tr("网关统计，含拦截尝试") : tr("仅 OpenClash 可见连接")}</span>
            <span className="u5-mono">{windowRate ? rateWindow(windowRate) : tr("暂无采样")}</span>
          </div>
        )}
      </div>

      {!compact && (
        <div className="overflow-x-auto">
          <table className="u5-tbl w-full table-fixed">
            <colgroup>
              <col />
              <col style={{ width: showTotals ? "15%" : "17%" }} />
              <col style={{ width: showTotals ? "14%" : "17%" }} />
              <col style={{ width: showTotals ? "12%" : "15%" }} />
              {showPolicy && <col style={{ width: "9%" }} />}
              <col style={{ width: showTotals ? "14%" : "17%" }} />
              {showTotals && <col style={{ width: "10%" }} />}
            </colgroup>
            <thead>
              <tr>
                <th>{tr("终端设备")}</th>
                <th>{tr("IP 地址")}</th>
                <th>{tr("接入上联")}</th>
                <th>{tr("信号体验")}</th>
                {showPolicy && <th>{tr("代理出口")}</th>}
                <th>{label}</th>
                {showTotals && <th className="text-right">{tr("累计流量")}</th>}
              </tr>
            </thead>
            <tbody>
              {filtered.map((c) => (
                <ClientTableRow
                  key={c.id}
                  client={c}
                  source={source}
                  apNodes={snap.apNodes}
                  showTotals={showTotals}
                  showPolicy={showPolicy}
                  isSelected={c.id === selectedClientId}
                  isPaused={isClientPaused(c)}
                  onSelect={() => onSelectClient(c.id)}
                />
              ))}
            </tbody>
          </table>
        </div>
      )}

      {compact &&
        (filtered.length === 0 ? (
          <section className="u5-m-card px-4 py-12 text-center text-[length:var(--u5-fs-base)] text-[var(--u5-ink-3)]">
            {tr("暂无匹配终端")}
          </section>
        ) : (
          <div className="flex flex-col gap-4">
            {onlineRows.length > 0 && (
              <section className="flex flex-col gap-2">
                <h2 className="px-1 text-[length:var(--u5-fs-sm)] font-medium text-[var(--u5-ink-3)]">{tr("在线")}</h2>
                <div className="u5-m-card divide-y divide-[var(--u5-hairline)]">
                  {onlineRows.map((c) => (
                    <ClientMobileRow
                      key={c.id}
                      client={c}
                      source={source}
                      apNodes={snap.apNodes}
                      isPaused={isClientPaused(c)}
                      onSelect={() => onSelectClient(c.id)}
                    />
                  ))}
                </div>
              </section>
            )}
            {offlineRows.length > 0 && (
              <section className="flex flex-col gap-2">
                <h2 className="px-1 text-[length:var(--u5-fs-sm)] font-medium text-[var(--u5-ink-3)]">{offlineRows.some((c) => c.presenceUnknown) ? tr("未确认在线") : tr("离线")}</h2>
                <div className="u5-m-card divide-y divide-[var(--u5-hairline)]">
                  {offlineRows.map((c) => (
                    <ClientMobileRow
                      key={c.id}
                      client={c}
                      source={source}
                      apNodes={snap.apNodes}
                      isPaused={isClientPaused(c)}
                      onSelect={() => onSelectClient(c.id)}
                    />
                  ))}
                </div>
              </section>
            )}
          </div>
        ))}
    </div>
  );
}
