import { tr } from "../../i18n/index.ts";
import type { ServerStatus } from "../../types/network";
import { fmtBytes } from "../../lib/format";

function Usage({
  title,
  used,
  total,
  storage,
}: {
  title: string;
  storage?: boolean;
  used?: number | null;
  total?: number | null;
}) {
  const ratio = used != null && total != null && total > 0 && used <= total ? used / total : null;
  return (
    <section className="u5-m-card flex min-w-0 flex-col gap-3 p-4">
      <div className="flex items-center justify-between gap-2">
        <h2 className="u5-sec-title">{title}</h2>
        <span className="u5-mono text-[var(--u5-ink-2)]">
          {ratio === null ? "—" : (ratio * 100).toFixed(1) + "%"}
        </span>
      </div>
      <div className="h-1.5 overflow-hidden rounded-full bg-[var(--u5-subtle)]">
        {ratio !== null && (
          <div className="h-full rounded-full bg-[var(--u5-blue)]" style={{ width: ratio * 100 + "%" }} />
        )}
      </div>
      {!storage && (
        <div className="u5-mono flex justify-between gap-2 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">
          <span>{tr("已用 {0}", fmtBytes(used))}</span>
          <span>{tr("总计 {0}", fmtBytes(total))}</span>
        </div>
      )}
    </section>
  );
}

export function ServerSummary({ status, storage }: { status?: ServerStatus; storage: boolean }) {
  const reserved =
    status?.diskTotal != null && status.diskUsed != null && status.diskFree != null
      ? status.diskTotal - status.diskUsed - status.diskFree
      : undefined;
  const metrics = storage
    ? [
        [tr("已使用"), fmtBytes(status?.diskUsed)],
        [tr("系统保留"), fmtBytes(reserved)],
        [tr("可用"), fmtBytes(status?.diskFree)],
      ]
    : [
        [tr("CPU 占用"), status?.cpu == null ? "—" : status.cpu.toFixed(1) + "%"],
        [tr("1 分钟负载"), status?.load?.toFixed(2) ?? "—"],
        [tr("温度"), status?.temperature == null ? "—" : status.temperature.toFixed(1) + " °C"],
      ];
  return (
    <>
      {storage && (
        <Usage
          storage
          title={tr("系统盘") + " / " + tr("总容量") + " " + fmtBytes(status?.diskTotal)}
          used={status?.diskUsed}
          total={status?.diskTotal}
        />
      )}
      <dl className="u5-m-card grid grid-cols-3 divide-x divide-[var(--u5-hairline)] py-4 text-center">
        {metrics.map(([name, value]) => (
          <div key={name}>
            <dt className="text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">{name}</dt>
            <dd className="u5-mono mt-1 text-[length:var(--u5-fs-lg)] font-semibold">{value}</dd>
          </div>
        ))}
      </dl>
      {!storage && (
        <div className="grid gap-3.5 md:grid-cols-2 md:gap-5">
          <Usage title={tr("内存")} used={status?.memUsed} total={status?.memTotal} />
          <Usage title={tr("系统盘")} used={status?.diskUsed} total={status?.diskTotal} />
        </div>
      )}
    </>
  );
}
