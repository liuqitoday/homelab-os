# HomeLab OS

只读 HomeLab 控制台 fork：复用 [imetn/homelab-os](https://github.com/imetn/homelab-os) 的 React 界面与设备图，在控制台主机本地构建网页，并用独立 Go collector 查询网关、主 AP、OpenClash 和控制台容器。网页与 API 只读；不包含设备管控、网络配置写入、代理切换或自动巡检测速。

生产网页输出到 **dist-console/**，以 **/console/** 为入口。collector 默认只监听 **127.0.0.1:4181**。部署前需核对目标主机上 nginx 或反向代理的网络与访问规则，因此这里不包含可直接套用的代理配置。见 [collector 说明](collector/README.md) 和 [部署准备](docs/CONSOLE_DEPLOYMENT.md)。

采集器默认使用本地 SQLite，也可以直接读写 Turso Cloud 的 libSQL 数据库。已有站点可分批迁移、逐行核验，并反向恢复到新 SQLite 文件。配置和数据范围见 [存储与迁移](docs/COLLECTOR_STORAGE.md)。

## 页面

- 概览：WAN 五秒采样速率、延迟、七日流量、上传设备排行和网关/AP/服务器状态。
- 设备：搜索和排序、上下行累计、在线状态及无线频段、信号与协商速率。
- 拓扑：按需展开终端，查看近 24 小时端口流量和设备事件。首次观测、采集中断后的第一帧只建立基线。
- 历史：小时、日、月度流量；缺档、计数回退、采样中断和部分覆盖不会伪装成零值。
- 服务：主 AP 的设备/固件/无线接口与各接口客户端数，OpenClash、接口与 IPTV、容器、只读 DROP 计数。
- 测速：用户点击后在浏览器与 collector 间传输固定大小数据块。外网测速默认关闭，collector 配置启用后才访问固定的 Cloudflare 测速端点；不定时运行。

nlbwmon 统计包含防火墙 DROP 前的尝试字节。无人查看时按北京时间整点读取一次，有实时遥测请求时约每 5 分钟读取一次。历史查询不触发采集。设备流量按实际观测间隔计算，跨日无法拆分或超过 61 分钟的区间留空。设备计数消失、恢复或回退时跳过受影响的设备，保留其他设备增量并标注部分采样。WAN 实时速率另由网关接口计数差分取得。

网关、接口和 AP 在启动和每个整点更新基础状态。可在主机私有配置中设置 `sources.openClash.idleSampling` 为 true，空闲时每 45 秒只读一次连接计数，默认关闭。代理统计只覆盖实际观测到的连接增量；设备访问记录还要求近期有可靠的设备归属。

## 本地开发

安装依赖后运行 **pnpm dev**。网页在 **http://127.0.0.1:4190/console/**；同源 API 代理到本机 **127.0.0.1:4181**。可用 collector/config/site.example.json 建立本地配置，并在隔离数据库中导入合成或用户自行提供的归档。没有设置采集源时，页面将缺测展示为破折号。

独立月累计预览使用 **pnpm preview:v0:import** 和 **pnpm preview:v0**，操作见 [v0 预览](docs/V0_PREVIEW.md)。构建目录 dist-console/ 与本地配置、数据库、归档和名称表都已加入忽略列表。

## 验收

运行 pnpm test、pnpm build、pnpm lint、agent 下的 go vet ./...，以及 collector 下的 go test -race ./... 和 go vet ./...。运行系统的权限、内存、容器网络、SSH 读权限、访问来源和历史对照，需要在目标 Debian 主机现场单独验证。上线计划和缺少的检查列在 [部署准备](docs/CONSOLE_DEPLOYMENT.md)；本地截图和合成数据冒烟不能替代这些实测。

## 许可证

[MITNC-1.0](LICENSE)。上游 LICENSE 全文和版权声明保留。项目还包含 [Liquid Glass UI](vendor/liquid-glass)（MIT）和 Natural Earth 地图数据（公有领域）。
