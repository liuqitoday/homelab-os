# 采集器存储：SQLite 与 Turso

`collector/` 默认用本地 SQLite。已有 `site.json` 不用修改，也可以显式指定 `"storage": {"driver":"sqlite"}`。要把流量和观测历史直接存到云端，使用 **Turso Cloud 的 libSQL 数据库**，通过 HTTPS Hrana 3 访问，不创建本地数据库副本。网页、路由器、AP 和独立的 `agent/` 无需改动。每个库只交给一个站点写入。

## 选择前先看数据范围

- 云端包含整个业务库：日快照、设备 MAC/IP、端口和协议、流量计数、采样与覆盖、设备事件、代理域名、规则、出口节点与地区汇总、WAN 比较摘要和变更计数。为延续差分计算，还包括最新一份**完整的 nlbwmon 原始 CSV**，可能包含本地网段以外的记录。它经 gzip 压缩分片，能还原原文，压缩不等于加密。
- `database` 仍填本地绝对路径。迁移时它指向源库；云端运行时只使用父目录作为锁和归档位置。站点配置、SSH 密钥、名称表、地区库、每日归档、分月原始备份和回滚包留在本机。每日归档 31 天，原始备份 14 天，月末归档另存。先核对各部分占用，迁移本身不会删除旧文件。
- 使用云端需要稳定的对外 HTTPS 连接。历史请求和写入会产生云端读写及传输用量。SSH 采集间隔不变；云端写入不在实时状态锁中等待。已运行服务遇到断网仍能采集实时状态，历史查询可能失败，未写入的实时采样可能留缺口。启动时云库不可达或未就绪，服务拒绝启动。**不会自动转到 SQLite 或双写**。夜间任务先在本地生成归档，再入库；后续备份任务能补录留存的日/月快照，不能重建所有实时历史。

云端模式启动时异步预读最近 32 天涉及的月初至最新快照，最多等待两分钟。历史接口按日期和导入版本复用内存中的归档计数；常驻和待核验数据各按 12 MiB 估算预算淘汰旧日期。每次查询仍向云端核对版本，现时统计不走此缓存。首次查询、预热未完成或查询更早的日期时，响应可能较慢。

## 准备私有配置

使用独立的空 libSQL 数据库和仅限该库的读写令牌。不要把令牌放在 URL、环境模板、JSON、命令参数、网页、仓库或日志中。以下在采集主机执行，使用示例 systemd 布局；先装好新版二进制，保留旧的程序和配置。运行账户以实际 unit 为准。`/etc/homelab` 应由 root 控制，服务账户只有读取权限。

```bash
sudo -i
set -eu
umask 077
svc=$(systemctl show --property=User --value homelab-collector.service)
test -n "$svc"
install -m 0600 -o "$svc" /dev/null /etc/homelab/turso.token.new
read -rsp 'Turso token: ' token
printf '\n'
printf '%s\n' "$token" > /etc/homelab/turso.token.new
unset token
mv -T /etc/homelab/turso.token.new /etc/homelab/turso.token
cp -p /etc/homelab/site.json /etc/homelab/site.turso.json
```

只编辑 `site.turso.json` 的以下字段，其余设置保留。支持 `libsql://` 或 `https://` 的 `*.turso.io` 裸主机名。先用 SQLite 完成旧站 `archiveDir` 导入；旧版本如缺表，先用新版在 SQLite 模式正常启动一次。`namesFile` 使用本地 `traffic-archive/hostnames.json` 的绝对路径。

```json
{
  "database": "/var/lib/homelab/traffic.sqlite",
  "storage": {
    "driver": "turso",
    "url": "libsql://example-db-example-org.turso.io",
    "tokenFile": "/etc/homelab/turso.token"
  },
  "archiveDir": ""
}
```

## 迁移与核验

选在整点、23:55 日快照和 00:10 备份以外的维护窗口。记录原先启用的服务和计时器，暂停两个计时器，等待正在运行的任务完成，停止所有写入者。新版本使用同一状态目录的互斥锁；它无法发现其他主机或旧程序。以下示例假定两个计时器原本都在运行。命令失败时停在当前步骤，排查后继续或按下文回滚。

```bash
systemctl stop homelab-traffic@{snapshot,backup}.timer
for job in snapshot backup; do
  test "$(systemctl show -p ActiveState --value "homelab-traffic@$job.service")" = inactive
done
systemctl stop homelab-collector.service
backup=$(mktemp -d /opt/homelab-os/backups/storage.XXXXXXXX)
cp -p /etc/homelab/site.json "$backup/site.sqlite.json"
sqlite3 -readonly /var/lib/homelab/traffic.sqlite ".backup '$backup/traffic.sqlite'"
test "$(sqlite3 -readonly "$backup/traffic.sqlite" 'PRAGMA integrity_check;')" = ok
(cd "$backup" && sha256sum site.sqlite.json traffic.sqlite > SHA256SUMS && sha256sum -c SHA256SUMS)
run_store() {
  sudo -u "$svc" /usr/local/bin/homelab-collector -config /etc/homelab/site.turso.json "$@"
}
run_store -storage-action migrate
run_store -storage-action verify
```

`migrate` 自动建表，按主键分批复制并逐行回读，最后独立核对计数、标记就绪。`verify` 再做一次只读比对，须在云端开始新写入前执行。中断后保持源库不变，可对未完成的目标重跑 `migrate`。目标已就绪时只运行 `verify`；若数据冲突或库中有其他对象，不覆盖，先检查配置。**只有全新站点、确定无历史要迁移时**才用 `init` 代替上述两条命令。不要在迁移之前运行 `init`。

```bash
cp -p /etc/homelab/site.turso.json /etc/homelab/site.json.next
mv -T /etc/homelab/site.json.next /etc/homelab/site.json
systemctl start homelab-collector.service
systemctl start homelab-traffic@{snapshot,backup}.timer
systemctl show homelab-collector.service -p ActiveState -p MemoryCurrent -p MemoryMax -p CPUQuotaPerSecUSec
curl -fsS http://127.0.0.1:4181/api/v1/health
```

等初次采集结束后，核对健康状态、历史首尾日期、上下行累计量、代理报表、最新样本时间推进和两个计时器的下次执行时间。检查回滚包可读，再决定如何离线保管原库。令牌轮换时按上面的私有文件方式原子替换并重启采集器。

## 切回本地

先暂停所有写入和计时器。若尚未产生新的云端数据，恢复原配置、对应 SQLite 和原程序即可。**已有云端写入时**，直接指回旧库会丢失切换后的历史。云端可用时先从当前云库导出：

```bash
run_store -storage-action restore -storage-output /var/lib/homelab/restored.sqlite
sqlite3 -readonly /var/lib/homelab/restored.sqlite 'PRAGMA integrity_check;'
```

恢复只发布经过逐行校验的新文件，不覆盖旧库。以原本地配置为基础，把 `database` 指向新文件、`storage` 设成 `{"driver":"sqlite"}` 并去掉 URL 和 tokenFile，保留同一父目录。可先用一份仍含 Turso 配置、`database` 指向新文件的临时配置运行 `verify`。确认完整性后启动服务和计时器，重新验收。若云库暂时不可访问，保留原库和备份；两个数据库的分叉历史无法自动合并。

## 隔离验证

在 `collector/` 运行 `go test ./...`。要同时验证 libSQL HTTP 协议、事务、迁移、恢复和真实采集查询，设置 `HOMELAB_TEST_SQLD` 为本机 `sqld` 可执行文件的绝对路径，再运行 `go test -count=1 ./internal/storage`。测试只启动临时回环实例，不读取站点配置或连接生产数据库。
