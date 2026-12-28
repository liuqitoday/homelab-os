import { useEffect, useRef, useState } from "react";
import { SpeedHeroSection } from "../features/speed/SpeedHeroSection";
import { rollingAverageMbps } from "../features/speed/speedCurve";
import { useDeferPageUpdate } from "../engine/pageUpdate";
import { endpoint } from "../engine/collector";
import { httpGet, httpRaw } from "../lib/http";
import { tr } from "../i18n";
import { CapsuleSeg } from "../components/v5/UniFiPrimitives";
import {
  IconArrowLeft,
  IconLaptop,
  IconServer,
} from "../components/v5/KubaiIcons";
import { useCompactLayout } from "../hooks/useCompactLayout";

type Direction = "down" | "up";
type Phase = "ping" | Direction;
type Reading = { stage: Phase; ms: number; bytes: number };
type Sample = { ms: number; mbps: number };
type Run = {
  stage: Phase | "done" | "idle";
  ping: number | null;
  down: Sample[];
  up: Sample[];
  error?: string;
};
const idle: Run = { stage: "idle", ping: null, down: [], up: [] };
const base = endpoint + "speed";
const blockSize = 2 << 20;
const headers = { "X-Console-Speed": "manual" };

async function lan(signal: AbortSignal, record: (p: Reading) => void) {
  const options = {
    signal,
    headers,
    cache: "no-store" as const,
    timeoutMs: 10000,
  };
  const payload = new Uint8Array(blockSize);
  const start = performance.now();
  const ping = await httpRaw(base + "/ping", options);
  if (ping.status !== 204) throw new Error("Ping failed");
  record({ stage: "ping", ms: performance.now() - start, bytes: 0 });
  for (const stage of ["down", "up"] as const) {
    const t = performance.now();
    for (let i = 1; i <= 16; i++) {
      const response =
        stage === "down"
          ? await httpRaw(base + "/download", options)
          : await httpRaw(base + "/upload", {
              ...options,
              method: "POST",
              body: payload,
            });
      if (!response.ok) throw new Error("Transfer failed");
      const size =
        stage === "down"
          ? (await response.arrayBuffer()).byteLength
          : (await response.json()).bytes;
      if (size !== blockSize) throw new Error("Incomplete transfer");
      const ms = performance.now() - t;
      record({ stage, ms, bytes: i * size });
      if (ms >= 4000) break;
    }
  }
}
async function wan(signal: AbortSignal, record: (p: Reading) => void) {
  const res = await httpRaw(base + "/wan", {
    method: "POST",
    headers,
    signal,
    timeoutMs: 24000,
  });
  if (!res.ok || !res.body) throw new Error("Unavailable");
  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
  let pending = "";
  for (;;) {
    const { value, done } = await reader.read();
    if (done) throw new Error("Incomplete test");
    const lines = (pending + value).split("\n");
    pending = lines.pop()!;
    for (const line of lines) {
      const p = JSON.parse(line);
      if (p.stage === "done") return;
      if (!["ping", "down", "up"].includes(p.stage))
        throw new Error("Transfer failed");
      record(p);
    }
  }
}
function rate(samples: Sample[], live: boolean) {
  return rollingAverageMbps(samples, live ? 1000 : samples.at(-1)?.ms);
}
export function Speed() {
  const compact = useCompactLayout();
  const [mode, select] = useState<"lan" | "wan">("lan");
  const [external, allow] = useState(false);
  const [run, set] = useState<Run>(idle);
  const job = useRef<AbortController | null>(null);
  const running = run.stage !== "done" && run.stage !== "idle";
  useDeferPageUpdate(running);
  useEffect(() => {
    const fetcher = new AbortController();
    void httpGet<{ external: boolean }>(base, { signal: fetcher.signal })
      .then((v) => allow(v.external === true))
      .catch((error: unknown) => {
        if (!fetcher.signal.aborted) {
          allow(false);
          console.warn("[speed]", error);
        }
      });
    const stop = () => {
      job.current?.abort();
      job.current = null;
      set(idle);
    };
    const hide = () => {
      if (document.hidden) stop();
    };
    window.addEventListener("pagehide", stop);
    document.addEventListener("visibilitychange", hide);
    return () => {
      fetcher.abort();
      job.current?.abort();
      job.current = null;
      window.removeEventListener("pagehide", stop);
      document.removeEventListener("visibilitychange", hide);
    };
  }, []);
  async function start() {
    if (job.current || document.hidden || (mode === "wan" && !external)) return;
    const controller = new AbortController();
    job.current = controller;
    const timer = setTimeout(() => controller.abort(), 25000);
    let current: Run = { ...idle, stage: "ping" };
    set(current);
    const counts = { up: 0, down: 0 };
    try {
      await (mode === "lan" ? lan : wan)(
        controller.signal,
        ({ stage, ms, bytes }) => {
          controller.signal.throwIfAborted();
          if (!Number.isFinite(ms) || ms <= 0)
            throw new Error("Invalid timing");
          if (stage === "ping")
            current = { ...current, stage: "down", ping: ms };
          else {
            const series = current[stage],
              dt = ms - (series.at(-1)?.ms ?? 0);
            if (dt <= 0 || bytes !== counts[stage] + blockSize)
              throw new Error("Invalid sample");
            const sample = {
              ms,
              mbps: (8 * (bytes - counts[stage])) / dt / 1000,
            };
            counts[stage] = bytes;
            current = { ...current, stage, [stage]: [...series, sample] };
          }
          set(current);
        },
      );
      if (!counts.up || !counts.down) throw new Error("Missing phase");
      if (job.current === controller) set({ ...current, stage: "done" });
    } catch (error) {
      void error;
      if (job.current === controller) set({ ...idle, error: tr("测速失败") });
    } finally {
      clearTimeout(timer);
      controller.abort();
      if (job.current === controller) job.current = null;
    }
  }
  const local = mode === "lan";
  return (
    <div aria-busy={running}>
      <div className="hc-window hc-speed-tabs">
        <a
          className="u5-btn u5-btn-ghost u5-btn-icon"
          href="#services"
          aria-label={tr("返回")}
        >
          <IconArrowLeft size={18} />
        </a>
        <h1>{tr("测速")}</h1>
        <CapsuleSeg
          ariaLabel={tr("测速模式")}
          value={mode}
          options={[
            { id: "lan", label: tr("内网"), disabled: running },
            { id: "wan", label: tr("外网"), disabled: running || !external },
          ]}
          onChange={(id) => {
            if (!running) {
              select(id);
              set(idle);
            }
          }}
        />
      </div>
      <SpeedHeroSection
        mode={mode}
        stage={run.stage}
        running={running}
        compact={compact}
        valueMbps={null}
        liveDown={rate(run.down, run.stage === "down")}
        liveUp={rate(run.up, run.stage === "up")}
        livePing={run.ping}
        liveJitter={null}
        downSamples={run.down}
        upSamples={run.up}
        phaseText={run.stage === "done" ? tr("已完成") : ""}
        errorMsg={run.error ?? null}
        sourceMeta={{
          icon: local ? <IconLaptop size={17} /> : <IconServer size={17} />,
          title: local ? tr("浏览器") : tr("控制台"),
          label: "",
          subtitle: local ? tr("内网") : tr("服务器"),
        }}
        targetMeta={{
          title: local ? tr("控制台") : "Cloudflare",
          subtitle: local ? tr("服务器") : "speed.cloudflare.com",
        }}
        proxyNodeTree={[]}
        selectedProxyNode=""
        onSelectProxyNode={() => {}}
        onStart={() => void start()}
        onStop={() => {
          job.current?.abort();
          job.current = null;
          set(idle);
        }}
      />
    </div>
  );
}
