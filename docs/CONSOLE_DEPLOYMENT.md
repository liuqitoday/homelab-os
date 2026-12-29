# 控制台部署准备

本页说明构建产物和部署验收点；它不是可直接执行的上线脚本。部署前应检查现有反向代理的网络模式和页面，不要照抄网络绑定或覆盖现有页面。

## 构建产物

在开发机执行：

    pnpm test
    pnpm build
    (cd agent && go vet ./...)
    (cd collector && go test -race ./... && go vet ./...)
    (cd collector && GOOS=linux GOARCH=amd64 go build -trimpath -o /tmp/homelab-collector-linux-amd64 ./cmd/collector)


网页只发布 dist-console/；collector 单独发布，不把 agent/、真实 JSON、归档、SQLite、密钥或主机名表放入静态目录。生成 SHA-256 清单，核对部署包无私有文件。先将静态目录和可执行文件放入新的版本目录，保留当前目录与配置备份，再切换版本；保持现有 /traffic/ 不动以便并行对照。

## nginx 接口边界

前端请求同源 /console/api/v1/；nginx 应剥掉前缀 /console 并将其余 /api/v1/... 路径转给 collector。静态入口在 /console/，刷新深链接时返回 /console/index.html。

collector 默认只监听 127.0.0.1:4181。只有 nginx 使用宿主网络命名空间或实际验证过的等效本机接法时，该地址才可从 nginx 进程到达。Docker bridge 容器中的 127.0.0.1 指向容器自身；直接把它写成上游会让网页 API 全部失败。确认现有容器的网络模式、端口绑定和挂载后，再选择代理方式。不要为图省事把 collector 监听改成所有网卡。

对 /console/ 静态文件与 /console/api/v1/ API 应采用同一访问允许规则。部署前核实目标 LAN CIDR、Tailscale CIDR 和反向代理看到的客户端地址，并从允许和禁止的来源各做一次实测。访问控制未验证前不开放路由。

## 数据源与开关

collector 配置只保存在目标机 /etc/homelab/，数据库位于 /var/lib/homelab/。配置中只能放已核实的 SSH 地址、独立身份文件、固定 known_hosts、实际接口名、私有网段以及已经启用的私有 OpenClash 端点。未配的数据源在页面显示未知或破折号。不开启外网测速时保持 externalSpeedTest=false。

AP 公钥安装需要单独获得维护者确认，并在实机验证持久位置后执行。本文和仓库不保存任何密钥或家庭设备清单。填写配置前先核对 AP 的实际管理地址。只有核对主机指纹且固件确需旧版算法时，才为该 AP 打开 `accessPoint.legacySSH`；collector 始终关闭密码登录并只用专用密钥。无线查询仅读取系统板信息、`iwinfo`、关联表、运行时间和健康计数，不读取密码、无线密钥或完整配置。

## 上线后验证

先备份 nginx 配置、静态目录、collector 配置和 SQLite 数据库，再单独部署 collector 与静态网页。仅网页变更不重启其他服务。确认 /traffic/ 与新版的 nlbwmon 口径一致并连续并行观察一周。另行核对 SSH 采集、规则计数、AP 型号/固件/无线接口、各客户端频段与信号/链路速率、CPU/内存、collector 资源组、掉线恢复与重启读回；未测字段应显示为破折号，查询失败时不应遗留旧值。在隔离环境验证回滚包可用。实际目标地址、设备归属、容器网络、资源余量和访问边界均需使用目标机上的现场结果确认。


## 从旧流量站点迁移

先核实网关按每月 1 日分期、启用 gzip、时区为东八区，并在私有目录备份配置和 SQLite。已有归档用原来的 archiveDir 一次性导入，按日期核对清单、设备与上下行累计量。将名称表复制到 SQLite 同目录下的 traffic-archive/hostnames.json（目录 0700、文件 0600，归采集账户），再把 archiveDir 设为空字符串、namesFile 指向这份私有副本。重启采集服务后检查健康接口、历史首尾及自定义日期查询（含首尾，最多 366 天）。

将 collector/deploy 下的流量任务模板与两个计时器安装到 systemd，校验服务账户和可执行文件与主服务一致。执行 systemctl daemon-reload，启用两个计时器，核对北京时间的下次执行时间。每日 23:55:05 生成日快照，次日 00:10 恢复中断导入、补月末最终值并备份分月原始库。日快照只在当天最后五分钟内执行，不把隔日读数记为昨天。分别检查 daily、closed、raw 目录内的 SHA256SUMS、按月压缩库和导入状态。日快照滚动保留 31 天，原始库备份保留 14 天，月末结果和 SQLite 历史长期保留。私有归档不能映射到网站目录。

并行期每天用相同本地网段对比旧 CSV 和新日快照的设备累计量，考虑两次采集的时间差；月末用次月的结算文件核对最终入库值。连续七天验证通过、确认新服务不再依赖旧路径后，才停用旧导出和网页生成任务并清理它们的独立副本。异常时保留旧链路，按日期排查。不要清理网关上 nlbwmon 的活动库或 HomeLab 的私有数据。回退时先停用两个计时器，恢复已有服务和入口，确保数据库与名称表仍可用。
