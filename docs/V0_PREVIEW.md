# v0 实际数据预览

v0 单独复用 HomeLab 控件和设备图，读取日期最新的完整 nlbwmon 月累计快照。它显示真实设备归属与上传、下载排名，不表示五秒实时速率。原始 CSV 和名称表只保存在被 Git 忽略的本机 preview-data.json。

先安装仓库依赖，然后从本机命令行导入只读流量页数据。

    TRAFFIC_DATA_DIR='/path/to/read-only/export/data' npm run preview:v0:import

也可以从现有只读流量页读取：

    TRAFFIC_BASE_URL='http://<现有流量页地址>/traffic' npm run preview:v0:import
    npm run preview:v0

浏览器打开 http://localhost:4191/v0-preview.html。刷新会重新读取本机已导入的 JSON，不会向网络设备发送请求。更新源数据时再次运行导入命令。

导出目录应包含 manifest.json、对应 CSV 和可选 hostnames.json。归档按 manifest 日期选择最新的一份，并校验文件名和行数。按 MAC 统计的记录只使用 MAC 名称，不把可能已分配给其他设备的 IP 名称套上去。未识别设备使用本地 OUI 提供设备图标。nlbwmon 计数包含防火墙 DROP 前的尝试流量，页面按月累计快照展示该口径。
