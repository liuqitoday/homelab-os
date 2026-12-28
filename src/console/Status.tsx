import { useState } from "react";
import { ContainerLogo } from "../components/ContainerLogo";
import { HardwareGlyph, type GlyphKind } from "../components/HardwareGlyph";
import { inferDeviceKind } from "../engine/normalize/clientsAndPorts";
import { tr } from "../i18n";
import type { Link, Live } from "../engine/collector";
import { fmtBytes, fmtMbps, fmtUptimeZh } from "../lib/format";
import { Pair } from "./Traffic";

const glyphs: Record<string, GlyphKind> = {
  gateway: "ethernet-adapter",
  modem: "ethernet-adapter",
  ap: "router-ap",
  mesh: "mesh-ap",
  server: "pc-tower",
  nas: "drive",
};
function fmt(v: number | null | undefined, unit = "") {
  return v == null ? "—" : v.toFixed(1) + unit;
}
export function Health({ live }: { live?: Live }) {
  return (
    <section className="u5-m-card">
      <header>
        <h2>{tr("设备状态")}</h2>
        <small>
          {live?.clientsOk
            ? tr("在线 {0}", live.clients.filter((c) => c.online).length)
            : "—"}
        </small>
      </header>
      {(
        [
          ["gateway", tr("网关"), live?.gateway],
          ["ap", tr("接入点"), live?.accessPoint?.health],
          ["server", tr("服务器"), live?.server],
        ] as const
      ).map(([kind, label, h]) => (
        <div key={kind} className="hc-health">
          <div className="hc-object">
            <HardwareGlyph kind={glyphs[kind]} size="sm" />
            <b className="truncate">
              {live?.topology?.find((n) => n.kind === kind)?.name || label}
            </b>
          </div>
          <div className="hc-metrics">
            {[
              ["CPU", fmt(h?.cpu, "%")],
              [tr("内存"), fmt(h?.memory, "%")],
              [tr("负载"), fmt(h?.load)],
              [tr("温度"), fmt(h?.temperature, "°C")],
            ].map(([name, value]) => (
              <div key={name}>
                <small>{name}</small>
                <b>{value}</b>
              </div>
            ))}
          </div>
        </div>
      ))}
    </section>
  );
}
export function AccessPoint({ live }: { live?: Live }) {
  const ap = live?.accessPoint;
  const name =
    live?.topology?.find((node) => node.kind === "ap")?.name ||
    ap?.hostname ||
    tr("接入点");
  const firmware = [ap?.distribution, ap?.version].filter(Boolean).join(" ");
  const radios = ap?.radios ?? [];
  return (
    <section className="u5-m-card hc-ap">
      <header>
        <h2>{tr("无线接入点")}</h2>
        <small>
          {live?.wirelessOk
            ? tr("{0} 个无线接口", radios.length)
            : "—"}
        </small>
      </header>
      <div className="hc-object hc-ap-head">
        <HardwareGlyph kind="router-ap" />
        <div className="min-w-0">
          <b className="block truncate" title={name}>
            {name}
          </b>
          <small
            className="block truncate"
            title={ap?.address || ap?.hostname || ap?.system}
          >
            {ap?.address || ap?.hostname || ap?.system || "—"}
          </small>
        </div>
        <span className="hc-ap-state">
          {ap ? tr("在线") : "—"}
          {ap && <i className="hc-online" />}
        </span>
      </div>
      <div className="hc-metrics hc-ap-facts">
        {[
          [tr("型号"), ap?.model || "—"],
          [tr("固件"), firmware || "—"],
          [tr("内核"), ap?.kernel || "—"],
          [tr("运行时长"), fmtUptimeZh(ap?.uptimeSec)],
        ].map(([label, value]) => (
          <div key={label}>
            <small>{label}</small>
            <b>{value}</b>
          </div>
        ))}
      </div>
      {radios.length > 0 && (
        <div className="hc-radio-grid">
          {radios.map((radio) => (
            <div className="hc-radio" key={radio.interface}>
              <div className="min-w-0">
                <b className="block truncate" title={radio.ssid}>
                  {radio.ssid || tr("隐藏网络")}
                </b>
                <small
                  className="block truncate"
                  title={radio.hardwareModes}
                >
                  {[
                    radio.interface || "—",
                    radio.band || "—",
                    radio.channel ? "CH " + radio.channel : "CH —",
                    radio.txPowerDbm == null
                      ? "TX —"
                      : radio.txPowerDbm + " dBm",
                  ].join(" / ")}
                </small>
              </div>
              <div className="shrink-0 text-right">
                <b>{radio.clients ?? "—"}</b>
                <small className="block">{tr("终端")}</small>
              </div>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
export function Network({ live, onSpeed }: { live?: Live; onSpeed?: () => void }) {
  return (
    <section className="u5-m-card">
      <header>
        <h2>{tr("接口速率")}</h2>
        {onSpeed ? (
          <button type="button" className="u5-btn u5-btn-secondary" onClick={onSpeed}>{tr("测速")}</button>
        ) : (
          <a href="#speed" className="u5-btn u5-btn-secondary">{tr("测速")}</a>
        )}
      </header>
      {(
        [
          ["WAN", live?.wan],
          [tr("物理上联"), live?.physical],
          ["LAN", live?.lan],
          ["IPTV", live?.iptv],
        ] as const
      ).map(([label, r]) => (
        <div key={label} className="hc-line">
          <span>{label}</span>
          <Pair up={fmtMbps(r?.up)} down={fmtMbps(r?.down)} />
        </div>
      ))}
      <div className="hc-line">
        <span>rtp2httpd</span>
        <b>
          {live?.iptvRunning == null
            ? "—"
            : live.iptvRunning
              ? tr("运行中")
              : tr("已停止")}
        </b>
      </div>
      <div className="hc-line">
        <span>{tr("播放列表")}</span>
        <b>
          {live?.playlist == null
            ? "—"
            : live.playlist
              ? tr("可达")
              : tr("不可用")}
        </b>
      </div>
    </section>
  );
}
export function Proxy({ live }: { live?: Live }) {
  const value = live?.proxy;
  return (
    <section className="u5-m-card">
      <header>
        <h2>OpenClash</h2>
        <small>{value ? tr("运行中") : tr("状态未知")}</small>
      </header>
      <div className="hc-line">
        <span>{tr("内核版本")}</span>
        <b>{value?.version || "—"}</b>
      </div>
      <div className="hc-line">
        <span>{tr("当前节点")}</span>
        <b>{value?.node || "—"}</b>
      </div>
      <div className="hc-line">
        <span>{tr("连接数")}</span>
        <b>{value?.connections ?? "—"}</b>
      </div>
    </section>
  );
}
export function Rules({ live }: { live?: Live }) {
  return (
    <section className="u5-m-card">
      <header>
        <h2>{tr("P2P 拦截计数")}</h2>
        <small>UDP / DROP</small>
      </header>
      {live?.rules?.length ? (
        live.rules.map((r, i) => {
          const c = live.clients.find((v) => v.mac === r.mac);
          const name = c?.hostname || r.mac;
          return (
            <div className="hc-line" key={i}>
              <div className="hc-object">
                <HardwareGlyph
                  kind={inferDeviceKind(name, "", r.mac)}
                  size="sm"
                />
                <div className="min-w-0">
                  <b className="block truncate" title={name}>
                    {name}
                  </b>
                  <small>UDP {r.port}</small>
                </div>
              </div>
              <div className="shrink-0 text-right">
                <b>{fmtBytes(r.bytes)}</b>
                <small className="block">{tr("{0} 个包", r.packets)}</small>
              </div>
            </div>
          );
        })
      ) : (
        <div className="hc-empty">
          {live?.rules ? tr("未匹配到规则") : tr("数据不可用")}
        </div>
      )}
    </section>
  );
}
export function Containers({ live }: { live?: Live }) {
  return (
    <section className="u5-m-card">
      <header>
        <h2>{tr("容器服务")}</h2>
        <small>{tr("内存")}</small>
      </header>
      {live?.containers?.length ? (
        live.containers.map((c) => (
          <div className="hc-line" key={c.name}>
            <div className="hc-object">
              <ContainerLogo name={c.name} image={c.image} size={32} />
              <div className="min-w-0">
                <div className="flex items-center gap-1">
                  <b className="truncate">{c.name}</b>
                  {c.state === "running" && <i className="hc-online" />}
                </div>
                <small className="block truncate">{c.image}</small>
              </div>
            </div>
            <div className="shrink-0 text-right">
              <b>{fmtBytes(c.memory)}</b>
              <small className="block">{c.state || "—"}</small>
            </div>
          </div>
        ))
      ) : (
        <div className="hc-empty">
          {live?.containers ? tr("暂无容器") : tr("数据不可用")}
        </div>
      )}
    </section>
  );
}

export function Topology({ live }: { live?: Live }) {
  const [expanded, toggle] = useState(false);
  const nodes = live?.topology ?? [];
  const ap = nodes.find((n) => n.kind === "ap");
  const fixed = new Set(nodes.map((n) => n.mac?.toLowerCase()));
  const clients = (live?.clients ?? []).filter(
    (c) => c.online && !fixed.has(c.mac),
  );
  const branch = (node: Link): React.ReactNode => {
    const children = nodes.filter((n) => n.parent === node.id);
    const stations = node === ap ? clients.filter((c) => c.wireless) : [];
    return (
      <li key={node.id}>
        <div className="hc-object">
          <HardwareGlyph
            kind={glyphs[node.kind] ?? inferDeviceKind(node.name)}
          />
          <b>{node.name}</b>
          {stations.length > 0 && <small>Wi-Fi / {stations.length}</small>}
        </div>
        {(children.length > 0 || (expanded && stations.length > 0)) && (
          <ul>
            {children.map(branch)}
            {expanded && stations.map(client)}
          </ul>
        )}
      </li>
    );
  };
  function client(c: Live["clients"][number]) {
    return (
      <li key={c.mac}>
        <div className="hc-object">
          <HardwareGlyph
            kind={inferDeviceKind(c.hostname, "", c.mac)}
            size="sm"
          />
          <b>{c.hostname || c.mac}</b>
          {c.wireless && (
            <small>
              {c.band || "Wi-Fi"}
              {c.signal != null ? " / " + c.signal + " dBm" : ""}
            </small>
          )}
        </div>
      </li>
    );
  }
  const unknown = clients.filter((c) => !ap || !c.wireless);
  return (
    <section className="u5-m-card">
      <header>
        <h2>{tr("拓扑图")}</h2>
        <button
          className="u5-btn u5-btn-secondary"
          aria-expanded={expanded}
          onClick={() => toggle(!expanded)}
        >
          {expanded ? tr("收起终端") : tr("展开终端")}
        </button>
      </header>
      {nodes.length ? (
        <ul className="hc-tree">
          {nodes.filter((n) => !n.parent).map(branch)}
        </ul>
      ) : (
        <div className="hc-empty">{tr("暂无拓扑数据")}</div>
      )}
      {expanded && unknown.length > 0 && (
        <>
          <h2>{tr("接入点未知")}</h2>
          <ul className="hc-tree">{unknown.map(client)}</ul>
        </>
      )}
    </section>
  );
}
