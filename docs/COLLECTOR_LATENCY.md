# 独立采集器的线路延迟

在私有站点配置中启用 `sources.lineMonitoring: true`。五项概览探测由控制台主机发起：四个固定 IP 的单次 ICMP，以及 GitHub 的一次 HTTPS HEAD。HTTPS 数值包括建连与 TLS，不等同于 ICMP RTT；这些探测遵循主机和网关的实际路由，不能据此推断某个应用或节点的专属路径。探测不会在 OpenWrt 上启动命令或下载测速文件。

概览可见且实时刷新开启时，最多每 30 秒执行一轮，多个请求共享结果。终端详情和手机拓扑使用 `GET /api/v1/observe/overview?scope=wan`，优先复用最近 30 秒实测；需要刷新时先向主目标发一个 ICMP，失败后才尝试其他目标。离开、切到后台、暂停或正在测速时停止页面探测并取消在途请求。无人查看时仅在启动和整点检查一次，主目标正常时只发一个包。网关、流量归档及 OpenClash 的原有采集周期独立。

`gatewayMs` 是控制台主机到网关的局域网 RTT；`wanLatencyMs` 是外网 ICMP，不能互相替代。五探针结果附毫秒时间戳，60 秒过期。没有权限、命令错误、取消和未测都留空；只有 ping 明确报告已发送且全部丢失才标为超时。任何 ICMP 回包或成功的 GitHub HTTPS 都能确认可达，HTTPS 成功而 ICMP 缺测时外网 RTT 仍为空。采样间发生的短暂故障无法重建；小时健康条和可用率只统计实际采样，不代表连续 SLA。

最近 24 个 Unix 小时桶异步保存到所选 SQLite 或 Turso 的 `wan_hours`，使用整数微秒保存峰值，无回包峰值为 NULL，保留真实零值。初次启用不会补造旧历史。首次打开旧库只增加这一张表；旧 17 表 SQLite 备份、未完成迁移和只读恢复仍兼容。坏桶隔离，云端失败有界重试，不阻塞实时遥测。

## 普通服务账户的 ICMP 权限

如果普通服务无法执行 ICMP，可配置 `sources.pingSocket: "/run/homelab-ping.sock"`。在 Linux amd64 构建 `collector/cmd/ping-helper`，作为 root 所有的可执行文件安装到 `/opt/homelab-os/ping-helper`，安装 `collector/deploy/homelab-ping.service` 和 `homelab-ping.socket`。先确认服务组与 socket 的 `SocketGroup` 一致，再只启用 socket。正式服务继续用普通账户和 `NoNewPrivileges`，无需修改全局 `ping_group_range`、网关或防火墙。

helper 只接受一行数字 IP，允许固定探测目标和私网地址；通过私有 Unix socket 调用，不开放 HTTP 或接受命令。它使用动态用户，仅持有 `CAP_NET_RAW`，限制 8 个并发、每次 1.5 秒、32 MiB 内存、15% CPU 和 24 个任务，不读取站点配置、数据库、令牌或 SSH 密钥。调用端 2 秒超时，失败不会换路径重复发送。

## 发布与核对

先按仓库协作约定完成回归、独立复审和三端浏览器验收。备份并校验旧二进制、网页及私有配置；上传新版本后先验证 helper socket 权限、systemd 资源限制及一项实际 ICMP，再切换采集器和网页。不要执行完整网络初始化。

核对健康接口、五项概览探针、独立网关读数、小时桶持久化、历史首尾日期和两个归档 timer。连续请求应复用同轮时间戳；页面暂停或隐藏应停止探测。旧前端和旧采集器缺失的新字段应显示空值。上线后保留已校验的回滚包，恢复旧配置及程序时停止新 socket。Turso 新增的小时表无需删除，旧版程序会忽略它。
